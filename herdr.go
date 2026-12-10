package main

// Everything that talks to herdr, through its CLI. Resuming happens AFTER the
// TUI exits (quitting is what closes the popup): go to the pane where the
// session is already live, or reuse an idle shell in the space of its
// directory, or open a tab there, or create the space.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// runner executes a herdr CLI command and returns its stdout.
type runner func(args ...string) ([]byte, error)

func inHerdr() bool {
	return os.Getenv("HERDR_ENV") == "1"
}

// ---- herdr CLI JSON shapes ----

type paneInfo struct {
	PaneID       string  `json:"pane_id"`
	WorkspaceID  string  `json:"workspace_id"`
	Cwd          string  `json:"cwd"`
	Agent        *string `json:"agent"`
	AgentSession *struct {
		Value string `json:"value"`
	} `json:"agent_session"`
}

type workspaceInfo struct {
	WorkspaceID string `json:"workspace_id"`
	Worktree    *struct {
		CheckoutPath string `json:"checkout_path"`
	} `json:"worktree"`
}

func listPanes(run runner) ([]paneInfo, error) {
	out, err := run("pane", "list")
	if err != nil {
		return nil, err
	}
	var resp struct {
		Result struct {
			Panes []paneInfo `json:"panes"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, err
	}
	return resp.Result.Panes, nil
}

func listWorkspaces(run runner) ([]workspaceInfo, error) {
	out, err := run("workspace", "list")
	if err != nil {
		return nil, err
	}
	var resp struct {
		Result struct {
			Workspaces []workspaceInfo `json:"workspaces"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, err
	}
	return resp.Result.Workspaces, nil
}

// liveSessions maps session id → pane for the sessions running right now;
// an id live in more than one pane keeps the first.
func liveSessions(run runner) map[string]string {
	live := map[string]string{}
	panes, err := listPanes(run)
	if err != nil {
		return live
	}
	for _, p := range panes {
		if p.AgentSession == nil || p.AgentSession.Value == "" {
			continue
		}
		if _, ok := live[p.AgentSession.Value]; !ok {
			live[p.AgentSession.Value] = p.PaneID
		}
	}
	return live
}

// isIdleShell reports whether nothing but the shell runs in the pane.
func isIdleShell(run runner, pane string) bool {
	out, err := run("pane", "process-info", "--pane", pane)
	if err != nil {
		return false
	}
	var resp struct {
		Result struct {
			ProcessInfo struct {
				ForegroundPGID *int `json:"foreground_process_group_id"`
				ShellPID       *int `json:"shell_pid"`
			} `json:"process_info"`
		} `json:"result"`
	}
	if json.Unmarshal(out, &resp) != nil {
		return false
	}
	pi := resp.Result.ProcessInfo
	return pi.ForegroundPGID != nil && pi.ShellPID != nil && *pi.ForegroundPGID == *pi.ShellPID
}

// rootPaneID reads the pane a `tab create` / `workspace create` call made.
func rootPaneID(out []byte) (string, error) {
	var resp struct {
		Result struct {
			RootPane struct {
				PaneID string `json:"pane_id"`
			} `json:"root_pane"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return "", err
	}
	if resp.Result.RootPane.PaneID == "" {
		return "", fmt.Errorf("herdr did not report the new pane")
	}
	return resp.Result.RootPane.PaneID, nil
}

// ---- resuming ----

// claudeCommand is the command used to resume, as words.
// ASGOTOSESSION_OPENER replaces it, e.g. a wrapper or extra flags (opener.go).
func claudeCommand() []string {
	if f := openerArgv("asgotosession"); len(f) > 0 {
		return f
	}
	return []string{"claude"}
}

// resumeWords is the command that resumes a session, as words.
func resumeWords(s *session) []string {
	return append(claudeCommand(), "--resume", s.id)
}

// resumeLine is the resume command as a line for a shell, the text typed
// into a herdr pane. Every word is quoted for the shell (the id comes from a
// file name, the opener from the environment). The line names the session's
// account (envMode): CLAUDE_CONFIG_DIR set to its dir for an account with a
// config dir of its own, even when it is the only one (without the variable
// claude would open ~/.claude); unset in a subshell for the personal one
// when other accounts exist; the plain command for personal alone or
// CLAUDE_PROJECTS_DIR. Never CLAUDE_CONFIG_DIR=~/.claude: with the variable
// set Claude Code keeps its state in $CLAUDE_CONFIG_DIR/.claude.json, which
// is a new, unconfigured account. Both forms work with a claude() shell
// function and without one.
func resumeLine(s *session) string {
	words := make([]string, 0, 4)
	for _, w := range resumeWords(s) {
		words = append(words, shellQuote(w))
	}
	line := strings.Join(words, " ")
	switch envMode(s) {
	case envSet:
		return "CLAUDE_CONFIG_DIR=" + shellQuote(s.configDir) + " " + line
	case envUnset:
		return "(unset CLAUDE_CONFIG_DIR; " + line + ")"
	}
	return line
}

// What resuming does with CLAUDE_CONFIG_DIR.
const (
	envKeep  = iota // the plain command: personal alone, or CLAUDE_PROJECTS_DIR
	envSet          // set to the account's config dir
	envUnset        // removed: personal, with other accounts on the machine
)

func envMode(s *session) int {
	switch {
	case s.configDir != "":
		return envSet
	case s.pin:
		return envUnset
	}
	return envKeep
}

// execPlan is what the process becomes to resume outside herdr: argv, with
// the program to look up first, and the environment. With the plain command
// (envKeep) it is the command alone, as always. Otherwise the default
// launcher goes through the user's interactive shell ($SHELL -ic), so a
// claude() function there applies (an account may need what it adds); an
// opener, or no $SHELL, runs directly with CLAUDE_CONFIG_DIR set or removed.
func execPlan(s *session, environ []string, shell string) (argv, env []string) {
	argv = resumeWords(s)
	mode := envMode(s)
	if mode == envKeep {
		return argv, environ
	}
	if len(openerArgv("asgotosession")) == 0 && shell != "" {
		return []string{shell, "-ic", resumeLine(s)}, environ
	}
	env = make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		if !strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") {
			env = append(env, kv)
		}
	}
	if mode == envSet {
		env = append(env, "CLAUDE_CONFIG_DIR="+s.configDir)
	}
	return argv, env
}

// shellQuote quotes a word for a POSIX shell when it needs it. A leading
// "=" needs it too: zsh expands =cmd to the command's path.
func shellQuote(w string) string {
	if w != "" && !strings.HasPrefix(w, "=") && strings.Trim(w, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@%+=:,./-") == "" {
		return w
	}
	return "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
}

// resumeInHerdr resumes the session the user chose, in herdr.
func resumeInHerdr(run runner, s *session) (string, error) {
	return openInHerdr(run, s.pane, s.id, !s.dupID, s.cwd, resumeLine(s))
}

// openInHerdr puts a session on screen and returns the pane that still has
// to take the focus once herdr recognizes the agent in it ("" when the
// session was already live and is focused already). herdr knows a live
// session by id only, and the same id may be in two accounts:
//   - live is the pane the chosen row was marked live in (markLive): it is
//     focused if it still runs that session;
//   - when the id is unique in the list (lookup), any pane running it now
//     is focused, so a session that went live while the popup was open, or
//     that the first pane list missed, is not started twice;
//   - otherwise the row's own command (line, resumeLine) runs, also when
//     the pane it was marked live in is gone.
func openInHerdr(run runner, live, id string, lookup bool, cwd, line string) (string, error) {
	panes, err := listPanes(run)
	if err != nil {
		return "", fmt.Errorf("herdr pane list: %w", err)
	}
	for _, p := range panes {
		runs := p.AgentSession != nil && p.AgentSession.Value == id
		if runs && (p.PaneID == live || lookup) {
			_, err := run("agent", "focus", p.PaneID)
			return "", err
		}
	}

	ws := ""
	if spaces, err := listWorkspaces(run); err == nil {
		for _, w := range spaces {
			if w.Worktree != nil && w.Worktree.CheckoutPath == cwd {
				ws = w.WorkspaceID
				break
			}
		}
	}
	if ws == "" {
		for _, p := range panes {
			if p.Cwd == cwd {
				ws = p.WorkspaceID
				break
			}
		}
	}

	pane := ""
	if ws != "" {
		for _, p := range panes {
			if p.WorkspaceID == ws && p.Cwd == cwd && p.Agent == nil && isIdleShell(run, p.PaneID) {
				pane = p.PaneID
				break
			}
		}
		if _, err := run("workspace", "focus", ws); err != nil {
			return "", fmt.Errorf("herdr workspace focus: %w", err)
		}
		if pane == "" {
			out, err := run("tab", "create", "--workspace", ws, "--cwd", cwd, "--label", "claude", "--focus")
			if err != nil {
				return "", fmt.Errorf("herdr tab create: %w", err)
			}
			if pane, err = rootPaneID(out); err != nil {
				return "", err
			}
		}
	} else if pane, err = openSpace(run, cwd); err != nil {
		return "", err
	}

	if _, err := run("pane", "run", pane, line); err != nil {
		return "", fmt.Errorf("herdr pane run: %w", err)
	}
	return pane, nil
}

// openSpace opens a space for cwd, which has none, and returns the pane the
// resume command runs in, sitting in cwd. A directory inside a git checkout
// opens with `worktree open` from the repo's main checkout, so herdr files a
// linked worktree under its repo in the sidebar and the main checkout as the
// repo's own workspace (`workspace create` would make a top-level space of
// its own). Anything else, or a `worktree open` that fails, gets
// `workspace create` as before. Once `worktree open` succeeded nothing falls
// back: that would leave a second space for the same directory.
func openSpace(run runner, cwd string) (string, error) {
	if co, ok := gitCheckout(cwd); ok {
		if out, err := run("worktree", "open", "--cwd", co.root, "--path", co.top, "--focus"); err == nil {
			return worktreePane(run, out, cwd, co.atTop)
		}
	}
	out, err := run("workspace", "create", "--cwd", cwd, "--label", filepath.Base(cwd), "--focus")
	if err != nil {
		return "", fmt.Errorf("herdr workspace create: %w", err)
	}
	return rootPaneID(out)
}

// worktreePane is the pane to resume in after `worktree open` answered out:
// the root pane of the workspace it just made, when that pane sits in cwd
// (the checkout's top); otherwise (cwd is below the top, or the workspace
// was already open and its root pane may be busy) a new tab in cwd.
func worktreePane(run runner, out []byte, cwd string, atTop bool) (string, error) {
	var resp struct {
		Result struct {
			Workspace struct {
				WorkspaceID string `json:"workspace_id"`
			} `json:"workspace"`
			RootPane struct {
				PaneID string `json:"pane_id"`
			} `json:"root_pane"`
			AlreadyOpen bool `json:"already_open"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return "", fmt.Errorf("herdr worktree open: %w", err)
	}
	r := resp.Result
	if atTop && !r.AlreadyOpen && r.RootPane.PaneID != "" {
		return r.RootPane.PaneID, nil
	}
	if r.Workspace.WorkspaceID == "" {
		return "", fmt.Errorf("herdr did not report the opened workspace")
	}
	out, err := run("tab", "create", "--workspace", r.Workspace.WorkspaceID, "--cwd", cwd, "--label", "claude", "--focus")
	if err != nil {
		return "", fmt.Errorf("herdr tab create: %w", err)
	}
	return rootPaneID(out)
}

// checkout is where a directory sits in git: the root of its repo's main
// checkout (what `worktree open` takes as --cwd; herdr refuses a linked
// worktree there), the top of its own checkout, and whether the directory is
// that top.
type checkout struct {
	root, top string
	atTop     bool
}

// gitCheckout works out the checkout of dir with one git call, bounded by
// gitTimeout. Not a work tree, or git failing, is not ok.
func gitCheckout(dir string) (checkout, bool) {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return checkout{}, false
	}
	out, err := git(real, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-dir", "--git-common-dir")
	if err != nil {
		return checkout{}, false
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 3 || lines[0] == "" {
		return checkout{}, false
	}
	co := checkout{root: lines[0], top: lines[0], atTop: lines[0] == real}
	// The main checkout is the one whose git dir is the common one (compared
	// resolved, as hereRoots does); a linked worktree's main checkout is the
	// directory that holds the common git dir.
	if gitPath(real, lines[1]) != gitPath(real, lines[2]) {
		co.root = filepath.Dir(gitPath(real, lines[2]))
	}
	return co, true
}

// awaitAgentFocus moves the focus onto the pane once herdr recognizes the
// agent; best effort.
func awaitAgentFocus(run runner, pane string) {
	for i := 0; i < 10; i++ {
		if _, err := run("agent", "focus", pane); err == nil {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// detachAgentFocus runs awaitAgentFocus in a process of its own session, so
// the popup closes right away instead of sitting empty while claude boots.
func detachAgentFocus(pane string) {
	self, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(self, "-await-focus", pane)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	_ = cmd.Start()
}

// runResume is the post-quit work. Outside herdr there is no space to open:
// the process becomes claude, in the session's directory.
func runResume(s *session) error {
	if !dirExists(s.cwd) {
		return fmt.Errorf("%s no longer exists, cannot resume %s there", s.cwd, s.id)
	}
	if !inHerdr() {
		argv, env := execPlan(s, os.Environ(), os.Getenv("SHELL"))
		bin, err := exec.LookPath(argv[0])
		if err != nil {
			return err
		}
		if err := os.Chdir(s.cwd); err != nil {
			return err
		}
		return syscall.Exec(bin, argv, env)
	}
	pane, err := resumeInHerdr(herdrAct, s) // it may create a space: the long timeout
	if err != nil {
		return err
	}
	if pane != "" {
		detachAgentFocus(pane)
	}
	return nil
}
