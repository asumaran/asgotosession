#!/usr/bin/env python3
"""End-to-end TUI check for asgotosession without a real terminal.

Spawns the binary on a pty, answers the terminal queries bubbletea sends
(OSC 10/11, CSI 6n, DA1), replays keystrokes, and asserts on frames rendered
with pyte. Everything runs in a throwaway sandbox: a fake HOME, synthetic
transcripts (CLAUDE_PROJECTS_DIR, or two accounts under the fake HOME for the
account runs), a logging stub instead of claude
(ASGOTOSESSION_OPENER), a logging stub instead of herdr (HERDR_BIN_PATH) and a
logging stub instead of the clipboard (ASGOTOSESSION_CLIPBOARD). It never reads
the real transcripts, never talks to a herdr server, never starts claude and
never touches the real clipboard.

Usage: scripts/pty-check.py ./asgotosession   (needs python3 + pyte)
"""
import atexit, fcntl, json, os, pty, select, shutil, signal, struct, subprocess, sys, tempfile, termios, time, re
import pyte

BIN = os.path.abspath(sys.argv[1])
ROWS, COLS = 16, 150
SANDBOX = os.path.realpath(tempfile.mkdtemp(prefix="asgotosession-pty-"))

# ---------- sandbox: fake home, transcripts, stubs ----------
home = os.path.join(SANDBOX, "home")
projects = os.path.join(home, ".claude", "projects")
wt = os.path.join(home, "wt", "shop", "fix-ESHOP-551-structured-data")
tool = os.path.join(home, "Developer", "tool")
removed = os.path.join(home, "wt", "shop", "removed-branch")
shop = os.path.join(home, "Developer", "shop")
for d in (shop, tool):
    os.makedirs(d)
# wt is a linked worktree of shop, so a session there with no space opens
# under its repo (herdr worktree open), never as a space of its own.
def sandbox_git(*args):
    subprocess.run(["git", "-C", shop, *args], check=True, capture_output=True,
                   env=dict(os.environ, GIT_CONFIG_GLOBAL="/dev/null", GIT_CONFIG_SYSTEM="/dev/null"))
sandbox_git("init", "-q", "-b", "main")
sandbox_git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init")
sandbox_git("worktree", "add", "-q", "-b", "fix-ESHOP-551", wt)

def write(path, text):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w") as f:
        f.write(text)
    return path

# Claude Code writes compact JSON, and the binary matches keys on raw bytes.
def compact(obj):
    return json.dumps(obj, separators=(",", ":"))

def transcript(project, sid, cwd, lines, age, projects=projects):
    head = {"type": "user", "cwd": cwd, "gitBranch": "main", "isSidechain": False,
            "message": {"role": "user", "content": lines[0]}}
    body = [compact(head)]
    for i, text in enumerate(lines[1:]):
        if i % 2 == 0:
            body.append(compact({"type": "assistant", "message": {"content": [{"type": "text", "text": text}]}}))
        else:
            body.append(compact({"type": "user", "message": {"content": text}}))
    path = write(os.path.join(projects, project, sid + ".jsonl"), "\n".join(body) + "\n")
    t = time.time() - age
    os.utime(path, (t, t))
    return path

LIVE, PLAIN, GONE = "11111111-live", "22222222-plain", "33333333-gone"
transcript("-wt-shop", LIVE, wt,
           ["add structured data", "Done: the JSON-LD block is in place.", "now the canonical url"], 60)
write(os.path.join(projects, "-wt-shop", LIVE + ".jsonl"),
      open(os.path.join(projects, "-wt-shop", LIVE + ".jsonl")).read()
      + compact({"type": "ai-title", "aiTitle": "Structured data markup"}) + "\n")
os.utime(os.path.join(projects, "-wt-shop", LIVE + ".jsonl"), (time.time() - 60, time.time() - 60))
transcript("-dev-tool", PLAIN, tool, ["rewrite the cache layer", "Here is the plan for the cache."], 7200)
transcript("-wt-removed", GONE, removed, ["old work"], 3 * 86400)

