package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleTranscript = `{"type":"mode","mode":"default"}
{"type":"user","cwd":"/home/u/wt/shop/fix-ESHOP-1","gitBranch":"fix/ESHOP-1","isSidechain":false,"message":{"role":"user","content":"<local-command-caveat>ignore</local-command-caveat>"}}
{"type":"user","cwd":"/home/u/elsewhere","isSidechain":false,"message":{"role":"user","content":"fix the   canonical\nurl"}}
{"type":"ai-title","aiTitle":"First title","sessionId":"x"}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"On it."},{"type":"tool_use","name":"Bash"}]}}
{"type":"ai-title","aiTitle":"Second title","sessionId":"x"}
`

func TestScanTranscript(t *testing.T) {
	got := scanTranscript(strings.NewReader(sampleTranscript))
	if got.Cwd != "/home/u/wt/shop/fix-ESHOP-1" {
		t.Errorf("cwd = %q, want the first one recorded", got.Cwd)
	}
	if strings.Join(got.Dirs, ",") != "/home/u/wt/shop/fix-ESHOP-1,/home/u/elsewhere" {
		t.Errorf("dirs = %q, want both, first seen first", got.Dirs)
	}
	if got.Branch != "fix/ESHOP-1" {
		t.Errorf("branch = %q", got.Branch)
	}
	if got.Title != "Second title" {
		t.Errorf("title = %q, want the latest ai title", got.Title)
	}
	if got.Prompt != "fix the canonical url" {
		t.Errorf("prompt = %q, want the first typed prompt on one line", got.Prompt)
	}
}

func TestScanTranscriptCustomTitleWins(t *testing.T) {
	in := `{"type":"custom-title","customTitle":"Mine","sessionId":"x"}` + "\n" +
		`{"type":"ai-title","aiTitle":"Generated later","sessionId":"x"}` + "\n"
	if got := scanTranscript(strings.NewReader(in)).Title; got != "Mine" {
		t.Errorf("title = %q, want the custom one", got)
	}
}

func TestScanTranscriptNoTrailingNewline(t *testing.T) {
	in := `{"type":"user","cwd":"/a","message":{"content":"hi"}}`
	if got := scanTranscript(strings.NewReader(in)); got.Cwd != "/a" || got.Prompt != "hi" {
		t.Errorf("got %+v", got)
	}
}

func TestPromptFromBlocks(t *testing.T) {
	line := `{"type":"user","message":{"content":[{"type":"text","text":"<system-reminder>x</system-reminder>"},{"type":"text","text":"real prompt"}]}}`
	if got := promptOf([]byte(line)); got != "real prompt" {
		t.Errorf("prompt = %q", got)
	}
	side := `{"type":"user","isSidechain":true,"message":{"content":"subagent brief"}}`
	if got := promptOf([]byte(side)); got != "" {
		t.Errorf("sidechain prompt = %q, want none", got)
	}
	result := `{"type":"user","message":{"content":[{"type":"tool_result","content":"out"}]}}`
	if got := promptOf([]byte(result)); got != "" {
		t.Errorf("tool result prompt = %q, want none", got)
	}
}

// TestScanTranscriptDirs: every top-level cwd, deduplicated in order of
// first appearance; a cwd nested in a tool input or inside a message body
// does not count; escapes are decoded.
func TestScanTranscriptDirs(t *testing.T) {
	in := `{"parentUuid":null,"cwd":"/a","gitBranch":"main","message":{"content":"hi"}}` + "\n" +
		`{"parentUuid":"1","message":{"content":[{"type":"tool_use","input":{"cwd":"/nested"}}]},"cwd":"/a"}` + "\n" +
		`{"parentUuid":"2","message":{"content":"\"cwd\":\"/fake\""},"cwd":"/b"}` + "\n" +
		`{"parentUuid":"3","cwd":"/a"}` + "\n" +
		`{"type":"api-request","cwd":"/skipped"}` + "\n" +
		`{"parentUuid":"4","cwd":"/tmp/a \"quoted\" dir\\x"}` + "\n"
	got := scanTranscript(strings.NewReader(in))
	if got.Cwd != "/a" || got.Branch != "main" {
		t.Errorf("cwd = %q, branch = %q", got.Cwd, got.Branch)
	}
	want := []string{"/a", "/b", `/tmp/a "quoted" dir\x`}
	if strings.Join(got.Dirs, "|") != strings.Join(want, "|") {
		t.Errorf("dirs = %q, want %q", got.Dirs, want)
	}
	// A nested cwd before the line's own: the line's own is the one taken.
	first := `{"parentUuid":null,"message":{"content":[{"type":"tool_use","input":{"cwd":"/nested"}}]},"cwd":"/own","gitBranch":"b"}` + "\n"
	if got := scanTranscript(strings.NewReader(first)); got.Cwd != "/own" || got.Branch != "b" || len(got.Dirs) != 1 {
		t.Errorf("got %+v, want the top-level cwd only", got)
	}
	if got := scanTranscript(strings.NewReader(`{"cwd":"unterminated`)); got.Cwd != "" {
		t.Errorf("an unterminated line gave cwd %q", got.Cwd)
	}
}

