package main

// Content search in the popup (ctrl+f) and its preview anchored on the
// match. The index is built for real, in a sandboxed state dir.

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

var (
	keyCtrlF = tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl}
	keyUp    = tea.KeyPressMsg{Code: tea.KeyUp}
	keyCtrlY = tea.KeyPressMsg{Code: 'y', Mod: tea.ModCtrl}
)

// step feeds one message and returns the command it led to.
func step(m model, msg tea.Msg) (model, tea.Cmd) {
	next, cmd := m.Update(msg)
	return next.(model), cmd
}

// settle runs cmd and every command its messages lead to, feeding the
// messages to the model, until cond holds.
func settle(t *testing.T, m model, cmd tea.Cmd, cond func(model) bool) model {
	t.Helper()
	msgs := make(chan tea.Msg, 256)
	var run func(tea.Cmd)
	run = func(c tea.Cmd) {
		if c == nil {
			return
		}
		go func() {
			msg := c()
			if b, ok := msg.(tea.BatchMsg); ok {
				for _, c := range b {
					run(c)
				}
				return
			}
			msgs <- msg
		}()
	}
	run(cmd)
	deadline := time.After(5 * time.Second)
	for !cond(m) {
		select {
		case msg := <-msgs:
			var c tea.Cmd
			m, c = step(m, msg)
			run(c)
		case <-deadline:
			t.Fatalf("the model never settled: indexing %v, pending %v, rows %d", m.indexing, m.pending(), len(m.rows))
		}
	}
	return m
}

func ready(m model) bool { return !m.indexing && !m.pending() }

// contentFixture: three sessions with real transcripts; "needle" is in the
// conversation of s1 (typed), s2 (written by the assistant) and s3 (whose
// directory is gone), and in none of the titles.
func contentFixture(t *testing.T) []*session {
	t.Helper()
	t.Setenv("HERDR_PLUGIN_STATE_DIR", t.TempDir())
	src, cwd := t.TempDir(), t.TempDir()
	now := time.Now()
	s1 := ixTranscript(t, src, "s1", ixUser("the needle is here"), ixAssistant([]any{textBlock("ok")}))
	s2 := ixTranscript(t, src, "s2", ixUser("nothing to see"), ixAssistant([]any{textBlock("Here is a NEEDLE in the reply")}))
	s3 := ixTranscript(t, src, "s3", ixUser("a needle in a gone dir"))
	s1.cwd, s1.title, s1.last = cwd, "Canonical host fix", now
	s2.cwd, s2.title, s2.last = cwd, "Help pages", now.Add(-time.Hour)
	s3.cwd, s3.title, s3.last, s3.missing = filepath.Join(cwd, "gone"), "Old branch", now.Add(-48*time.Hour), true
	return []*session{s1, s2, s3}
}

func rowIDs(m model) string {
	var out []string
	for _, r := range m.rows {
		out = append(out, r.s.id)
	}
	return strings.Join(out, ",")
}

func TestContentModeSwitch(t *testing.T) {
	sessions := contentFixture(t)
	m := newModel(sessions, "", options{})
	if _, err := os.Stat(indexDir()); !os.IsNotExist(err) {
		t.Fatal("opening the popup must not build the index")
	}
	m, cmd := step(m, keyCtrlF)
	if !m.content || !m.indexing || m.ti.Placeholder != "Search inside conversations…" {
		t.Fatalf("ctrl+f: content %v, indexing %v, placeholder %q", m.content, m.indexing, m.ti.Placeholder)
	}
	if !strings.Contains(ansi.Strip(m.status()), "[content]") || m.options()[1].values[m.options()[1].cur] != searchConversations {
		t.Errorf("the edge and the panel say the mode: %q", ansi.Strip(m.status()))
	}
	if m.keys.Content.Help().Desc != "search titles" {
		t.Errorf("the key names what it goes back to: %q", m.keys.Content.Help().Desc)
	}
	if rowIDs(m) != "s1,s2" {
		t.Errorf("no terms yet: the list is the plain one: %s", rowIDs(m))
	}
	m = settle(t, m, cmd, func(m model) bool { return !m.indexing })
	if m.ix == nil || len(m.ix.byFile) != 3 {
		t.Fatalf("the index of every session is loaded: %+v", m.ix)
	}
	for _, k := range typed("needle") {
		m, cmd = step(m, k)
	}
	m = settle(t, m, cmd, ready)
	if rowIDs(m) != "s1,s2" || m.rows[1].hit == nil || m.rows[1].hit.anchor.kind != 'a' {
		t.Fatalf("content result, newest first, scope kept: %s", rowIDs(m))
	}
	// Back to titles: the same query filters the titles, which say nothing
	// of a needle.
	m, _ = step(m, keyCtrlF)
	if m.content || len(m.rows) != 0 || m.ti.Placeholder != "Search by title, directory, branch…" {
		t.Errorf("ctrl+f again: content %v, rows %s", m.content, rowIDs(m))
	}
	// And the panel switches it too, without building again.
	m, cmd = step(m, tea.KeyPressMsg{Code: tea.KeyF1})
	m, cmd = step(m, keyDown)
	m, cmd = step(m, tea.KeyPressMsg{Code: tea.KeySpace})
	if !m.content || m.indexing {
		t.Fatalf("the panel's Search option: content %v, indexing %v", m.content, m.indexing)
	}
	m = settle(t, m, cmd, ready)
	if rowIDs(m) != "s1,s2" {
		t.Errorf("searched again from the loaded index: %s", rowIDs(m))
	}
}

