package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cliHome is a HOME with a personal account holding one transcript that says
// "needle", a herdr that logs any call, and its own state dir.
func cliHome(t *testing.T) (home, herdrLog string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_PROJECTS_DIR", "")
	t.Setenv("HERDR_PLUGIN_STATE_DIR", t.TempDir())
	t.Setenv("HERDR_ENV", "1")
	herdrLog = filepath.Join(t.TempDir(), "herdr.log")
	herdrScript(t, `echo "$@" >> '`+herdrLog+`'; echo '{}'`)
	proj := filepath.Join(home, ".claude", "projects", "p")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	ixTranscript(t, proj, "11111111-aaaa", ixUser("the needle is here"))
	return home, herdrLog
}

// TestIndexMainFailsOnALoadError: an account that cannot be listed makes
// -index exit 1, after what could be listed is indexed; herdr is never asked.
func TestIndexMainFailsOnALoadError(t *testing.T) {
	home, herdrLog := cliHome(t)
	bad := filepath.Join(home, ".claude-bad", "projects")
	if err := os.MkdirAll(bad, 0o755); err != nil {
		t.Fatal(err)
	}
	os.Chmod(bad, 0o000)
	t.Cleanup(func() { os.Chmod(bad, 0o755) })
	var out, errw strings.Builder
	if code := indexMain(&out, &errw); code != 1 {
		t.Errorf("-index with an unreadable account exits %d (stderr %q)", code, errw.String())
	}
	if !strings.Contains(out.String(), "indexed 1 of 1") || !strings.Contains(errw.String(), "permission denied") {
		t.Errorf("the rest is indexed and the error said: %q / %q", out.String(), errw.String())
	}
	if _, err := os.Stat(herdrLog); !os.IsNotExist(err) {
		t.Error("-index asked herdr for live sessions")
	}
	os.Chmod(bad, 0o755)
	out.Reset()
	if code := indexMain(&out, &errw); code != 0 {
		t.Errorf("-index with every account readable exits %d", code)
	}
}

// TestGrepMain: -dump -grep searches without asking herdr, and a query
// without terms is a usage error.
func TestGrepMain(t *testing.T) {
	_, herdrLog := cliHome(t)
	var out, errw strings.Builder
	if code := grepMain(&out, &errw, options{query: "needle", content: true, all: true}); code != 0 ||
		!strings.Contains(out.String(), "11111111-aaaa") {
		t.Fatalf("code %d, out %q, err %q", code, out.String(), errw.String())
	}
	if _, err := os.Stat(herdrLog); !os.IsNotExist(err) {
		t.Error("-dump -grep asked herdr for live sessions")
	}
	out.Reset()
	errw.Reset()
	if code := grepMain(&out, &errw, options{query: `"`, content: true, all: true}); code != 2 || out.Len() != 0 ||
		!strings.Contains(errw.String(), "nothing to search for") {
		t.Errorf("a bare quote: code %d, out %q, err %q", code, out.String(), errw.String())
	}
}
