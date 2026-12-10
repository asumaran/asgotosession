package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Transcript lines in the shape Claude Code writes them: compact, with
// parentUuid first and the type somewhere in the middle.
func ixUser(content any) string {
	return realLine("user", content, false)
}

func ixAssistant(content any) string {
	return realLine("assistant", content, false)
}

func realLine(typ string, content any, sidechain bool) string {
	// A struct keeps the order of the keys: parentUuid first, the type after
	// the cwd, as in the real files.
	b, _ := json.Marshal(struct {
		ParentUUID  string `json:"parentUuid"`
		IsSidechain bool   `json:"isSidechain"`
		UserType    string `json:"userType"`
		Cwd         string `json:"cwd"`
		Type        string `json:"type"`
		Message     any    `json:"message"`
	}{"p", sidechain, "external", "/w", typ, map[string]any{"role": typ, "content": content}})
	return string(b)
}

func textBlock(t string) map[string]any { return map[string]any{"type": "text", "text": t} }

func ixTranscript(t *testing.T, dir, id string, lines ...string) *session {
	t.Helper()
	file := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return &session{id: id, file: file, cwd: "/w", last: time.Now()}
}

func kinds(bs []block) string {
	var out []string
	for _, b := range bs {
		out = append(out, strconv.Itoa(b.ord)+string(b.kind)+":"+b.text)
	}
	return strings.Join(out, " | ")
}

