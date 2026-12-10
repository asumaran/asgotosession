package main

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// fakeHerdr answers CLI calls from a table keyed by the first two words and
// records every call.
type fakeHerdr struct {
	replies map[string]string
	calls   []string
}

func (f *fakeHerdr) run(args ...string) ([]byte, error) {
	call := strings.Join(args, " ")
	f.calls = append(f.calls, call)
	for prefix, out := range f.replies {
		if strings.HasPrefix(call, prefix) {
			if out == "ERR" {
				return nil, errors.New("herdr failed")
			}
			return []byte(out), nil
		}
	}
	return []byte(`{}`), nil
}

func (f *fakeHerdr) called(prefix string) bool {
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

const (
	panesJSON = `{"result":{"panes":[
		{"pane_id":"w1:p1","workspace_id":"w1","cwd":"/repo","agent":"claude","agent_session":{"value":"live-id"}},
		{"pane_id":"w1:p2","workspace_id":"w1","cwd":"/repo","agent":null},
		{"pane_id":"w2:p1","workspace_id":"w2","cwd":"/other","agent":null}
	]}}`
	spacesJSON = `{"result":{"workspaces":[
		{"workspace_id":"w1","worktree":{"checkout_path":"/repo"}},
		{"workspace_id":"w3","worktree":null}
	]}}`
	idleJSON  = `{"result":{"process_info":{"foreground_process_group_id":10,"shell_pid":10}}}`
	busyJSON  = `{"result":{"process_info":{"foreground_process_group_id":99,"shell_pid":10}}}`
	newTabOut = `{"result":{"root_pane":{"pane_id":"w1:p9"}}}`
)

func TestOpenLiveSessionJustFocuses(t *testing.T) {
	f := &fakeHerdr{replies: map[string]string{"pane list": panesJSON}}
	pane, err := openInHerdr(f.run, "w1:p1", "live-id", false, "/repo", "claude --resume live-id")
	if err != nil || pane != "" {
		t.Fatalf("pane = %q, err = %v", pane, err)
	}
	if !f.called("agent focus w1:p1") || f.called("pane run") {
		t.Errorf("calls = %v", f.calls)
	}
}

// TestOpenLiveness: the session is looked for in the panes when Enter is
// pressed, not only when the popup opened.
func TestOpenLiveness(t *testing.T) {
	// No pane at load time (it went live later, or the first list failed):
	// a unique id is found and focused, nothing new starts.
	f := &fakeHerdr{replies: map[string]string{"pane list": panesJSON}}
	if pane, err := openInHerdr(f.run, "", "live-id", true, "/repo", "claude --resume live-id"); err != nil || pane != "" ||
		!f.called("agent focus w1:p1") || f.called("pane run") {
		t.Errorf("unique id live now: pane %q, err %v, calls %v", pane, err, f.calls)
	}
	// A duplicate id without a pane of its own runs its own command.
	f = &fakeHerdr{replies: map[string]string{"pane list": panesJSON, "workspace list": spacesJSON, "pane process-info": idleJSON}}
	if pane, err := openInHerdr(f.run, "", "live-id", false, "/repo", "X"); err != nil || pane != "w1:p2" ||
		f.called("agent focus") || !f.called("pane run w1:p2 X") {
		t.Errorf("duplicate id: pane %q, err %v, calls %v", pane, err, f.calls)
	}
	// The pane the row was marked live in is gone: the row's command runs.
	f = &fakeHerdr{replies: map[string]string{"pane list": panesJSON, "workspace list": spacesJSON, "pane process-info": idleJSON}}
	if pane, err := openInHerdr(f.run, "w9:p9", "gone-id", false, "/repo", "X"); err != nil || pane != "w1:p2" ||
		f.called("agent focus") || !f.called("pane run w1:p2 X") {
		t.Errorf("stale pane: pane %q, err %v, calls %v", pane, err, f.calls)
	}
	// A pane that now runs another session is not the row's either.
	f = &fakeHerdr{replies: map[string]string{"pane list": panesJSON, "workspace list": spacesJSON, "pane process-info": idleJSON}}
	if _, err := openInHerdr(f.run, "w1:p1", "ended-id", true, "/repo", "X"); err != nil || f.called("agent focus") || !f.called("pane run w1:p2 X") {
		t.Errorf("pane reused by another session: err %v, calls %v", err, f.calls)
	}
}

func TestOpenReusesIdleShell(t *testing.T) {
	f := &fakeHerdr{replies: map[string]string{
		"pane list": panesJSON, "workspace list": spacesJSON, "pane process-info": idleJSON,
	}}
	pane, err := openInHerdr(f.run, "", "sid", true, "/repo", "claude --resume sid")
	if err != nil || pane != "w1:p2" {
		t.Fatalf("pane = %q, err = %v", pane, err)
	}
	if !f.called("workspace focus w1") || f.called("tab create") || !f.called("pane run w1:p2 claude --resume sid") {
		t.Errorf("calls = %v", f.calls)
	}
}

func TestOpenCreatesTabWhenShellBusy(t *testing.T) {
	f := &fakeHerdr{replies: map[string]string{
		"pane list": panesJSON, "workspace list": spacesJSON, "pane process-info": busyJSON,
		"tab create": newTabOut,
	}}
	pane, err := openInHerdr(f.run, "", "sid", true, "/repo", "claude --resume sid")
	if err != nil || pane != "w1:p9" {
		t.Fatalf("pane = %q, err = %v", pane, err)
	}
	if !f.called("tab create --workspace w1 --cwd /repo --label claude --focus") || !f.called("pane run w1:p9") {
		t.Errorf("calls = %v", f.calls)
	}
}

func TestOpenFindsSpaceByPaneCwd(t *testing.T) {
	// /other has no worktree-backed workspace; a pane sitting there decides.
	f := &fakeHerdr{replies: map[string]string{
		"pane list": panesJSON, "workspace list": spacesJSON, "pane process-info": idleJSON,
	}}
	pane, err := openInHerdr(f.run, "", "sid", true, "/other", "claude --resume sid")
	if err != nil || pane != "w2:p1" {
		t.Fatalf("pane = %q, err = %v", pane, err)
	}
	if !f.called("workspace focus w2") {
		t.Errorf("calls = %v", f.calls)
	}
}

func TestOpenCreatesSpace(t *testing.T) {
	f := &fakeHerdr{replies: map[string]string{
		"pane list": panesJSON, "workspace list": spacesJSON, "workspace create": newTabOut,
	}}
	pane, err := openInHerdr(f.run, "", "sid", true, "/brand/new-dir", "claude --resume sid")
	if err != nil || pane != "w1:p9" {
		t.Fatalf("pane = %q, err = %v", pane, err)
	}
	if !f.called("workspace create --cwd /brand/new-dir --label new-dir --focus") || f.called("workspace focus") {
		t.Errorf("calls = %v", f.calls)
	}
}

func TestOpenReportsErrors(t *testing.T) {
	f := &fakeHerdr{replies: map[string]string{"pane list": "ERR"}}
	if _, err := openInHerdr(f.run, "", "sid", true, "/repo", "claude --resume sid"); err == nil {
		t.Error("want an error when pane list fails")
	}
	f = &fakeHerdr{replies: map[string]string{
		"pane list": panesJSON, "workspace list": spacesJSON, "workspace create": `{"result":{}}`,
	}}
	if _, err := openInHerdr(f.run, "", "sid", true, "/nowhere", "claude --resume sid"); err == nil {
		t.Error("want an error when herdr reports no pane")
	}
}

func TestLiveSessions(t *testing.T) {
	f := &fakeHerdr{replies: map[string]string{"pane list": panesJSON}}
	live := liveSessions(f.run)
	if len(live) != 1 || live["live-id"] != "w1:p1" {
		t.Errorf("live = %v", live)
	}
	f = &fakeHerdr{replies: map[string]string{"pane list": "ERR"}}
	if got := liveSessions(f.run); len(got) != 0 {
		t.Errorf("live = %v, want none on error", got)
	}
}

func TestResumeLine(t *testing.T) {
	t.Setenv("ASGOTOSESSION_OPENER", "")
	one := &session{id: "abc"}
	if got := resumeLine(one); got != "claude --resume abc" {
		t.Errorf("one account: %q", got)
	}
	t.Setenv("ASGOTOSESSION_OPENER", "myclaude  --flag")
	if got := resumeLine(one); got != "myclaude --flag --resume abc" {
		t.Errorf("opener: %q", got)
	}
	t.Setenv("ASGOTOSESSION_OPENER", "")
	if got := resumeLine(&session{id: "it's"}); got != `claude --resume 'it'\''s'` {
		t.Errorf("an id is quoted for the shell: %q", got)
	}
	// More than one account: the line names the session's own.
	work := &session{id: "abc", pin: true, account: "syft", configDir: "/Users/me/my accounts/.claude-syft"}
	if got := resumeLine(work); got != "CLAUDE_CONFIG_DIR='/Users/me/my accounts/.claude-syft' claude --resume abc" {
		t.Errorf("another account: %q", got)
	}
	personal := &session{id: "abc", pin: true, account: "personal"}
	if got := resumeLine(personal); got != "(unset CLAUDE_CONFIG_DIR; claude --resume abc)" {
		t.Errorf("personal: %q", got)
	}
	// An account with a config dir names it even alone; personal alone is
	// the plain command.
	alone := &session{id: "abc", account: "work", configDir: "/Users/me/.claude-work"}
	if got := resumeLine(alone); got != "CLAUDE_CONFIG_DIR=/Users/me/.claude-work claude --resume abc" {
		t.Errorf("the only account, not personal: %q", got)
	}
	if got := resumeLine(&session{id: "abc", account: "personal"}); got != "claude --resume abc" {
		t.Errorf("personal alone: %q", got)
	}
	t.Setenv("ASGOTOSESSION_OPENER", "/opt/my tools/claude")
	if got := resumeLine(work); got != "CLAUDE_CONFIG_DIR='/Users/me/my accounts/.claude-syft' /opt/my tools/claude --resume abc" {
		// strings.Fields splits the opener: a path with spaces is two words (opener.go).
		t.Errorf("opener with an account: %q", got)
	}
}

// TestExecPlan covers resuming outside herdr: one account runs the command as
// always; more go through the interactive shell, or, with an opener or no
// $SHELL, run directly with CLAUDE_CONFIG_DIR set or removed.
func TestExecPlan(t *testing.T) {
	environ := []string{"HOME=/Users/me", "CLAUDE_CONFIG_DIR=/Users/me/.claude-mas"}
	work := &session{id: "abc", pin: true, account: "syft", configDir: "/Users/me/a b/.claude-syft"}
	personal := &session{id: "abc", pin: true, account: "personal"}

	t.Setenv("ASGOTOSESSION_OPENER", "")
	argv, env := execPlan(&session{id: "abc"}, environ, "/bin/zsh")
	if strings.Join(argv, "|") != "claude|--resume|abc" || strings.Join(env, "|") != strings.Join(environ, "|") {
		t.Errorf("one account: %q %q", argv, env)
	}
	argv, env = execPlan(work, environ, "/bin/zsh")
	if strings.Join(argv, "|") != "/bin/zsh|-ic|CLAUDE_CONFIG_DIR='/Users/me/a b/.claude-syft' claude --resume abc" || len(env) != 2 {
		t.Errorf("the shell, another account: %q %q", argv, env)
	}
	argv, _ = execPlan(personal, environ, "/bin/zsh")
	if strings.Join(argv, "|") != "/bin/zsh|-ic|(unset CLAUDE_CONFIG_DIR; claude --resume abc)" {
		t.Errorf("the shell, personal: %q", argv)
	}
	argv, env = execPlan(work, environ, "")
	if strings.Join(argv, "|") != "claude|--resume|abc" || strings.Join(env, "|") != "HOME=/Users/me|CLAUDE_CONFIG_DIR=/Users/me/a b/.claude-syft" {
		t.Errorf("no shell, another account: %q %q", argv, env)
	}
	alone := &session{id: "abc", account: "work", configDir: "/Users/me/.claude-work"}
	argv, env = execPlan(alone, environ, "/bin/zsh")
	if strings.Join(argv, "|") != "/bin/zsh|-ic|CLAUDE_CONFIG_DIR=/Users/me/.claude-work claude --resume abc" || len(env) != 2 {
		t.Errorf("the shell, the only account: %q %q", argv, env)
	}
	argv, env = execPlan(&session{id: "abc", account: "personal"}, environ, "/bin/zsh")
	if strings.Join(argv, "|") != "claude|--resume|abc" || strings.Join(env, "|") != strings.Join(environ, "|") {
		t.Errorf("personal alone runs directly, untouched: %q %q", argv, env)
	}
	t.Setenv("ASGOTOSESSION_OPENER", "/stub/claude")
	argv, env = execPlan(alone, environ, "/bin/zsh")
	if strings.Join(argv, "|") != "/stub/claude|--resume|abc" || strings.Join(env, "|") != "HOME=/Users/me|CLAUDE_CONFIG_DIR=/Users/me/.claude-work" {
		t.Errorf("an opener, the only account: %q %q", argv, env)
	}
	argv, env = execPlan(personal, environ, "/bin/zsh")
	if strings.Join(argv, "|") != "/stub/claude|--resume|abc" || strings.Join(env, "|") != "HOME=/Users/me" {
		t.Errorf("an opener, personal: the variable is removed, never set to ~/.claude: %q %q", argv, env)
	}
}

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"plain-word_1.2": "plain-word_1.2", "": "''", "a b": "'a b'", "it's": `'it'\''s'`, "$HOME": "'$HOME'",
		"=ls": "'=ls'", "a=b": "a=b",
	} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestResumeLineInAShell runs the line a herdr pane gets through sh, and zsh