calls_log = os.path.join(SANDBOX, "calls.log")
claude = write(os.path.join(SANDBOX, "claude"),
               '#!/bin/sh\nprintf "claude|%%s|%%s|%%s\\n" "$PWD" "$*" "${CLAUDE_CONFIG_DIR-unset}" >> "%s"\n' % calls_log)
herdr = write(os.path.join(SANDBOX, "herdr"), """#!/bin/sh
printf 'herdr|%%s\\n' "$*" >> "%s"
case "$1 $2" in
  "pane list") if [ -n "$STUB_NO_PANES" ]; then printf '{"result":{"panes":[]}}'; else
    printf '{"result":{"panes":[{"pane_id":"w1:p1","workspace_id":"w1","cwd":"%s","agent":"claude","agent_session":{"value":"%s"}}]}}'; fi ;;
  "worktree open") printf '{"result":{"type":"worktree_opened","workspace":{"workspace_id":"w8"},"root_pane":{"pane_id":"w8:p1"},"already_open":false}}' ;;
  "workspace list") printf '{"result":{"workspaces":[]}}' ;;
  "workspace create") printf '{"result":{"root_pane":{"pane_id":"w7:p1"}}}' ;;
  *) printf '{}' ;;
esac
""" % (calls_log, wt, LIVE))
clip_log = os.path.join(SANDBOX, "clip.log")
clipboard = write(os.path.join(SANDBOX, "clipboard"), '#!/bin/sh\ncat > "%s"\n' % clip_log)
for stub in (claude, herdr, clipboard):
    os.chmod(stub, 0o755)

QUERIES = [(b"\x1b]11;?", b"\x1b]11;rgb:0000/0000/0000\x1b\\"), (b"\x1b]10;?", b"\x1b]10;rgb:ffff/ffff/ffff\x1b\\"),
           (b"\x1b[6n", b"\x1b[1;1R"), (b"\x1b[c", b"\x1b[?62c")]

failures = []
def check(cond, msg):
    print(("  ok   " if cond else "  FAIL ") + msg)
    if not cond: failures.append(msg)