// TestLineBlocks: what is indexed and what is not.
func TestLineBlocks(t *testing.T) {
	cases := []struct {
		name, line, want string
	}{
		{"typed prompt", ixUser("fix the cleanupPeriodDays key"), "0u:fix the cleanupPeriodDays key"},
		{"harness entry", ixUser("<command-name>/clear</command-name>"), ""},
		{"assistant text", ixAssistant([]any{textBlock("Done: retention is 365 days.")}), "0a:Done: retention is 365 days."},
		{"thinking is not indexed", ixAssistant([]any{map[string]any{"type": "thinking", "thinking": "secret plan"}}), ""},
		{"sidechain", realLine("assistant", []any{textBlock("subagent chatter")}, true), ""},
		{"other types", `{"parentUuid":"p","type":"progress","data":{"type":"user","message":{"content":"nested"}}}`, ""},
		{"not JSON", `{"type":"user" broken`, ""},
		{"tool_use: tokens only", ixAssistant([]any{map[string]any{"type": "tool_use", "name": "Bash",
			"input": map[string]any{"command": "gh pr view https://github.com/o/r/pull/8972 --body secretbody for ESHOP-551 and #12\nnext"}}}),
			"0t:https://github.com/o/r/pull/8972 ESHOP-551 #12 pull/8972"},
		{"tool_result: tokens only", ixUser([]any{map[string]any{"type": "tool_result", "tool_use_id": "x",
			"content": []any{textBlock("see https://example.com/a.\nbody text only")}}}), "0t:https://example.com/a"},
		{"tool block without tokens", ixUser([]any{map[string]any{"type": "tool_result", "content": "plain output"}}), ""},
		{"text and tool in one line", ixAssistant([]any{textBlock("Opening the PR."), map[string]any{"type": "tool_use",
			"input": map[string]any{"url": "https://x.dev/pull/7"}}, textBlock("Second block.")}),
			"0a:Opening the PR. | 1t:https://x.dev/pull/7 | 2a:Second block."},
	}
	for _, c := range cases {
		got := kinds(lineBlocks([]byte(c.line)))
		// the token order of a tool block follows the regexp's scan of each string
		if c.name == "tool_use: tokens only" {
			for _, tok := range []string{"https://github.com/o/r/pull/8972", "ESHOP-551", "#12", "pull/8972"} {
				if !strings.Contains(got, tok) {
					t.Errorf("%s: %q lacks %q", c.name, got, tok)
				}
			}
			if strings.Contains(got, "secretbody") || strings.Contains(got, "gh pr view") {
				t.Errorf("%s: the body of a tool block is not indexed: %q", c.name, got)
			}
			continue
		}
		if got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func sandboxIndex(t *testing.T) string {
	t.Helper()
	t.Setenv("HERDR_PLUGIN_STATE_DIR", t.TempDir())
	return indexDir()
}

// TestBuildIndexAndInvalidate: a build indexes every session, a second one
// none, and a transcript that grew is built again with its new text.
func TestBuildIndexAndInvalidate(t *testing.T) {
	dir := sandboxIndex(t)
	src := t.TempDir()
	a := ixTranscript(t, src, "a", ixUser("first words"), ixAssistant([]any{textBlock("an answer")}))
	b := ixTranscript(t, src, "b", ixUser("other session"))
	sessions := []*session{a, b}
	var calls int
	built, errs := buildIndex(dir, sessions, func(done, total int) { calls++ })
	if built != 2 || len(errs) != 0 || calls != 2 {
		t.Fatalf("first build: built %d, errs %v, progress calls %d", built, errs, calls)
	}
	if built, _ := buildIndex(dir, sessions, nil); built != 0 {
		t.Fatalf("second build should find every index valid, built %d", built)
	}
	if hits := searchIndex(loadIndex(dir, sessions), sessions, "appended"); len(hits) != 0 {
		t.Fatalf("nothing says appended yet: %v", hits)
	}
	f, _ := os.OpenFile(a.file, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(ixUser("an appended prompt") + "\n")
	f.Close()
	st, _ := os.Stat(a.file)
	if indexValid(dir, a.file, st) {
		t.Fatal("an index must not stay valid after the transcript grew")
	}
	if built, _ := buildIndex(dir, sessions, nil); built != 1 {
		t.Fatalf("only the grown transcript is built again, built %d", built)
	}
	hits := searchIndex(loadIndex(dir, sessions), sessions, "APPENDED")
	if len(hits) != 1 || hits[0].s != a || hits[0].anchor.kind != 'u' {
		t.Fatalf("the appended prompt is found: %+v", hits)
	}
}

// TestBuildIndexReportsAFailedWrite: an index that cannot be written is an
// error for that transcript, never a silent miss.
func TestBuildIndexReportsAFailedWrite(t *testing.T) {
	sandboxIndex(t)
	src := t.TempDir()
	a := ixTranscript(t, src, "a", ixUser("words"))
	blocked := filepath.Join(t.TempDir(), "index")
	if err := os.WriteFile(blocked, []byte("a file where the dir should be"), 0o644); err != nil {
		t.Fatal(err)
	}
	built, errs := buildIndex(blocked, []*session{a}, nil)
	if built != 0 || len(errs) != 1 || !strings.Contains(errs[0].Error(), "a.jsonl") {
		t.Fatalf("built %d, errs %v", built, errs)
	}
	var out, errw strings.Builder
	if code := runIndex(&out, &errw, []*session{{id: "gone", file: filepath.Join(src, "gone.jsonl")}}, false); code != 1 {
		t.Errorf("-index exits 1 when a transcript fails: %d (%s)", code, errw.String())
	}
	if !strings.Contains(out.String(), "1 failed") {
		t.Errorf("-index says how many failed: %q", out.String())
	}
}

// TestTwoBuildersOnOneTranscript: two popups building the same index at once
// leave one whole, valid file and no temporary ones.
func TestTwoBuildersOnOneTranscript(t *testing.T) {
	dir := sandboxIndex(t)
	src := t.TempDir()
	var lines []string
	for i := range 2000 {
		lines = append(lines, ixUser("prompt number "+strconv.Itoa(i)))
	}
	a := ixTranscript(t, src, "a", lines...)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := buildOne(dir, a.file); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	st, _ := os.Stat(a.file)
	if !indexValid(dir, a.file, st) {
		t.Fatal("the index is not valid after concurrent builds")
	}
	recs, ok := readRecords(indexPath(dir, a.file), a.file)
	if !ok || len(recs) != 2000 {
		t.Fatalf("records = %d, ok = %v", len(recs), ok)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Errorf("a temporary file was left: %s", e.Name())
		}
	}
}

// TestPruneOnlyWhatIsGone: the index of a deleted transcript goes, the one of
// a transcript still on disk stays even when it is not listed, and a run
// that may not prune (an override, a failed account) keeps everything.
func TestPruneOnlyWhatIsGone(t *testing.T) {
	dir := sandboxIndex(t)
	src := t.TempDir()
	keep := ixTranscript(t, src, "keep", ixUser("kept"))
	unlisted := ixTranscript(t, src, "unlisted", ixUser("still on disk"))
	gone := ixTranscript(t, src, "gone", ixUser("deleted later"))
	buildIndex(dir, []*session{keep, unlisted, gone}, nil)
	os.Remove(gone.file)

	var out, errw strings.Builder
	runIndex(&out, &errw, []*session{keep}, false)
	if _, err := os.Stat(indexPath(dir, gone.file)); err != nil {
		t.Fatal("without a complete listing nothing is pruned")
	}
	out.Reset()
	runIndex(&out, &errw, []*session{keep}, true)
	if !strings.Contains(out.String(), "1 pruned") {
		t.Errorf("-index says what it pruned: %q", out.String())
	}
	if _, err := os.Stat(indexPath(dir, gone.file)); !os.IsNotExist(err) {
		t.Error("the index of a deleted transcript is pruned")
	}
	for _, s := range []*session{keep, unlisted} {
		if _, err := os.Stat(indexPath(dir, s.file)); err != nil {
			t.Errorf("%s: an index whose transcript exists is kept", s.id)
		}
	}
}

// TestSearchIndex: every term must appear in the session, a quoted phrase
// within one block, regardless of case; a number never matches an offset;
// the anchor covers the most terms, the latest on a tie.
func TestSearchIndex(t *testing.T) {
	dir := sandboxIndex(t)
	src := t.TempDir()
	split := ixTranscript(t, src, "split",
		ixUser("Where is the Retention setting?"),
		ixAssistant([]any{textBlock("It is cleanupPeriodDays.")}),
		ixUser("and the retention default?"))
	both := ixTranscript(t, src, "both",
		ixUser("retention and cleanupPeriodDays together"),
		ixAssistant([]any{textBlock("retention cleanupperioddays again, later")}))
	other := ixTranscript(t, src, "other", ixUser("nothing relevant"))
	sessions := []*session{split, both, other}
	buildIndex(dir, sessions, nil)
	ix := loadIndex(dir, sessions)
	ids := func(hits []contentHit) string {
		var out []string
		for _, h := range hits {
			out = append(out, h.s.id)
		}
		return strings.Join(out, ",")
	}
	if got := ids(searchIndex(ix, sessions, "RETENTION cleanupperiodDAYS")); got != "split,both" {
		t.Errorf("AND across turns, any case: %q", got)
	}
	if got := ids(searchIndex(ix, sessions, `"retention and cleanupperioddays"`)); got != "both" {
		t.Errorf("a phrase within one block: %q", got)
	}
	if got := ids(searchIndex(ix, sessions, `"setting? It is"`)); got != "" {
		t.Errorf("a phrase never spans two blocks: %q", got)
	}
	if got := ids(searchIndex(ix, sessions, "retention zzz")); got != "" {
		t.Errorf("every term must appear: %q", got)
	}
	// The second line of "split" starts at this offset; it is in the index
	// but never in a text.
	first, _ := os.ReadFile(split.file)
	off := strconv.Itoa(strings.IndexByte(string(first), '\n') + 1)
	if got := ids(searchIndex(ix, sessions, off)); got != "" {
		t.Errorf("a number matched an offset (%s): %q", off, got)
	}
	// Anchors: in "both" both blocks have both terms, the later one wins; in
	// "split" the user's first turn and the last cover one term each...
	hits := searchIndex(ix, sessions, "retention cleanupperioddays")
	if hits[1].anchor.kind != 'a' || hits[1].anchor.off == 0 {
		t.Errorf("tie: the latest block anchors: %+v", hits[1].anchor)
	}
	if len(hits[0].turns) != 3 || !strings.Contains(hits[0].anchor.text, "default") {
		t.Errorf("split: three turns match, the latest anchors: %+v", hits[0])
	}
	// ...and the one with more terms beats a later one with fewer.
	hits = searchIndex(ix, []*session{both}, "together retention")
	if hits[0].anchor.off != 0 {
		t.Errorf("the block with the most terms anchors: %+v", hits[0].anchor)
	}
	// Only the sessions given come out.
	if got := ids(searchIndex(ix, []*session{other, split}, "retention")); got != "split" {
		t.Errorf("only listed sessions: %q", got)
	}
}

func TestContentTerms(t *testing.T) {
	cases := map[string]string{
		`  Foo  bar `:             "foo|bar",
		`"Exact Phrase" word`:     "exact phrase|word",
		`a"b c"`:                  `a|b c`,
		`"unclosed phrase here`:   "unclosed phrase here",
		`""  `:                    "",
		`ÉCOLE`:                   "école",
		`pull/8972 #12 ESHOP-551`: "pull/8972|#12|eshop-551",
	}
	for q, want := range cases {
		if got := strings.Join(contentTerms(q), "|"); got != want {
			t.Errorf("contentTerms(%q) = %q, want %q", q, got, want)
		}
	}
}

func TestFoldKeepsOffsets(t *testing.T) {
	for _, s := range []string{"ÀÉÎ ǅ İstanbul ẞ KELVIN K", "plain ASCII"} {
		if f := foldString(s); len(f) != len(s) {
			t.Errorf("fold changed the length of %q: %q", s, f)
		}
	}
	if got := foldString("ÉCOLE Straße"); got != "école straße" {
		t.Errorf("fold = %q", got)
	}
}

func TestExcerpt(t *testing.T) {
	long := strings.Repeat("a", 100) + " needle " + strings.Repeat("b", 100)
	got := excerpt(long, []string{"needle"}, 40)
	if !strings.Contains(got, "needle") || !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, "…") {
		t.Errorf("excerpt = %q", got)
	}
	if excerpt("short text", []string{"x"}, 40) != "short text" {
		t.Error("a short text is kept whole")
	}
}

// TestToolTokensAreStable: past the cap, the same payload keeps the same
// tokens, whatever the map order.
func TestToolTokensAreStable(t *testing.T) {
	payload := map[string]any{}
	for i := range 600 {
		payload["k"+strconv.Itoa(i)] = "see https://x.dev/" + strconv.Itoa(i)
	}
	raw, _ := json.Marshal(payload)
	first := toolTokens(raw)
	for range 20 {
		if toolTokens(raw) != first {
			t.Fatal("the tokens kept depend on map order")
		}
	}
	if n := len(strings.Fields(first)); n != indexMaxTokens {
		t.Errorf("tokens = %d, want the cap %d", n, indexMaxTokens)
	}
}

// TestPhraseAcrossALineBreak: the index flattens whitespace runs, and so does
// a quoted phrase.
func TestPhraseAcrossALineBreak(t *testing.T) {
	dir := sandboxIndex(t)
	s := ixTranscript(t, t.TempDir(), "s", ixAssistant([]any{textBlock("see the\n\n  fix below")}))
	buildIndex(dir, []*session{s}, nil)
	ix := loadIndex(dir, []*session{s})
	for _, q := range []string{`"the fix"`, `"the   fix"`} {
		if len(searchIndex(ix, []*session{s}, q)) != 1 {
			t.Errorf("%s does not match across the line break", q)
		}
	}
}

// TestGrowingTranscriptIsIndexed: a session that keeps writing while it is
// indexed gets the prefix that was read, not an error.
func TestGrowingTranscriptIsIndexed(t *testing.T) {
	dir := sandboxIndex(t)
	var lines []string
	for i := range 3000 {
		lines = append(lines, ixUser("early prompt "+strconv.Itoa(i)))
	}
	s := ixTranscript(t, t.TempDir(), "s", lines...)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		f, _ := os.OpenFile(s.file, os.O_APPEND|os.O_WRONLY, 0)
		defer f.Close()
		for {
			select {
			case <-stop:
				return
			default:
				f.WriteString(ixUser("late prompt") + "\n")
			}
		}
	}()
	_, err := buildOne(dir, s.file)
	close(stop)
	<-done
	if err != nil {
		t.Fatalf("a growing transcript is an error: %v", err)
	}
	if hits := searchIndex(loadIndex(dir, []*session{s}), []*session{s}, "early prompt 2999"); len(hits) != 1 {
		t.Error("the prefix that was read is searchable")
	}
}

// TestPruneDropsStaleTemporaryFiles: a killed build's temporary file goes
// after an hour; a fresh one (a build running now) stays.
func TestPruneDropsStaleTemporaryFiles(t *testing.T) {
	dir := sandboxIndex(t)
	os.MkdirAll(dir, 0o755)
	old, fresh := filepath.Join(dir, ".tmp-old"), filepath.Join(dir, ".tmp-fresh")
	os.WriteFile(old, []byte("x"), 0o644)
	os.WriteFile(fresh, []byte("x"), 0o644)
	past := time.Now().Add(-2 * time.Hour)
	os.Chtimes(old, past, past)
	pruneIndex(dir, nil)
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("a stale temporary file is pruned")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("a fresh temporary file stays")
	}
}