func TestReadTranscript(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_PROJECTS_DIR", dir)
	if err := os.MkdirAll(filepath.Join(dir, "-home-u-shop"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "-home-u-shop", "abc-123.jsonl")
	if err := os.WriteFile(file, []byte(sampleTranscript), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := transcriptPath("abc-123"); got != file {
		t.Errorf("transcriptPath = %q, want %q", got, file)
	}
	got, ok := readTranscript("abc-123")
	if !ok || got.Title != "Second title" || got.Branch != "fix/ESHOP-1" {
		t.Errorf("readTranscript = %+v, %v", got, ok)
	}
	for _, id := range []string{"", "missing", "*", "../x"} {
		if _, ok := readTranscript(id); ok {
			t.Errorf("readTranscript(%q) found a transcript", id)
		}
	}
}

// TestScanTranscriptEscapedDirs: the cwd values already seen are kept as
// written, so a path spelled with an escape is never mistaken for the path
// the escape spells, and two spellings of one path are one dir.
func TestScanTranscriptEscapedDirs(t *testing.T) {
	// `/x\\/y` is the path /x\/y (a backslash in it); `/x\/y` is /x/y, which
	// `/x/y` spells too.
	in := `{"parentUuid":null,"cwd":"/x\\/y"}` + "\n" +
		`{"parentUuid":"1","cwd":"/x\/y"}` + "\n"
	got := scanTranscript(strings.NewReader(in))
	want := []string{`/x\/y`, "/x/y"}
	if strings.Join(got.Dirs, "|") != strings.Join(want, "|") {
		t.Errorf("dirs = %q, want %q", got.Dirs, want)
	}
	in = `{"parentUuid":null,"cwd":"/x\/y"}` + "\n" +
		`{"parentUuid":"1","cwd":"/x/y"}` + "\n"
	if got := scanTranscript(strings.NewReader(in)); strings.Join(got.Dirs, "|") != "/x/y" {
		t.Errorf("two spellings of one path: dirs = %q, want one", got.Dirs)
	}

	// An escaped path seen once is known by its raw spelling: the next line
	// that repeats it is not a candidate, so it is not decoded again.
	line := []byte(`{"parentUuid":"1","cwd":"/tmp/a \"q\" dir\\x"}`)
	seen := map[string]bool{}
	raws := newCwdsIn(line, seen)
	if len(raws) != 1 || decodeRaw(raws[0]) != `/tmp/a "q" dir\x` {
		t.Fatalf("candidates = %q", raws)
	}
	seen[raws[0]] = true
	if again := newCwdsIn(line, seen); len(again) != 0 {
		t.Errorf("a repeated escaped cwd is still a candidate: %q", again)
	}
}

// TestScanTranscriptTitleLineCwd: a title line's own cwd counts like any
// other line's.
func TestScanTranscriptTitleLineCwd(t *testing.T) {
	in := `{"type":"custom-title","customTitle":"Mine","cwd":"/t","sessionId":"x"}` + "\n" +
		`{"type":"ai-title","aiTitle":"Gen","cwd":"/u","sessionId":"x"}` + "\n" +
		`{"parentUuid":null,"cwd":"/t"}` + "\n"
	got := scanTranscript(strings.NewReader(in))
	if got.Title != "Mine" || got.Cwd != "/t" || strings.Join(got.Dirs, "|") != "/t|/u" {
		t.Errorf("got %+v, want the title lines' cwds", got)
	}
}
