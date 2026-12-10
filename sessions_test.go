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

	if !byFile[mine].dupID || !byFile[theirs].dupID || sessions[0].dupID {
		t.Errorf("duplicate ids: %v %v %v", byFile[mine].dupID, byFile[theirs].dupID, sessions[0].dupID)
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
	// A relative override is made absolute: the cache is named after it.
	t.Chdir(home)
	t.Setenv("CLAUDE_PROJECTS_DIR", "rel/projects")
	if a := accounts(); len(a) != 1 || a[0].projectsDir != filepath.Join(home, "rel", "projects") {
		t.Errorf("relative override = %+v", a)
	}
}

// TestAccountsEdges: no personal account without ~/.claude (one other
// account alone resumes plainly); ~/.claude- with no name is no account; a
// name that looks like a pattern is taken literally.
func TestAccountsEdges(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_PROJECTS_DIR", "")
	for _, d := range []string{".claude-work/projects", ".claude-/projects"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	a := accounts()
	if len(a) != 1 || a[0].name != "work" {
		t.Fatalf("accounts = %+v, want work alone", a)
	}
	writeTranscript(t, a[0].projectsDir, "-w", "x", userLine(home, "hi"), time.Now())
	sessions, err := loadSessions(a, "")
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %d, %v", len(sessions), err)
	}
	// Alone, it still resumes with its own config dir: without the variable
	// claude would open ~/.claude, which is not there.
	t.Setenv("ASGOTOSESSION_OPENER", "")
	if got, want := resumeLine(sessions[0]), "CLAUDE_CONFIG_DIR="+shellQuote(a[0].configDir)+" claude --resume x"; got != want {
		t.Errorf("resume line = %q, want %q", got, want)
	}
	argv, env := execPlan(sessions[0], []string{"HOME=" + home}, "")
	if strings.Join(argv, "|") != "claude|--resume|x" || strings.Join(env, "|") != "HOME="+home+"|CLAUDE_CONFIG_DIR="+a[0].configDir {
		t.Errorf("exec plan = %q %q", argv, env)
	}

	if err := os.MkdirAll(filepath.Join(home, ".claude-[w]", "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, a := range accounts() {
		names = append(names, a.name)
	}
	if strings.Join(names, ",") != "[w],work" {
		t.Errorf("accounts = %v", names)
	}

	// Nothing on disk: the personal account, so the list says where it looked.
	empty := t.TempDir()
	t.Setenv("HOME", empty)
	if a := accounts(); len(a) != 1 || a[0].name != personalAccount {
		t.Errorf("no accounts = %+v", a)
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

	// Once the start dir is gone the session is missing: hidden under a dir
	// it later worked in unless -all, and the same after a reload through
	// the disk cache.
	if err := os.Remove(start); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(root, "state", "sessions-v2.json")
	for pass := 0; pass < 2; pass++ {
		sessions, err := loadSessions([]account{{projectsDir: dir}}, cache)
		if err != nil || len(sessions) != 1 || !sessions[0].missing {
			t.Fatalf("pass %d: sessions = %d, %v", pass, len(sessions), err)
		}
		if strings.Join(sessions[0].dirs, ",") != start+","+filepath.Join(later, "sub") {
			t.Errorf("pass %d: dirs = %q", pass, sessions[0].dirs)
		}
		if got := len(visibleSessions(sessions, false, []string{later})); got != 0 {
			t.Errorf("pass %d: a session whose start dir is gone shows without -all", pass)
		}
		if got := len(visibleSessions(sessions, true, []string{later})); got != 1 {
			t.Errorf("pass %d: with -all it shows under its later dir: %d", pass, got)
		}
	}
}

// TestDirsThroughTheCache: every dir of the sessions of two accounts comes
// back the same from the disk cache, without scanning again.
func TestDirsThroughTheCache(t *testing.T) {
	root := t.TempDir()
	a1, a2 := filepath.Join(root, "a1"), filepath.Join(root, "a2")
	accts := []account{
		{name: "personal", projectsDir: filepath.Join(root, ".claude", "projects")},
		{name: "syft", configDir: filepath.Join(root, ".claude-syft"), projectsDir: filepath.Join(root, ".claude-syft", "projects")},
	}
	now := time.Now()
	writeTranscript(t, accts[0].projectsDir, "-p", "one", userLine(a1, "x")+userLine(a2, "y"), now)
	writeTranscript(t, accts[1].projectsDir, "-p", "two", userLine(a2, "x")+userLine(a1, "y"), now.Add(-time.Minute))
	cache := filepath.Join(root, "state", "sessions-v2.json")
	dirsOf := func() string {
		sessions, err := loadSessions(accts, cache)
		if err != nil || len(sessions) != 2 {
			t.Fatalf("sessions = %d, %v", len(sessions), err)
		}
		return sessions[0].account + "=" + strings.Join(sessions[0].dirs, ",") + " " +
			sessions[1].account + "=" + strings.Join(sessions[1].dirs, ",")
	}
	want := "personal=" + a1 + "," + a2 + " syft=" + a2 + "," + a1
	if got := dirsOf(); got != want {
		t.Errorf("scanned: %s, want %s", got, want)
	}
	// Poison the transcripts' content without touching mtime or size: what
	// comes back now can only come from the cache.
	c := loadCache(cache)
	if len(c) != 2 {
		t.Fatalf("cache has %d entries", len(c))
	}
	for f := range c {
		st, _ := os.Stat(f)
		os.WriteFile(f, make([]byte, st.Size()), 0o644)
		os.Chtimes(f, st.ModTime(), st.ModTime())
	}
	if got := dirsOf(); got != want {
		t.Errorf("from the cache: %s, want %s", got, want)
	}
}

// TestCacheSurvivesAnUnreadableAccount: an account that fails to list keeps
// its entries in the cache that is saved.
func TestCacheSurvivesAnUnreadableAccount(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	root := t.TempDir()
	accts := []account{
		{name: "personal", projectsDir: filepath.Join(root, "ok")},
		{name: "bad", configDir: filepath.Join(root, "bad"), projectsDir: filepath.Join(root, "bad", "projects")},
	}
	now := time.Now()
	writeTranscript(t, accts[0].projectsDir, "-w", "a", userLine(root, "x"), now)
	theirs := writeTranscript(t, accts[1].projectsDir, "-w", "b", userLine(root, "y"), now)
	cache := filepath.Join(root, "state", "sessions-v2.json")
	if _, err := loadSessions(accts, cache); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(accts[1].projectsDir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(accts[1].projectsDir, 0o755) })
	// A new transcript in the readable account makes the load save again.
	writeTranscript(t, accts[0].projectsDir, "-w", "c", userLine(root, "z"), now)
	sessions, err := loadSessions(accts, cache)
	if err == nil || len(sessions) != 2 {
		t.Fatalf("sessions = %d, err = %v", len(sessions), err)
	}
	c := loadCache(cache)
	if _, ok := c[theirs]; !ok || len(c) != 3 {
		t.Errorf("cache after a partial load: %d entries, the unreadable account's kept = %v", len(c), ok)
	}
}

// TestLoadSessionsLiteralPath: an account dir whose name looks like a glob
// pattern is listed as it is.
func TestLoadSessionsLiteralPath(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".claude-[work]", "projects")
	writeTranscript(t, dir, "-w", "a", userLine(root, "x"), time.Now())
	os.MkdirAll(filepath.Join(dir, "-w", "a", "subagents"), 0o755)
	writeTranscript(t, filepath.Join(dir, "-w", "a"), "subagents", "deep", userLine(root, "y"), time.Now())
	sessions, err := loadSessions([]account{{name: "[work]", projectsDir: dir}}, "")
	if err != nil || len(sessions) != 1 || sessions[0].id != "a" {
		t.Errorf("sessions = %d, %v; want the one transcript, not the subagent's", len(sessions), err)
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