// TestStaleSearchIsDropped: a result that comes back for another query, or
// another load of the index, never replaces the rows.
func TestStaleSearchIsDropped(t *testing.T) {
	sessions := contentFixture(t)
	m, cmd := step(newModel(sessions, "", options{query: "needle", content: true}), nil)
	m = settle(t, m, tea.Batch(cmd, m.Init()), ready)
	if rowIDs(m) != "s1,s2" {
		t.Fatalf("-grep opens on the result: %s", rowIDs(m))
	}
	old := m.wantKey()
	stale := []contentHit{{s: sessions[1]}}
	for _, k := range []searchKey{{query: "other", gen: old.gen}, {query: old.query, gen: old.gen - 1}} {
		m, _ = step(m, searchDoneMsg{key: k, hits: stale})
		if rowIDs(m) != "s1,s2" {
			t.Errorf("a stale result (%+v) replaced the rows: %s", k, rowIDs(m))
		}
	}
	// typing on: the old rows stay until the new search is in
	m, cmd = step(m, typed(" reply")[0])
	m, _ = step(m, searchDoneMsg{key: old, hits: stale})
	if rowIDs(m) != "s1,s2" || !m.pending() {
		t.Errorf("the previous query's result came back late: %s", rowIDs(m))
	}
}

// TestScopeChangeSearchesAgain: the same query in another scope is another
// search; the result of the old scope is dropped.
func TestScopeChangeSearchesAgain(t *testing.T) {
	sessions := contentFixture(t)
	m := newModel(sessions, "", options{query: "needle", content: true})
	m = settle(t, m, m.Init(), ready)
	before := m.wantKey()
	m, cmd := step(m, keyCtrlA) // everywhere -> + missing dirs
	if !m.all || !m.pending() {
		t.Fatalf("a scope change leaves the search pending: all %v, pending %v", m.all, m.pending())
	}
	if len(m.rows) != 0 || !strings.Contains(ansi.Strip(m.leftColumn()), "Searching…") {
		t.Errorf("a scope change drops the old scope's rows: %s", rowIDs(m))
	}
	m, _ = step(m, searchDoneMsg{key: before, hits: []contentHit{{s: sessions[0]}}})
	if len(m.rows) != 0 {
		t.Errorf("the old scope's result was taken: %s", rowIDs(m))
	}
	m = settle(t, m, cmd, ready)
	if rowIDs(m) != "s1,s2,s3" {
		t.Errorf("the new scope's result: %s", rowIDs(m))
	}
}

