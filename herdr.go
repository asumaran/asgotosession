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
// file name, the opener from the environment). With more than one account
// the line names the session's own: CLAUDE_CONFIG_DIR set to its dir, or
// unset in a subshell for the personal one. Never CLAUDE_CONFIG_DIR=~/.claude:
// with the variable set Claude Code keeps its state in
// $CLAUDE_CONFIG_DIR/.claude.json, which is a new, unconfigured account.
// Both forms work with a claude() shell function and without one.
func resumeLine(s *session) string {
	words := make([]string, 0, 4)
	for _, w := range resumeWords(s) {
		words = append(words, shellQuote(w))
	}
	line := strings.Join(words, " ")
	switch {
	case !s.pin:
		return line
	case s.configDir != "":
		return "CLAUDE_CONFIG_DIR=" + shellQuote(s.configDir) + " " + line
	}
	return "(unset CLAUDE_CONFIG_DIR; " + line + ")"
}

// execPlan is what the process becomes to resume outside herdr: argv, with
// the program to look up first, and the environment. With one account it is
// the command alone, as always. With more, the default launcher goes through
// the user's interactive shell ($SHELL -ic), so a claude() function there
// applies (an account may need what it adds); an opener, or no $SHELL, runs
// directly with CLAUDE_CONFIG_DIR set or removed.
func execPlan(s *session, environ []string, shell string) (argv, env []string) {
	argv = resumeWords(s)
	if !s.pin {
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
	if s.configDir != "" {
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
	return openInHerdr(run, s.pane, s.cwd, resumeLine(s))
}

// openInHerdr puts a session on screen and returns the pane that still has
// to take the focus once herdr recognizes the agent in it ("" when the
// session was already live and is focused already). live is the pane the
// chosen row is live in (markLive), "" for none: herdr knows a live session
// by id only, and the same id may be in two accounts, so only the row that
// carries the pane goes there; any other runs line (resumeLine), its own
// command.
func openInHerdr(run runner, live, cwd, line string) (string, error) {
	if live != "" {
		_, err := run("agent", "focus", live)
		return "", err
	}
	panes, err := listPanes(run)
	if err != nil {
		return "", fmt.Errorf("herdr pane list: %w", err)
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
	} else {
		out, err := run("workspace", "create", "--cwd", cwd, "--label", filepath.Base(cwd), "--focus")
		if err != nil {
			return "", fmt.Errorf("herdr workspace create: %w", err)
		}
		if pane, err = rootPaneID(out); err != nil {
			return "", err
		}
	}

	if _, err := run("pane", "run", pane, line); err != nil {
		return "", fmt.Errorf("herdr pane run: %w", err)
	}
	return pane, nil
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
