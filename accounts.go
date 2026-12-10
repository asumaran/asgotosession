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

// accounts lists the accounts, personal first and the rest by name. With
// CLAUDE_PROJECTS_DIR there is exactly one, without a name or a config dir:
// resuming then works as it did before accounts existed.
func accounts() []account {
	if p := os.Getenv("CLAUDE_PROJECTS_DIR"); p != "" {
		return []account{{projectsDir: p}}
	}
	home := homeDir()
	out := []account{{name: personalAccount, projectsDir: filepath.Join(home, ".claude", "projects")}}
	dirs, _ := filepath.Glob(filepath.Join(home, ".claude-*"))
	sort.Strings(dirs)
	for _, d := range dirs {
		if !dirExists(filepath.Join(d, "projects")) {
			continue // ~/.claude-*.json and the like, or a dir that never held a session
		}
		out = append(out, account{
			name:        strings.TrimPrefix(filepath.Base(d), ".claude-"),
			configDir:   d,
			projectsDir: filepath.Join(d, "projects"),
		})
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
