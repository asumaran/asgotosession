package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeTranscript creates <dir>/<project>/<id>.jsonl with the given mtime.
func writeTranscript(t *testing.T, dir, project, id, body string, mtime time.Time) string {
	t.Helper()
	p := filepath.Join(dir, project)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(p, id+".jsonl")
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	return file
}

func userLine(cwd, text string) string {
	return `{"type":"user","cwd":"` + cwd + `","message":{"content":"` + text + `"}}` + "\n"
}

func TestLoadSessions(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "projects")
	alive := filepath.Join(root, "alive")
	if err := os.Mkdir(alive, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	writeTranscript(t, dir, "-a", "old", userLine(alive, "old one"), now.Add(-2*time.Hour))
	writeTranscript(t, dir, "-a", "new", userLine(alive, "new one"), now.Add(-time.Minute))
	writeTranscript(t, dir, "-b", "gone", userLine(filepath.Join(root, "removed"), "x"), now.Add(-time.Hour))
	writeTranscript(t, dir, "-b", "empty", `{"type":"mode"}`+"\n", now)

	cache := filepath.Join(root, "state", "sessions.json")
	sessions, err := loadSessions([]account{{projectsDir: dir}}, cache)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range sessions {
		ids = append(ids, s.id)
	}
	if got := strings.Join(ids, ","); got != "new,gone,old" {
		t.Fatalf("ids = %s, want newest first without the cwd-less one", got)
	}
	if !sessions[1].missing || sessions[0].missing {
		t.Errorf("missing flags wrong: %+v %+v", sessions[0], sessions[1])
	}

	if got := len(visibleSessions(sessions, false, nil)); got != 2 {
		t.Errorf("default mode lists %d, want 2", got)
	}
	if got := len(visibleSessions(sessions, true, nil)); got != 3 {
		t.Errorf("all mode lists %d, want 3", got)
	}
	if got := len(visibleSessions(sessions, true, []string{alive})); got != 2 {
		t.Errorf("here mode lists %d, want 2", got)
	}

	// The cache answers for unchanged files: a rewrite that keeps mtime and
	// size is not read again, one that changes them is.
	if len(loadCache(cache)) != 4 {
		t.Fatalf("cache has %d entries, want 4", len(loadCache(cache)))
	}
	file := filepath.Join(dir, "-a", "new.jsonl")
	st, _ := os.Stat(file)
	writeTranscript(t, dir, "-a", "new", userLine(alive, "NEW ONE"), st.ModTime())
	sessions, _ = loadSessions([]account{{projectsDir: dir}}, cache)
	if sessions[0].prompt != "new one" {
		t.Errorf("prompt = %q, want the cached one", sessions[0].prompt)
	}
	writeTranscript(t, dir, "-a", "new", userLine(alive, "rewritten"), now)
	sessions, _ = loadSessions([]account{{projectsDir: dir}}, cache)
	if sessions[0].prompt != "rewritten" {
		t.Errorf("prompt = %q, want the rescanned one", sessions[0].prompt)
	}
}

func TestLoadSessionsNoDir(t *testing.T) {
	if _, err := loadSessions([]account{{projectsDir: filepath.Join(t.TempDir(), "nope")}}, ""); err == nil {
		t.Error("want an error for a missing projects dir")
	}
}

// TestLoadSessionsAccounts: every account in one load, with one cache file;
// an account without a projects dir is no error; the same id in two accounts
// is two sessions, told apart by the transcript.
func TestLoadSessionsAccounts(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "work")
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	accts := []account{
		{name: "personal", projectsDir: filepath.Join(root, ".claude", "projects")},
		{name: "syft", configDir: filepath.Join(root, ".claude-syft"), projectsDir: filepath.Join(root, ".claude-syft", "projects")},
		{name: "gone", configDir: filepath.Join(root, ".claude-gone"), projectsDir: filepath.Join(root, ".claude-gone", "projects")},
	}
	now := time.Now()
	mine := writeTranscript(t, accts[0].projectsDir, "-w", "same-id", userLine(work, "mine"), now.Add(-time.Minute))
	theirs := writeTranscript(t, accts[1].projectsDir, "-w", "same-id", userLine(work, "theirs"), now.Add(-time.Minute))
	writeTranscript(t, accts[1].projectsDir, "-w", "other", userLine(work, "other"), now)

	cache := filepath.Join(root, "state", "sessions-v2.json")
	sessions, err := loadSessions(accts, cache)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 3 {
		t.Fatalf("got %d sessions, want 3", len(sessions))
	}
	byFile := map[string]*session{}
	for _, s := range sessions {
		byFile[s.file] = s
		if !s.pin {
			t.Errorf("%s: with more than one account the resume must name it", s.file)
		}
	}
	if s := byFile[mine]; s == nil || s.account != "personal" || s.configDir != "" || s.prompt != "mine" {
		t.Errorf("personal session = %+v", s)
	}
	if s := byFile[theirs]; s == nil || s.account != "syft" || s.configDir != accts[1].configDir || s.prompt != "theirs" {
		t.Errorf("syft session = %+v", s)
	}
	if sessions[0].id != "other" || sessions[1].file > sessions[2].file {
		t.Errorf("order: newest first, then by id and transcript")
	}
	if c := loadCache(cache); len(c) != 3 {
		t.Errorf("one cache for every account, got %d entries", len(c))
	}

	// The live pane goes to the first session with that id, not to both.
	markLive(sessions, map[string]string{"same-id": "w1:p1"})
	if sessions[1].pane != "w1:p1" || sessions[2].pane != "" {
		t.Errorf("live panes: %q %q", sessions[1].pane, sessions[2].pane)
	}

	// No account with a projects dir at all is an error; an empty one is not.
	if _, err := loadSessions(accts[2:], ""); err == nil {
		t.Error("want an error when no account has transcripts")
	}
	empty := account{projectsDir: filepath.Join(root, "empty")}
	if err := os.Mkdir(empty.projectsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if s, err := loadSessions([]account{empty}, ""); err != nil || len(s) != 0 {
		t.Errorf("an empty projects dir: %d sessions, %v", len(s), err)
	}
}

