package main

// The Claude Code accounts on this machine. Each one is a config dir with its
// own transcripts: ~/.claude (personal) and every ~/.claude-<name> that has a
// projects/ dir. A session belongs to the account whose dir holds its
// transcript, and is resumed with that account (herdr.go).

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// account is one place Claude Code keeps transcripts.
type account struct {
	name        string // "personal", the suffix of ~/.claude-<name>, or "" for CLAUDE_PROJECTS_DIR
	configDir   string // CLAUDE_CONFIG_DIR to resume with; "" means unset
	projectsDir string
}

const personalAccount = "personal"

// accounts lists the accounts: personal (~/.claude, when it exists) first and
// the rest by name. With CLAUDE_PROJECTS_DIR there is exactly one, without a
// name or a config dir: resuming then works as it did before accounts
// existed. So it does with a single account of any kind (loadSessions pins
// the account only when there are more). With no account on disk the
// personal one is listed, so the list says where transcripts were looked for.
func accounts() []account {
	if p := os.Getenv("CLAUDE_PROJECTS_DIR"); p != "" {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs // the cache file is named after it: one spelling per dir
		}
		return []account{{projectsDir: p}}
	}
	home := homeDir()
	personal := account{name: personalAccount, projectsDir: filepath.Join(home, ".claude", "projects")}
	var out []account
	if dirExists(filepath.Join(home, ".claude")) {
		out = append(out, personal)
	}
	// os.ReadDir, not a glob: a dir name is taken literally, never as a
	// pattern (.claude-[work] is a name).
	entries, _ := os.ReadDir(home)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".claude-") && len(e.Name()) > len(".claude-") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, n := range names {
		d := filepath.Join(home, n)
		if !dirExists(filepath.Join(d, "projects")) {
			continue // ~/.claude-*.json and the like, or a dir that never held a session
		}
		out = append(out, account{
			name:        strings.TrimPrefix(n, ".claude-"),
			configDir:   d,
			projectsDir: filepath.Join(d, "projects"),
		})
	}
	if len(out) == 0 {
		return []account{personal}
	}
	return out
}

// accountNames is the accounts as a list for a sentence.
func accountNames(accts []account) string {
	names := make([]string, 0, len(accts))
	for _, a := range accts {
		if a.name != "" {
			names = append(names, a.name)
		} else {
			names = append(names, tildePath(a.projectsDir, homeDir()))
		}
	}
	return strings.Join(names, ", ")
}