// when there is one, with a claude() function that prints what it got: the
// words arrive whole (an id starting with "=", a config dir with spaces) and
// CLAUDE_CONFIG_DIR is the session's account's, or unset for personal.
func TestResumeLineInAShell(t *testing.T) {
	t.Setenv("ASGOTOSESSION_OPENER", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "/bogus")
	const fn = `claude() { for a in "$@"; do printf '<%s>' "$a"; done; printf ' %s\n' "${CLAUDE_CONFIG_DIR-unset}"; }; `
	cases := []struct {
		s    *session
		want string
	}{
		{&session{id: "=ls", pin: true, account: "syft", configDir: "/tmp/my accounts/.claude-syft"}, "<--resume><=ls> /tmp/my accounts/.claude-syft"},
		{&session{id: "=ls", pin: true, account: "personal"}, "<--resume><=ls> unset"},
		{&session{id: "it's here"}, "<--resume><it's here> /bogus"},
	}
	for _, sh := range []string{"sh", "zsh"} {
		bin, err := exec.LookPath(sh)
		if err != nil {
			if sh == "sh" {
				t.Fatal("no sh")
			}
			continue
		}
		for _, c := range cases {
			line := resumeLine(c.s)
			cmd := exec.Command(bin, "-c", fn+line)
			cmd.Env = append(os.Environ(), "CLAUDE_CONFIG_DIR=/bogus")
			out, err := cmd.CombinedOutput()
			if got := strings.TrimSpace(string(out)); err != nil || got != c.want {
				t.Errorf("%s -c %q: %q (%v), want %q", sh, line, got, err, c.want)
			}
		}
	}
}
