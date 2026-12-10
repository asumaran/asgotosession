package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// TestHereRoots: at the root of a main checkout "here" covers its live
// worktrees; inside a worktree, or below the root, the directory alone; a
// worktree registration whose dir is gone is left out.
func TestHereRoots(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	base, err := filepath.EvalSymlinks(t.TempDir()) // git reports real paths
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(base, "repo")
	sub := filepath.Join(repo, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "init", "-q", "-b", "main")
	runGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init")
	wt := filepath.Join(base, "wt", "feature")
	stale := filepath.Join(base, "wt", "stale")
	runGit(t, repo, "worktree", "add", "-q", "-b", "feature", wt)
	runGit(t, repo, "worktree", "add", "-q", "-b", "stale", stale)
	if err := os.RemoveAll(stale); err != nil {
		t.Fatal(err)
	}

	sc := hereRoots(repo)
	if strings.Join(sc.roots, ",") != repo+","+wt || sc.worktrees != 1 {
		t.Errorf("main checkout: %+v", sc)
	}
	if sc := hereRoots(wt); strings.Join(sc.roots, ",") != wt || sc.worktrees != 0 {
		t.Errorf("a worktree: %+v", sc)
	}
	if sc := hereRoots(sub); strings.Join(sc.roots, ",") != sub || sc.worktrees != 0 {
		t.Errorf("below the root: %+v", sc)
	}
	plain := filepath.Join(base, "plain")
	os.Mkdir(plain, 0o755)
	if sc := hereRoots(plain); strings.Join(sc.roots, ",") != plain {
		t.Errorf("not a repository: %+v", sc)
	}
	if sc := hereRoots(""); sc.roots != nil {
		t.Errorf("no directory: %+v", sc)
	}

	// A session of the worktree shows from the main checkout, not the other
	// way around.
	sessions := []*session{{id: "w", cwd: wt, dirs: []string{wt}}, {id: "r", cwd: repo, dirs: []string{repo}}}
	if got := len(visibleSessions(sessions, false, sc.roots)); got != 2 {
		t.Errorf("from the main checkout: %d sessions, want 2", got)
	}
	if got := visibleSessions(sessions, false, hereRoots(wt).roots); len(got) != 1 || got[0].id != "w" {
		t.Errorf("from the worktree: %d sessions, want its own", len(got))
	}

	// The border says the worktrees count.
	m := newModel(sessions, "", options{dir: repo, here: true})
	if s := m.status(); !strings.Contains(s, " +worktrees]") || len(m.rows) != 2 {
		t.Errorf("status = %q, rows = %d", s, len(m.rows))
	}
	if s := newModel(sessions, "", options{dir: wt, here: true}).status(); strings.Contains(s, "+worktrees") {
		t.Errorf("status in a worktree = %q", s)
	}
}

// TestHereRootsSeparateGitDir: a main checkout whose git dir lives elsewhere
// still gets its worktrees; one git marks prunable is left out even when a
// directory sits at its path.
func TestHereRootsSeparateGitDir(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(base, "repo")
	runGit(t, base, "init", "-q", "-b", "main", "--separate-git-dir", filepath.Join(base, "gitdir"), repo)
	runGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init")
	wt := filepath.Join(base, "wt", "feature")
	orphan := filepath.Join(base, "wt", "orphan")
	runGit(t, repo, "worktree", "add", "-q", "-b", "feature", wt)
	runGit(t, repo, "worktree", "add", "-q", "-b", "orphan", orphan)
	// The orphan's dir stays but loses its link to the repository: git
	// reports it prunable.
	if err := os.Remove(filepath.Join(orphan, ".git")); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "-C", repo, "worktree", "list", "--porcelain")
	out, _ := cmd.Output()
	if !strings.Contains(string(out), "prunable") {
		t.Fatalf("fixture: git does not mark the orphan prunable:\n%s", out)
	}
	sc := hereRoots(repo)
	if strings.Join(sc.roots, ",") != repo+","+wt || sc.worktrees != 1 {
		t.Errorf("separate git dir: %+v, want the repo and its live worktree", sc)
	}
}

// TestHereRootsThroughASymlink: entered through a symlink, the scope has the
// path as given, the real one and the worktrees.
func TestHereRootsThroughASymlink(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	base := t.TempDir() // not resolved: on macOS it is itself behind a symlink
	repo := filepath.Join(base, "repo")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "init", "-q", "-b", "main")
	runGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init")
	wt := filepath.Join(base, "wt")
	runGit(t, repo, "worktree", "add", "-q", "-b", "feature", wt)
	link := filepath.Join(base, "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	realRepo, _ := filepath.EvalSymlinks(repo)
	realWt, _ := filepath.EvalSymlinks(wt)
	sc := hereRoots(link)
	has := map[string]bool{}
	for _, r := range sc.roots {
		has[r] = true
	}
	if sc.worktrees != 1 || !has[link] || !has[realRepo] || !has[realWt] {
		t.Errorf("through a symlink: %+v, want %s, %s and %s", sc, link, realRepo, realWt)
	}
	sessions := []*session{{id: "w", cwd: realWt, dirs: []string{realWt}}}
	if got := len(visibleSessions(sessions, false, sc.roots)); got != 1 {
		t.Errorf("the worktree's session from the symlink: %d", got)
	}
}