// TestLoadSessionsUnreadable: an account that cannot be read is an error, and
// the others still list.
func TestLoadSessionsUnreadable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	root := t.TempDir()
	ok := account{name: "personal", projectsDir: filepath.Join(root, "ok")}
	bad := account{name: "bad", projectsDir: filepath.Join(root, "bad")}
	writeTranscript(t, ok.projectsDir, "-w", "a", userLine(root, "x"), time.Now())
	if err := os.MkdirAll(bad.projectsDir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(bad.projectsDir, 0o755) })
	sessions, err := loadSessions([]account{ok, bad}, "")
	if err == nil || len(sessions) != 1 {
		t.Errorf("sessions = %d, err = %v; want the readable one and an error", len(sessions), err)
	}
}

// TestCacheFile: the override never shares the cache of every account.
func TestCacheFile(t *testing.T) {
	all := cacheFile([]account{{name: "personal"}, {name: "syft"}})
	one := cacheFile([]account{{name: "personal"}})
	a := cacheFile([]account{{projectsDir: "/x/projects"}})
	b := cacheFile([]account{{projectsDir: "/y/projects"}})
	if filepath.Base(all) != "sessions-v2.json" || one != all {
		t.Errorf("accounts cache = %s, %s", all, one)
	}
	if a == all || a == b || !strings.HasPrefix(filepath.Base(a), "sessions-v2-") {
		t.Errorf("override caches = %s, %s", a, b)
	}
}

// TestAccounts: ~/.claude and every ~/.claude-* with a projects dir; the
// override is one account without a name.
func TestAccounts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_PROJECTS_DIR", "")
	for _, d := range []string{".claude/projects", ".claude-syft/projects", ".claude-able/projects", ".claude-empty"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(home, ".claude-x.json"), []byte("{}"), 0o644)
	var got []string
	for _, a := range accounts() {
		got = append(got, a.name+"="+a.configDir)
	}
	want := "personal=,able=" + filepath.Join(home, ".claude-able") + ",syft=" + filepath.Join(home, ".claude-syft")
	if strings.Join(got, ",") != want {
		t.Errorf("accounts = %s, want %s", strings.Join(got, ","), want)
	}
	t.Setenv("CLAUDE_PROJECTS_DIR", "/p")
	if a := accounts(); len(a) != 1 || a[0].name != "" || a[0].configDir != "" || a[0].projectsDir != "/p" {
		t.Errorf("override = %+v", a)
	}
}

// TestHereByALaterDir: a session that moved shows under every directory it
// worked in; missing still goes by where it started.
func TestHereByALaterDir(t *testing.T) {
	root := t.TempDir()
	start, later := filepath.Join(root, "start"), filepath.Join(root, "later")
	for _, d := range []string{start, later} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(root, "projects")
	body := userLine(start, "begin") + userLine(filepath.Join(later, "sub"), "moved") + userLine(start, "back")
	writeTranscript(t, dir, "-s", "moved", body, time.Now())
	sessions, err := loadSessions([]account{{projectsDir: dir}}, "")
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %d, %v", len(sessions), err)
	}
	s := sessions[0]
	if s.cwd != start || strings.Join(s.dirs, ",") != start+","+filepath.Join(later, "sub") || s.pin {
		t.Errorf("session = %+v", s)
	}
	for _, roots := range [][]string{{start}, {later}, {filepath.Join(later, "sub")}} {
		if len(visibleSessions(sessions, false, roots)) != 1 {
			t.Errorf("not listed under %v", roots)
		}
	}
	if len(visibleSessions(sessions, false, []string{filepath.Join(root, "else")})) != 0 {
		t.Error("listed under a directory it never worked in")
	}
}

func TestInsideDir(t *testing.T) {
	cases := []struct {
		dir, path string
		want      bool
	}{
		{"/a/b", "/a/b", true},
		{"/a/b", "/a/b/c", true},
		{"/a/b", "/a/bc", false},
		{"/a/b/", "/a/b/c", true},
		{"/a/b", "/a", false},
	}
	for _, c := range cases {
		if got := insideDir(c.dir, c.path); got != c.want {
			t.Errorf("insideDir(%q, %q) = %v", c.dir, c.path, got)
		}
	}
}

func TestLabel(t *testing.T) {
	if got := (&session{title: "T", prompt: "P"}).label(); got != "T" {
		t.Errorf("label = %q", got)
	}
	if got := (&session{prompt: "P"}).label(); got != "P" {
		t.Errorf("label = %q", got)
	}
	if got := (&session{}).label(); got != "(untitled)" {
		t.Errorf("label = %q", got)
	}
}

func TestCompactAge(t *testing.T) {
	now := time.Now()
	for d, want := range map[time.Duration]string{
		30 * time.Second: "0m", 90 * time.Minute: "1h", 50 * time.Hour: "2d", 15 * 24 * time.Hour: "2w",
	} {
		if got := compactAge(now.Add(-d), now); got != want {
			t.Errorf("compactAge(%s) = %q, want %q", d, got, want)
		}
	}
}