class Session:
    """One run of the binary on a pty."""
    def __init__(self, in_herdr, cwd=SANDBOX, args=(), plugin=None, accounts=False, extra=None):
        env = dict(os.environ, TERM="xterm-256color", COLORTERM="truecolor", HOME=home,
                   CLAUDE_PROJECTS_DIR=projects, ASGOTOSESSION_OPENER=claude, HERDR_BIN_PATH=herdr,
                   ASGOTOSESSION_CLIPBOARD=clipboard,
                   XDG_CONFIG_HOME=os.path.join(home, ".config"))
        for k in ("HERDR_ENV", "HERDR_PLUGIN_STATE_DIR", "XDG_STATE_HOME", "HERDR_PLUGIN_ENTRYPOINT_ID", "HERDR_PLUGIN_CONTEXT_JSON",
                  "CLAUDE_CONFIG_DIR"):
            env.pop(k, None)
        if accounts:   # discover the accounts under the fake HOME, as on a real machine
            env.pop("CLAUDE_PROJECTS_DIR")
        env.update(extra or {})
        if in_herdr:
            env["HERDR_ENV"] = "1"
        if plugin is not None:   # a plugin pane: herdr names the directories the popup was opened from
            env["HERDR_PLUGIN_ENTRYPOINT_ID"] = "asumaran.asgotosession.open"
            env["HERDR_PLUGIN_CONTEXT_JSON"] = json.dumps(plugin)
        self.master, slave = pty.openpty()
        fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", ROWS, COLS, 0, 0))
        self.proc = subprocess.Popen([BIN, *args], stdin=slave, stdout=slave, stderr=slave, env=env,
                                     close_fds=True, cwd=cwd)
        os.close(slave)
        # A failed assertion must not leave the binary running on a dead pty.
        atexit.register(lambda p=self.proc: p.poll() is None and p.kill())
        self.screen = pyte.Screen(COLS, ROWS)
        self.stream = pyte.ByteStream(self.screen)
        self.raw = bytearray()
        self.answered = 0
        if os.path.exists(calls_log): os.remove(calls_log)

    def pump(self, seconds):
        end = time.time() + seconds
        while True:
            left = end - time.time()
            if left <= 0: break
            r, _, _ = select.select([self.master], [], [], left)
            if not r: continue
            try:
                data = os.read(self.master, 65536)
            except OSError:
                break
            if not data: break
            self.raw.extend(data); self.stream.feed(data)
            tail = bytes(self.raw[self.answered:])
            for q, reply in QUERIES:
                for _ in range(tail.count(q)):
                    os.write(self.master, reply)
            self.answered = len(self.raw)

    def repaint(self):
        # The v2 renderer updates the screen with scroll regions and SU, which
        # pyte ignores; a resize forces a full redraw it can follow.
        for cols in (COLS - 1, COLS):
            fcntl.ioctl(self.master, termios.TIOCSWINSZ, struct.pack("HHHH", ROWS, cols, 0, 0))
            self.screen.resize(ROWS, cols)
            if self.proc.poll() is None: os.kill(self.proc.pid, signal.SIGWINCH)
            self.pump(0.3)

    def frame(self):
        return [line.rstrip() for line in self.screen.display]

    def send(self, b, wait=0.4):
        os.write(self.master, b); self.pump(wait); self.repaint()
        return self.frame()

    def start(self):
        for _ in range(50):
            self.pump(0.1)
            if "asgotosession ❯" in "\n".join(self.frame()): break
        self.pump(0.5); self.repaint()
        return self.frame()

    def finish(self):
        try:
            self.proc.wait(timeout=3)
        except subprocess.TimeoutExpired:
            self.proc.kill()
            return None
        self.pump(0.2)
        return self.proc.returncode

    def calls(self, wait=0.0):
        time.sleep(wait)  # the detached focus helper logs after the binary exits
        if not os.path.exists(calls_log): return []
        return open(calls_log).read().splitlines()

