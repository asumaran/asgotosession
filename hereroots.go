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
	out, err := git(real, "rev-parse", "--show-toplevel", "--git-common-dir")
	if err != nil {
		return sc
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 2 || lines[0] != real {
		return sc // below the root, or not a repository
	}
	common := lines[1]
	if !filepath.IsAbs(common) {
		common = filepath.Join(real, common)
	}
	if common != filepath.Join(real, ".git") {
		return sc // a linked worktree: that worktree alone
	}
	out, err = git(real, "worktree", "list", "--porcelain")
	if err != nil {
		return sc
	}
	for _, l := range strings.Split(string(out), "\n") {
		p, ok := strings.CutPrefix(l, "worktree ")
		if !ok || p == real || p == dir || !dirExists(p) {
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

func git(dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	return exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).Output()
}
