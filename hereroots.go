package main

// What "here" covers: the directory the popup was opened from and, when that
// is the root of a repository's main checkout, its live worktrees too. Inside
// a worktree, or anywhere below a root, it is that directory alone. Worked
// out once (git runs here) and kept by the caller: the list is filtered on
// every key and every frame.

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// hereScope is the set of roots a session must have worked in to show under
// "this dir".
type hereScope struct {
	roots     []string // the directory, its canonical form when that differs, and the worktrees
	worktrees int      // how many live worktrees joined the main checkout
}

const gitTimeout = 2 * time.Second

// hereRoots works out the scope of dir. Git failing, or missing, leaves the
// directory alone.
func hereRoots(dir string) hereScope {
	if dir == "" {
		return hereScope{}
	}
	sc := hereScope{roots: []string{dir}}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return sc
	}
	if real != dir {
		sc.roots = append(sc.roots, real)
	}
	out, err := git(real, "rev-parse", "--show-toplevel", "--git-dir", "--git-common-dir")
	if err != nil {
		return sc
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 3 || lines[0] != real {
		return sc // below the root, or not a repository
	}
	// The main checkout is the one whose git dir is the common one; a linked
	// worktree has a git dir of its own under it. Compared resolved, so a
	// checkout whose git dir lives elsewhere (--separate-git-dir) still is.
	if gitPath(real, lines[1]) != gitPath(real, lines[2]) {
		return sc // a linked worktree: that worktree alone
	}
	out, err = git(real, "worktree", "list", "--porcelain")
	if err != nil {
		return sc
	}
	for _, p := range liveWorktrees(string(out)) {
		if p == real || p == dir || !dirExists(p) {
			continue // the main checkout itself, or a registration whose dir is gone
		}
		sc.roots = append(sc.roots, p)
		if r, err := filepath.EvalSymlinks(p); err == nil && r != p {
			sc.roots = append(sc.roots, r)
		}
		sc.worktrees++
	}
	return sc
}

// gitPath is a path git printed, made absolute against dir and resolved.
func gitPath(dir, p string) string {
	if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// liveWorktrees reads `git worktree list --porcelain`: one block per
// worktree, blank-line separated, the main checkout first. That first block
// is skipped (with a separate git dir git names it by the git dir, not the
// checkout). A block git marks prunable is left out, even when something
// sits at its path: git no longer counts it.
func liveWorktrees(porcelain string) []string {
	var out []string
	for i, block := range strings.Split(strings.TrimSpace(porcelain), "\n\n") {
		if i == 0 {
			continue
		}
		path, prunable := "", false
		for _, l := range strings.Split(block, "\n") {
			if p, ok := strings.CutPrefix(l, "worktree "); ok {
				path = p
			}
			if l == "prunable" || strings.HasPrefix(l, "prunable ") {
				prunable = true
			}
		}
		if path != "" && !prunable {
			out = append(out, path)
		}
	}
	return out
}

func git(dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	return exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).Output()
}