// TestEnterWaitsForTheSearch: while the search of the query as it is has not
// come back, enter resumes nothing (the selection is the previous query's).
func TestEnterWaitsForTheSearch(t *testing.T) {
	sessions := contentFixture(t)
	m := newModel(sessions, "", options{query: "needle", content: true})
	if m, _ := step(m, keyEnter); m.chosen != nil {
		t.Fatal("enter while the index is built resumed something")
	}
	m = settle(t, m, m.Init(), ready)
	m, cmd := step(m, typed("s")[0]) // "needles": no session says it
	m, _ = step(m, keyEnter)
	if m.chosen != nil {
		t.Fatalf("enter with a pending search resumed %s", m.chosen.id)
	}
	m = settle(t, m, cmd, ready)
	if len(m.rows) != 0 || !strings.Contains(ansi.Strip(m.leftColumn()), "No matches") {
		t.Errorf("needles: rows %s, list %q", rowIDs(m), ansi.Strip(m.leftColumn()))
	}
	m, cmd = step(m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	m = settle(t, m, cmd, ready)
	if m, _ = step(m, keyEnter); m.chosen == nil || m.chosen.id != "s1" {
		t.Errorf("enter on a settled result resumes it: %+v", m.chosen)
	}
}

// TestContentFootAndList: while the index is built the foot says how far it
// got and the list says why it is empty.
func TestContentFootAndList(t *testing.T) {
	sessions := contentFixture(t)
	m := newModel(sessions, "", options{query: "needle", content: true})
	m, _ = step(m, tea.WindowSizeMsg{Width: 120, Height: 20})
	m, _ = step(m, indexProgressMsg{done: 1, total: 3, ch: make(chan tea.Msg)})
	if foot := ansi.Strip(footLine(m.flash, m.notice, m.context(), m.help, m.keys, m.width-4)); !strings.HasPrefix(foot, "indexing 1/3…") {
		t.Errorf("the foot shows the progress: %q", foot)
	}
	if list := ansi.Strip(m.leftColumn()); !strings.Contains(list, "Indexing conversations…") {
		t.Errorf("the list says it is indexing: %q", list)
	}
	m, _ = step(m, indexDoneMsg{ix: &convIndex{byFile: map[string][]record{}}, errs: []error{os.ErrPermission}})
	if !strings.Contains(m.notice, "1 transcript could not be indexed") {
		t.Errorf("a failed transcript is reported: %q", m.notice)
	}
}

// ---- the preview of a hit ----

// many is n short exchanges, to put turns around a hit.
func many(prefix string, n int) []string {
	var out []string
	for i := range n {
		out = append(out, ixUser(prefix+" question "+strconv.Itoa(i)), ixAssistant([]any{textBlock(prefix + " answer " + strconv.Itoa(i))}))
	}
	return out
}

func hitFor(t *testing.T, s *session, q string) contentHit {
	t.Helper()
	hits := searchIndex(buildLoad(indexDir(), []*session{s}), []*session{s}, q)
	if len(hits) != 1 {
		t.Fatalf("%q: %d hits", q, len(hits))
	}
	return hits[0]
}

func anchoredLines(t *testing.T, s *session, h contentHit, q string, width int) ([]string, int) {
	t.Helper()
	text := originalText(indexDir(), s.file, h.anchor)
	out, at := renderAnchored(s, h.anchor, text, contentTerms(q), width)
	return strings.Split(out, "\n"), at
}

func TestPreviewOfAToolHit(t *testing.T) {
	sandboxIndex(t)
	lines := append(many("before", 3), ixAssistant([]any{map[string]any{"type": "tool_use", "name": "Bash",
		"input": map[string]any{"command": "gh pr view https://github.com/o/r/pull/8972"}}}))
	s := ixTranscript(t, t.TempDir(), "s", append(lines, many("after", 25)...)...)
	h := hitFor(t, s, "pull/8972")
	out, at := anchoredLines(t, s, h, "pull/8972", 80)
	if h.anchor.kind != 't' || !strings.HasPrefix(ansi.Strip(out[at]), "tool: https://github.com/o/r/pull/8972") {
		t.Fatalf("the anchor line shows the tool's tokens: %q (kind %c)", ansi.Strip(out[at]), h.anchor.kind)
	}
	if !strings.Contains(out[at], matchOver(stDim).Render("pull/8972")) {
		t.Errorf("the term is marked: %q", out[at])
	}
	joined := ansi.Strip(strings.Join(out, "\n"))
	if !strings.Contains(joined, "before answer 2") || !strings.Contains(joined, "after answer 9") || strings.Contains(joined, "after question 10") {
		t.Errorf("the turns around the hit, %d after it at most", anchorTurns)
	}
	if !strings.Contains(joined, "… later turns left out") {
		t.Error("the turns left out after it are said")
	}
}

func TestPreviewOfTheSecondBlockOfALine(t *testing.T) {
	sandboxIndex(t)
	s := ixTranscript(t, t.TempDir(), "s", ixUser("go"),
		ixAssistant([]any{textBlock("first block alpha"), textBlock("second block beta")}))
	h := hitFor(t, s, "beta")
	out, at := anchoredLines(t, s, h, "beta", 80)
	if h.anchor.ord != 1 || ansi.Strip(out[at]) != "second block beta" {
		t.Fatalf("the ordinal picks the block: ord %d, %q", h.anchor.ord, ansi.Strip(out[at]))
	}
	if !strings.Contains(ansi.Strip(strings.Join(out[:at], "\n")), "first block alpha") {
		t.Error("the other block of the line comes before it")
	}
}

func TestPreviewOfAMatchPastTheClip(t *testing.T) {
	sandboxIndex(t)
	long := strings.Repeat("filler word ", 300) + "deepneedle " + strings.Repeat("tail word ", 300)
	s := ixTranscript(t, t.TempDir(), "s", ixUser(long), ixAssistant([]any{textBlock("ok")}))
	h := hitFor(t, s, "deepneedle")
	out, at := anchoredLines(t, s, h, "deepneedle", 200)
	if !strings.Contains(out[at], matchOver(stUser).Render("deepneedle")) {
		t.Fatalf("the preview opens on the line of the match, marked: %q", ansi.Strip(out[at]))
	}
	start := at
	for start > 0 && !strings.HasPrefix(ansi.Strip(out[start]), "❯ ") {
		start--
	}
	if !strings.HasPrefix(ansi.Strip(out[start]), "❯ …") {
		t.Errorf("the clip says it cut the start: %q", ansi.Strip(out[start]))
	}
	if first := ansi.Strip(clip(long)); strings.Contains(first, "deepneedle") {
		t.Fatal("fixture: the plain clip must not reach the match")
	}
}

// TestPreviewAfterAHugeLine: a line longer than the window before the hit
// sends the read straight to the hit's offset.
func TestPreviewAfterAHugeLine(t *testing.T) {
	sandboxIndex(t)
	huge := ixUser([]any{map[string]any{"type": "tool_result", "content": strings.Repeat("z", anchorWindow+100_000)}})
	s := ixTranscript(t, t.TempDir(), "s", ixUser("start"), huge, ixUser("the hit is here"), ixAssistant([]any{textBlock("after it")}))
	h := hitFor(t, s, "hit is")
	lines, cutBefore, _, err := readAround(s.file, h.anchor.off)
	if err != nil || len(lines) == 0 || lines[0].off != h.anchor.off || !cutBefore {
		t.Fatalf("read from the offset: err %v, first %d, anchor %d, cut %v", err, lines[0].off, h.anchor.off, cutBefore)
	}
	out, at := anchoredLines(t, s, h, "hit is", 80)
	if !strings.Contains(ansi.Strip(out[at]), "the hit is here") || !strings.Contains(ansi.Strip(strings.Join(out, "\n")), "after it") {
		t.Errorf("the hit and what follows: %q", ansi.Strip(strings.Join(out, "\n")))
	}
}

// TestPreviewLandsOnTheHit: the preview of a result opens on the anchor, not
// at the end, also when it comes from the render cache.
func TestPreviewLandsOnTheHit(t *testing.T) {
	sandboxIndex(t)
	src, cwd := t.TempDir(), t.TempDir()
	lines := append(many("before", 5), ixUser("the anchorword turn"))
	a := ixTranscript(t, src, "a", append(lines, many("after", 20)...)...)
	b := ixTranscript(t, src, "b", ixUser("anchorword alone"))
	a.cwd, a.last = cwd, time.Now()
	b.cwd, b.last = cwd, time.Now().Add(-time.Hour)
	m := newModel([]*session{a, b}, "", options{query: "anchorword", content: true})
	m, cmd := step(m, tea.WindowSizeMsg{Width: 120, Height: 16})
	m = settle(t, m, tea.Batch(cmd, m.Init()), func(m model) bool {
		_, ok := m.renders[m.prevKey]
		return ready(m) && len(m.rows) == 2 && ok
	})
	r := m.renders[m.prevKey]
	if r.anchor <= 0 || m.prevVP.YOffset() != r.anchor || m.prevVP.AtBottom() {
		t.Fatalf("the preview opens on the hit: anchor %d, offset %d, at bottom %v", r.anchor, m.prevVP.YOffset(), m.prevVP.AtBottom())
	}
	if !strings.Contains(ansi.Strip(m.prevVP.View()), "the anchorword turn") {
		t.Errorf("the hit is on screen:\n%s", ansi.Strip(m.prevVP.View()))
	}
	m, cmd = step(m, keyDown)
	m = settle(t, m, cmd, func(m model) bool { _, ok := m.renders[m.prevKey]; return ok })
	m, cmd = step(m, keyUp)
	if cmd != nil {
		t.Error("back on the first row the render comes from the cache")
	}
	if m.prevVP.YOffset() != r.anchor || m.prevVP.AtBottom() {
		t.Errorf("from the cache the preview opens on the hit too: offset %d, anchor %d", m.prevVP.YOffset(), r.anchor)
	}
}

// TestPendingRowsAreNotCopied: ctrl+y waits for the search like enter does.
func TestPendingRowsAreNotCopied(t *testing.T) {
	sessions := contentFixture(t)
	t.Setenv("ASGOTOSESSION_CLIPBOARD", "true")
	m := newModel(sessions, "", options{query: "needle", content: true})
	m = settle(t, m, m.Init(), ready)
	m, _ = step(m, typed("s")[0])
	_, cmd := step(m, keyCtrlY)
	if msg, ok := cmd().(flashErrMsg); !ok || !strings.Contains(string(msg), "nothing to copy") {
		t.Errorf("ctrl+y on a pending search copied: %#v", msg)
	}
}

// TestContentQueryWithoutTerms: a bare quote searches nothing and keeps the
// plain list; a bare ~ is a term in content search.
func TestContentQueryWithoutTerms(t *testing.T) {
	sessions := contentFixture(t)
	m := newModel(sessions, "", options{query: `"`, content: true})
	if m.searching() || rowIDs(m) != "s1,s2" {
		t.Errorf("a bare quote: searching %v, rows %s", m.searching(), rowIDs(m))
	}
	m.ti.SetValue("~")
	if !m.searching() {
		t.Error("~ is a term for content search")
	}
}

// TestScopeRoundTripSearchesAgain: the scope going all the way around before
// the search of the new scope ran still leaves a search to run, and its rows
// come back; a scope change with an empty query drops the old rows too, so
// they never flash on the next key.
func TestScopeRoundTripSearchesAgain(t *testing.T) {
	sessions := contentFixture(t)
	m := newModel(sessions, "", options{query: "needle", content: true})
	m = settle(t, m, m.Init(), ready)
	m, _ = step(m, keyCtrlA) // everywhere -> + missing dirs, its tick outstanding
	m, cmd := step(m, keyCtrlA)
	if m.all || !m.pending() {
		t.Fatalf("back on the first scope: all %v, pending %v (rows %s)", m.all, m.pending(), rowIDs(m))
	}
	m = settle(t, m, cmd, ready)
	if rowIDs(m) != "s1,s2" {
		t.Errorf("the search ran again: %s", rowIDs(m))
	}
	for range len("needle") {
		m, _ = step(m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	m, _ = step(m, keyCtrlA)
	if len(m.hitRows) != 0 {
		t.Fatalf("a scope change with no query kept the old rows: %d", len(m.hitRows))
	}
	m, _ = step(m, typed("n")[0])
	if len(m.rows) != 0 {
		t.Errorf("the old scope's rows flashed: %s", rowIDs(m))
	}
}

// TestContentModeReadsItsOwnQuery: in content search a bare ~ is a query
// (No matches), and a bare quote is not (the cursor stays).
func TestContentModeReadsItsOwnQuery(t *testing.T) {
	sessions := contentFixture(t)
	m := newModel(sessions, "", options{query: "~", content: true})
	m = settle(t, m, m.Init(), ready)
	if list := ansi.Strip(m.leftColumn()); len(m.rows) != 0 || !strings.Contains(list, "No matches") {
		t.Errorf("~ found nothing: rows %s, list %q", rowIDs(m), list)
	}
	m, _ = step(m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	m, _ = step(m, keyDown)
	if m.cursor != 1 {
		t.Fatalf("fixture: cursor %d", m.cursor)
	}
	m, _ = step(m, typed(`"`)[0])
	if m.cursor != 1 {
		t.Errorf("a bare quote moved the cursor to %d", m.cursor)
	}
}

// TestRenderHitMarksAcrossTheWrap: a phrase the wrap splits is marked on
// both lines, the prefix is never marked, and the block opens on the line of
// its first match.
func TestRenderHitMarksAcrossTheWrap(t *testing.T) {
	terms := contentTerms(`"quartz lantern"`)
	out, at := renderHit('a', "aaaaaaaaaaaa quartz lantern", terms, 20)
	lines := strings.Split(out, "\n")
	match := matchOver(lipgloss.NewStyle())
	if len(lines) != 2 || !strings.Contains(lines[0], match.Render("quartz")) || !strings.Contains(lines[1], match.Render("lantern")) {
		t.Fatalf("both halves are marked:\n%q", lines)
	}
	if at != 0 {
		t.Errorf("first match on line %d, want 0", at)
	}
	out, _ = renderHit('t', "tool-x", contentTerms("tool"), 80)
	if want := highlight("tool: tool-x", []int{6, 7, 8, 9}, stDim); out != want {
		t.Errorf("the prefix was marked:\n got %q\nwant %q", out, want)
	}
	long := strings.Repeat("filler ", 60) + "deepneedle"
	out, at = renderHit('u', long, contentTerms("deepneedle"), 40)
	if lines := strings.Split(out, "\n"); at == 0 || !strings.Contains(lines[at], matchOver(stUser).Render("deepneedle")) {
		t.Errorf("the block opens on the match's line, got %d", at)
	}
}

// TestPreviewHugeLineAfterTheHit: a line bigger than the window right after
// the anchor is not loaded; a read error is returned, not taken for the end.
func TestPreviewHugeLineAfterTheHit(t *testing.T) {
	sandboxIndex(t)
	huge := ixUser([]any{map[string]any{"type": "tool_result", "content": strings.Repeat("z", anchorWindow+100_000)}})
	s := ixTranscript(t, t.TempDir(), "s", ixUser("start"), ixUser("the hit is here"), huge, ixAssistant([]any{textBlock("after it")}))
	h := hitFor(t, s, "hit is")
	lines, _, cutAfter, err := readAround(s.file, h.anchor.off)
	if err != nil || !cutAfter {
		t.Fatalf("err %v, cut after %v", err, cutAfter)
	}
	for _, l := range lines {
		if len(l.data) > anchorWindow {
			t.Fatalf("a line of %d bytes was loaded", len(l.data))
		}
	}
	out, at := anchoredLines(t, s, h, "hit is", 80)
	if !strings.Contains(ansi.Strip(out[at]), "the hit is here") || !strings.Contains(ansi.Strip(strings.Join(out, "\n")), "… later turns left out") {
		t.Errorf("the hit, and the cut after it: %q", ansi.Strip(strings.Join(out, "\n")))
	}
	if _, _, _, err := readAround(t.TempDir(), 0); err == nil {
		t.Error("a read error was taken for the end of the file")
	}
}

// TestContentSearchInThisDirSearchesEverywhere: content search in "this dir"
// is a search like the title one: it runs over every session whose directory
// exists, and the result lists this directory's sessions first.
func TestContentSearchInThisDirSearchesEverywhere(t *testing.T) {
	t.Setenv("HERDR_PLUGIN_STATE_DIR", t.TempDir())
	here, other, now := t.TempDir(), t.TempDir(), time.Now()
	sessions := []*session{
		{id: "out", file: "/p/b/1.jsonl", cwd: other, title: "newest", last: now},
		{id: "in", file: "/p/a/2.jsonl", cwd: here, title: "older", last: now.Add(-time.Hour)},
		{id: "gone", file: "/p/c/3.jsonl", cwd: "/gone", title: "gone", last: now, missing: true},
	}
	m := newModel(sessions, "", options{dir: here, here: true, query: "needle", content: true})
	if got := m.searched(); len(got) != 2 || got[0].id != "out" || got[1].id != "in" {
		t.Fatalf("searched = %d sessions, want the two whose directory exists", len(got))
	}
	m.ix = &convIndex{}
	m, _ = step(m, searchDoneMsg{key: m.wantKey(), hits: []contentHit{{s: sessions[0]}, {s: sessions[1]}}})
	if got := rowIDs(m); got != "in,out" {
		t.Errorf("rows = %s, want this directory's session first", got)
	}
	// Without terms the list is the directory's.
	if plain := newModel(sessions, "", options{dir: here, here: true, content: true}); rowIDs(plain) != "in" {
		t.Errorf("no terms: rows = %s", rowIDs(plain))
	}
}