# One frame (see frame.go): top border with the counter, input, main edge,
# list | preview, bottom edge, help, border. There is no context line.
INNER = COLS - 2
def listw(): return max(COLS - 3 - (COLS - 2) * 75 // 100, 10)   # the default split: list 25%, preview 75%
def divider(f): return next(l for l in f if l.startswith("├") and "┬" in l).index("┬")
SHIFT_RIGHT, SHIFT_LEFT = b"\x1b[1;2C", b"\x1b[1;2D"
def main(f):  return f[3:-3]
def left(f):  return [l[1:1 + listw()].rstrip() for l in main(f)]
def right(f): return [l[listw() + 3:-1].rstrip() for l in main(f)]
# The input line: the prompt and what is typed (or the placeholder). A build
# that is not a release says "(dev)" at the end of the edge over the
# input; devmark() says so.
def prompt(f): return f[1].strip("│ ").rstrip().removesuffix("(dev)").rstrip()
def devmark(f): return any(l.rstrip("╮┤─ ").endswith("(dev)") for l in f[:4])
def counter(f):
    for l in f:
        m = re.match(r"├─+ (\d+/\d+) ─[┴┤]", l)
        if m: return m.group(1)
    return ""
def status(f): return f[0].strip("╭╮─ ").removesuffix("(dev)").rstrip()
def helpline(f): return f[-2]
def foot(f): return f[-2].strip("│ ").rstrip()
def underlined(sess, text):
    """Whether some occurrence of text on screen has every cell underlined."""
    scr = sess.screen
    for y in range(scr.lines):
        cells = [scr.buffer[y][x] for x in range(scr.columns)]
        chars = [(c.data, c.underscore) for c in cells if c.data]
        line = "".join(d for d, _ in chars)
        i = line.find(text)
        while i >= 0:
            if all(u for _, u in chars[i:i + len(text)]): return True
            i = line.find(text, i + 1)
    return False
def dump(title, f):
    print("--- %s ---" % title)
    for i, l in enumerate(f): print("%2d|%s" % (i, l))

CTRL_F = b"\x06"
CTRL_A, CTRL_Y, ESC, ENTER, TAB, DOWN = b"\x01", b"\x19", b"\x1b", b"\r", b"\t", b"\x1b[B"

print("== asgotosession pty driver (%dx%d) ==" % (COLS, ROWS))

# ---------- run 1: outside herdr: list, preview, filter, resume in place ----------
s = Session(in_herdr=False)
f = s.start(); dump("plain run", f)

# The panel: f1 lays the option and the keys over the frame, takes the keys, and esc closes it.
p = s.send(b"\x1bOP", 0.6); dump("panel", p)
check(len(p) == len(f) and any("╭─ options " in l for l in p) and any("Keys" in l for l in p) and any("▌ Sessions" in l for l in p),
      "f1 opens the panel over a frame that keeps its size")
s.send(b"zz", 0.6); p = s.send(b"\x1b", 0.6)
check(s.proc.poll() is None and not any("╭─ options " in l for l in p) and prompt(p) == prompt(f), "esc closes the panel, which took the keys: %r" % prompt(p))
p = s.send(b"?", 0.6)
check(prompt(p).endswith("?"), "? is text for the filter: %r" % prompt(p))
f = s.send(b"\x7f", 0.6)
check(prompt(f) == "asgotosession ❯ Search by title, directory, branch…", "prompt line is clean: %r" % f[1])
check(devmark(f), "a dev build says so on the edge over the input")
check(f[0].startswith("╭") and f[-1].startswith("╰") and f[2].startswith("├") and "┬" in f[2],
      "one frame: the input sits right under the top border, no title line")
check(b"\x1b[?1049h" in s.raw, "program entered the alt screen")
rows = [l for l in left(f) if l.strip()]
check(len(rows) == 2, "sessions of removed directories are hidden: %d rows" % len(rows))
check(rows[0].startswith("▌ Structured data markup") and rows[0].endswith("1m"),
      "newest first, ai title and age shown: %r" % rows[0])
check("rewrite the cache layer" in rows[1], "an untitled session shows its first prompt: %r" % rows[1])
check("●" not in rows[0], "no live marks outside herdr")
prev = "\n".join(right(f))
check("❯ now the canonical url" in prev and "Done: the JSON-LD block" in prev, "preview shows the conversation")
check(counter(f) == "2/2" and SANDBOX[-20:] in foot(f) and foot(f).endswith("f1 options") and "enter resume" not in foot(f),
      "counter %r; the foot names the directory and the panel key alone: %r" % (counter(f), foot(f)))

f = s.send(CTRL_Y); dump("copied", f)
copied = open(clip_log).read() if os.path.exists(clip_log) else None
check(copied == LIVE, "ctrl+y copies the session id: %r" % copied)
check("copied " + LIVE in helpline(f) and foot(f).endswith("f1 options"), "the foot confirms the copy, next to the panel key: %r" % helpline(f))
check(prompt(f) == "asgotosession ❯ Search by title, directory, branch…", "ctrl+y is not typed into the filter: %r" % f[1])
s.pump(2.0); s.repaint(); f = s.frame()
check(SANDBOX[-20:] in foot(f) and foot(f).endswith("f1 options"), "the directory comes back after the flash: %r" % foot(f))

f = s.send(CTRL_A); rows = [l for l in left(f) if l.strip()]
check(len(rows) == 3 and "old work" in rows[2], "ctrl+a lists missing directories: %d rows" % len(rows))
f = s.send(DOWN + DOWN + ENTER, 0.5)
check(s.proc.poll() is None and "no longer exists" in helpline(f), "a missing directory is not resumed: %r" % helpline(f))
f = s.send(CTRL_A + b"cache", 0.5); dump("filtered", f)
rows = [l for l in left(f) if l.strip()]
check(len(rows) == 1 and rows[0].startswith("▌") and "cache layer" in rows[0], "typing filters: %r" % rows)
check(counter(f) == "1/2", "the counter follows the filter: %r" % counter(f))
s.send(ENTER, 0.3)
check(s.finish() == 0, "clean exit after enter")
check(s.calls() == ["claude|%s|--resume %s|unset" % (tool, PLAIN)], "claude resumed in the session directory: %r" % s.calls())

# ---------- run 2: inside herdr: live mark, focus the live pane ----------
s = Session(in_herdr=True)
f = s.start(); dump("herdr run", f)
rows = [l for l in left(f) if l.strip()]
check(rows[0].startswith("▌●"), "the live session is marked: %r" % rows[0])
check("live in pane w1:p1" in "\n".join(right(f)), "preview names the pane")
s.send(ENTER, 0.3)
check(s.finish() == 0, "clean exit after enter")
calls = s.calls()
check("herdr|agent focus w1:p1" in calls and not any("pane run" in c for c in calls),
      "a live session is focused, not started again: %r" % calls)

# ---------- run 3: inside herdr: no space for the directory, create it ----------
s = Session(in_herdr=True)
s.start()
s.send(DOWN + ENTER, 0.3)
check(s.finish() == 0, "clean exit after enter")
calls = s.calls(wait=1.0)
check("herdr|workspace create --cwd %s --label tool --focus" % tool in calls, "the space is created: %r" % calls)
check("herdr|pane run w7:p1 %s --resume %s" % (claude, PLAIN) in calls, "the resume command runs in the new pane")
check("herdr|agent focus w7:p1" in calls, "the detached helper focuses the agent pane")

# ---------- run 3a: inside herdr: a linked worktree with no space opens under its repo ----------
s = Session(in_herdr=True, extra={"STUB_NO_PANES": "1"})
s.start()
s.send(ENTER, 0.3)
check(s.finish() == 0, "clean exit after enter")
calls = s.calls(wait=1.0)
check("herdr|worktree open --cwd %s --path %s --focus" % (shop, wt) in calls, "the worktree opens from its repo: %r" % calls)
check(not any("workspace create" in c for c in calls), "no top-level space for a worktree: %r" % calls)
check("herdr|pane run w8:p1 %s --resume %s" % (claude, LIVE) in calls, "the resume command runs in the worktree's pane")

# ---------- run 3b: a plugin pane: the foot names the pane's directory, not the process's ----------
s = Session(in_herdr=True, plugin={"focused_pane_cwd": tool, "workspace_cwd": home})
f = s.start(); dump("plugin pane", f)
check("~/Developer/tool" in foot(f) and foot(f).endswith("f1 options"), "the foot names the focused pane's directory: %r" % foot(f))
s.send(b"q", 0.2)
check(s.finish() == 0, "q quits")
s = Session(in_herdr=True, plugin={})
f = s.start()
check("enter resume" in foot(f) and "f1 options" in foot(f), "no directory from herdr: the foot is the help: %r" % foot(f))
s.send(b"q", 0.2)
check(s.finish() == 0, "q quits")

# ---------- run 4: -here + initial query, ctrl+a widens, q quits ----------
s = Session(in_herdr=False, cwd=tool, args=("-here",))
f = s.start(); dump("-here", f)
rows = [l for l in left(f) if l.strip()]
check(len(rows) == 1 and "cache layer" in rows[0], "-here narrows to the current directory: %r" % rows)
check("~/Developer/tool" in foot(f) and foot(f).endswith("f1 options") and counter(f) == "1/1" and status(f).startswith("[in "), "the foot names the directory and the scope sits on the top border: %r %r" % (foot(f), status(f)))
f = s.send(CTRL_A); rows = [l for l in left(f) if l.strip()]
check(len(rows) == 2, "ctrl+a lists everywhere: %d rows" % len(rows))
s.send(b"q", 0.2)
check(s.finish() == 0 and s.calls() == [], "q quits with an empty filter and resumes nothing")

# ---------- run 5: the divider moves and stays where it was left ----------
s = Session(in_herdr=False)
f = s.start(); at = divider(f)
f = s.send(SHIFT_RIGHT, 0.6); grown = divider(f)
check(grown > at and all(len(l) == COLS for l in f), "shift+right grows the list: %d -> %d" % (at, grown))
f = s.send(SHIFT_LEFT, 0.6)
check(divider(f) == at, "shift+left shrinks it back: %d" % divider(f))
for _ in range(5): f = s.send(SHIFT_RIGHT, 0.3)
row = f[3][1:divider(f)]
check("Structured data markup" in row and "ESHOP-551-structured-data" in row, "a wide list shows the directory tail too: %r" % row)
for _ in range(5): s.send(SHIFT_LEFT, 0.3)
s.send(SHIFT_RIGHT, 0.6)
s.send(b"q", 0.2); s.finish()
s = Session(in_herdr=False)
f = s.start()
check(divider(f) == grown, "the next run opens with the same split: %d" % divider(f))
s.send(SHIFT_LEFT, 0.6)
s.send(b"q", 0.2); s.finish()

# ---------- last run: the scope is an option of the panel, remembered; the mouse over the list ----------
scope_file = os.path.join(home, ".local", "state", "herdr", "plugins", "asumaran.asgotosession", "scope")
os.makedirs(os.path.dirname(scope_file), exist_ok=True)
with open(scope_file, "w") as fh: fh.write("everywhere\n")
s = Session(in_herdr=False)
f = s.start()
check(len([l for l in left(f) if l.strip()]) == 2 and "missing" not in status(f), "everywhere: two sessions: %r" % status(f))
s.send(b"\x1bOP", 0.5)            # f1: the panel
s.send(b" ", 0.5)                  # space on the scope: everywhere -> + missing dirs
f = s.send(ESC, 0.6); dump("scope from the panel", f)
check(len([l for l in left(f) if l.strip()]) == 3 and "+missing dirs" in status(f) and open(scope_file).read().strip() == "missing",
      "the panel moves to the missing dirs and saves it: %r" % status(f))
s.send(b"q", 0.2); s.finish()
s = Session(in_herdr=False)
f = s.start()
check(len([l for l in left(f) if l.strip()]) == 3 and "+missing dirs" in status(f), "the next run opens in the same scope: %r" % status(f))
f = s.send(b"\x1b[<0;5;5M\x1b[<0;5;5m", 0.6)   # SGR press+release on the second list line
check(left(f)[1].startswith("▌") and s.proc.poll() is None and s.calls() == [], "a click selects the row and resumes nothing: %r" % left(f)[:3])
f = s.send(b"\x1b[<65;5;5M", 0.6)   # the wheel, down, over the list
check(left(f)[2].startswith("▌"), "the wheel over the list moves the cursor: %r" % left(f)[:3])
s.send(b"q", 0.2); s.finish()

# ---------- account runs: no CLAUDE_PROJECTS_DIR, two accounts under the fake HOME ----------
syft_projects = os.path.join(home, ".claude-syft", "projects")
syft_repo = os.path.join(home, "work", "syft-repo")
os.makedirs(syft_repo)
SYFT = "44444444-syft"
transcript("-work-syft", SYFT, syft_repo, ["tune the targeting query", "The query is faster now."], 10, projects=syft_projects)
cfg_syft = os.path.join(home, ".claude-syft")

with open(scope_file, "w") as fh: fh.write("everywhere\n")
s = Session(in_herdr=True, accounts=True)
f = s.start(); dump("accounts", f)
rows = [l for l in left(f) if l.strip()]
check(len(rows) == 3 and "syft" in rows[0] and "targeting" in rows[0], "the sessions of both accounts, the other one named: %r" % rows)
check("syft · " in "\n".join(right(f)), "the preview header names the account")
s.send(ENTER, 0.3)
check(s.finish() == 0, "clean exit after enter")
calls = s.calls(wait=1.0)
check("herdr|pane run w7:p1 CLAUDE_CONFIG_DIR=%s %s --resume %s" % (cfg_syft, claude, SYFT) in calls,
      "another account resumes with its config dir: %r" % [c for c in calls if "pane run" in c])

s = Session(in_herdr=True, accounts=True)
s.start()
s.send(DOWN + DOWN + ENTER, 0.3)
check(s.finish() == 0, "clean exit after enter")
calls = s.calls(wait=1.0)
check("herdr|pane run w7:p1 (unset CLAUDE_CONFIG_DIR; %s --resume %s)" % (claude, PLAIN) in calls,
      "the personal account resumes with the variable unset: %r" % [c for c in calls if "pane run" in c])

# Outside herdr with an opener: exec'd directly, the variable set or removed.
s = Session(in_herdr=False, accounts=True, extra={"CLAUDE_CONFIG_DIR": "/bogus"})
s.start()
s.send(ENTER, 0.3)
check(s.finish() == 0, "clean exit after enter")
check(s.calls() == ["claude|%s|--resume %s|%s" % (syft_repo, SYFT, cfg_syft)], "outside herdr, another account: %r" % s.calls())
s = Session(in_herdr=False, accounts=True, extra={"CLAUDE_CONFIG_DIR": "/bogus"})
s.start()
s.send(DOWN + DOWN + ENTER, 0.3)
check(s.finish() == 0, "clean exit after enter")
check(s.calls() == ["claude|%s|--resume %s|unset" % (tool, PLAIN)], "outside herdr, personal: the variable is removed: %r" % s.calls())

# -here in a directory nobody worked in: the reason and the key that widens it.
empty_dir = os.path.join(home, "nobody-here")
os.makedirs(empty_dir)
s = Session(in_herdr=False, accounts=True, cwd=empty_dir, args=("-here",))
f = s.start(); dump("empty here", f)
check(left(f)[0].strip() == "No sessions here" and left(f)[1].strip() == "^a: everywhere", "an empty -here says why and how to widen it: %r" % left(f)[:2])
s.send(b"q", 0.2); s.finish()

# ---------- content search: transcripts in the real shape ----------
# Real lines start with parentUuid and carry the type in the middle; a
# prefix match on "type" would index nothing. One phrase only in an
# assistant reply, one PR token only in a tool call, and many turns after
# each so the preview's anchor is told from the end of the conversation.
content_projects = os.path.join(SANDBOX, "content-projects")
def real(typ, content):
    return compact({"parentUuid": "p", "isSidechain": False, "userType": "external", "cwd": tool,
                    "sessionId": "x", "type": typ, "message": {"role": typ, "content": content}})
def turns_after(n):
    out = []
    for i in range(n):
        out += [real("user", "follow-up question %d" % i), real("assistant", [{"type": "text", "text": "follow-up answer %d" % i}])]
    return out
def real_transcript(sid, lines, age):
    path = write(os.path.join(content_projects, "-dev-tool", sid + ".jsonl"), "\n".join(lines) + "\n")
    t = time.time() - age
    os.utime(path, (t, t))
REPLY, TOOLHIT, DECOY = "55555555-reply", "66666666-tool", "77777777-decoy"
real_transcript(REPLY, [real("user", "plan the retention change"),
                        real("assistant", [{"type": "text", "text": "We keep them with the quartz lantern approach, nothing else."}])] + turns_after(25), 100)
real_transcript(TOOLHIT, [real("user", "check the pull request"),
                          real("assistant", [{"type": "text", "text": "Looking."}, {"type": "tool_use", "id": "t1", "name": "Bash",
                                             "input": {"command": "gh pr view https://github.com/acme/shop/pull/4242 --comments"}}]),
                          real("user", [{"type": "tool_result", "tool_use_id": "t1", "content": "title: secret body text"}])] + turns_after(25), 200)
real_transcript(DECOY, [real("user", "a lantern without the other word")], 300)
content_env = {"CLAUDE_PROJECTS_DIR": content_projects}

def dump_grep(q):
    env = dict(os.environ, HOME=home, CLAUDE_PROJECTS_DIR=content_projects, XDG_CONFIG_HOME=os.path.join(home, ".config"),
               XDG_STATE_HOME=os.path.join(SANDBOX, "grep-state"))
    for k in ("HERDR_ENV", "HERDR_PLUGIN_STATE_DIR", "HERDR_PLUGIN_ENTRYPOINT_ID", "HERDR_PLUGIN_CONTEXT_JSON"):
        env.pop(k, None)
    r = subprocess.run([BIN, "-dump", "-all", "-grep", q], env=env, capture_output=True, text=True, cwd=SANDBOX)
    return r.returncode, r.stdout.splitlines()
code, out = dump_grep('"quartz lantern"')
print("\n".join(out))
check(code == 0 and out[0].startswith('grep "\\"quartz lantern\\"": 1 of 3') and out[1].startswith(REPLY)
      and out[2].strip().startswith("a ") and "quartz lantern approach" in out[2],
      "-dump -grep: the session, the block kind and an excerpt: %r" % out)
code, out = dump_grep("pull/4242")
check(len(out) == 3 and out[1].startswith(TOOLHIT) and out[2].strip().startswith("t ") and "acme/shop/pull/4242" in out[2]
      and "secret body" not in "\n".join(out), "-dump -grep finds a token of a tool call, never its body: %r" % out)
code, out = dump_grep("lantern quartz")
check(len(out) == 3 and out[1].startswith(REPLY), "every term must appear, the decoy has only one: %r" % out)
code, out = dump_grep("secret")
check(len(out) == 1 and " 0 of 3" in out[0], "a tool result's body is not indexed: %r" % out)

# The popup: ctrl+f, a phrase, the row, the preview on the hit with the term underlined.
s = Session(in_herdr=False, extra=content_env)
f = s.start()
f = s.send(CTRL_F, 1.0); dump("content mode", f)
check("[content]" in status(f) and prompt(f) == "asgotosession ❯ Search inside conversations…" and len([l for l in left(f) if l.strip()]) == 3,
      "ctrl+f: the edge says content, the placeholder what it searches, no terms keep the list: %r %r" % (status(f), prompt(f)))
f = s.send(b"lantern quartz", 1.2)   # not "q" first: q quits on an empty filter; dump("content hit", f)
rows = [l for l in left(f) if l.strip()]
prev = "\n".join(right(f))
check(len(rows) == 1 and rows[0].startswith("▌") and "retention" in rows[0], "the one session with both words: %r" % rows)
check("quartz lantern approach" in prev and "follow-up answer 24" not in prev, "the preview opens on the hit, not at the end:\n%s" % prev)
check(underlined(s, "quartz"), "the term is underlined in the preview")
s.send(b"q", 0.2)
check(s.proc.poll() is None, "q is text while the query has terms")
s.send(ESC, 0.2); s.finish()

# -grep opens the popup on the result; the hit of a tool call; enter resumes it.
s = Session(in_herdr=False, extra=content_env, args=("-grep", "pull/4242"))
f = s.start(); s.pump(1.0); s.repaint(); f = s.frame(); dump("-grep popup", f)
rows = [l for l in left(f) if l.strip()]
prev = "\n".join(right(f))
check(len(rows) == 1 and "check the pull request" in rows[0] and "[content]" in status(f), "-grep opens in content search on the result: %r" % rows)
check("tool: https://github.com/acme/shop/pull/4242" in prev and "follow-up answer 24" not in prev,
      "the preview shows the tool's tokens, anchored:\n%s" % prev)
check(underlined(s, "pull/4242"), "the token is underlined")
s.send(ENTER, 0.3)
check(s.finish() == 0 and s.calls() == ["claude|%s|--resume %s|unset" % (tool, TOOLHIT)], "enter resumes the hit: %r" % s.calls())

shutil.rmtree(SANDBOX, ignore_errors=True)
print("\n%d failure(s)" % len(failures))
sys.exit(1 if failures else 0)
