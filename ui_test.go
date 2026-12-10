package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func press(m model, keys ...tea.KeyPressMsg) model {
	for _, k := range keys {
		next, _ := m.Update(k)
		m = next.(model)
	}
	return m
}

func typed(s string) []tea.KeyPressMsg {
	var out []tea.KeyPressMsg
	for _, r := range s {
		out = append(out, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return out
}

var (
	keyEnter = tea.KeyPressMsg{Code: tea.KeyEnter}
	keyDown  = tea.KeyPressMsg{Code: tea.KeyDown}
	keyTab   = tea.KeyPressMsg{Code: tea.KeyTab}
	keyCtrlA = tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl}
)

// fixture: two sessions in an existing dir, one in a removed dir.
func fixture(t *testing.T) (sessions []*session, dir string) {
	t.Helper()
	t.Setenv("HERDR_PLUGIN_STATE_DIR", t.TempDir()) // the scope is remembered: each test starts clean
	dir = t.TempDir()
	now := time.Now()
	return []*session{
		{id: "s1", file: "/p/-w/s1.jsonl", cwd: dir, title: "Canonical host fix", last: now, pane: "w1:p1"},
		{id: "s2", file: "/p/-w/s2.jsonl", cwd: filepath.Join(dir, "sub"), prompt: "help pages markup", last: now.Add(-time.Hour)},
		{id: "s3", file: "/p/-w/s3.jsonl", cwd: filepath.Join(dir, "removed"), title: "Old branch", last: now.Add(-48 * time.Hour), missing: true},
	}, dir
}

func TestFilterNarrowsAndMovesCursor(t *testing.T) {
	sessions, _ := fixture(t)
	m := newModel(sessions, "", options{})
	if len(m.rows) != 2 || m.cursor != 0 {
		t.Fatalf("rows = %d, cursor = %d", len(m.rows), m.cursor)
	}
	m = press(m, typed("markup")...)
	if len(m.rows) != 1 || m.current().id != "s2" {
		t.Fatalf("filtered rows = %d, current = %+v", len(m.rows), m.current())
	}
}

// TestFilterRanksAndMovesCursor: under a query the list is a search result,
// best match first with the cursor on it (rank.go); without one, and again
// once the query is gone, the sessions keep their newest-first order.
func TestFilterRanksAndMovesCursor(t *testing.T) {
	fixture(t) // the sandboxed state dir
	now := time.Now()
	sessions := []*session{
		{id: "scattered", cwd: "/w", title: "pull and rebase", last: now},
		{id: "inside", cwd: "/w", title: "An explanation", last: now.Add(-time.Hour)},
		{id: "word", cwd: "/w", title: "Plan the release", last: now.Add(-2 * time.Hour)},
	}
	ids := func(m model) string {
		var out []string
		for _, r := range m.rows {
			out = append(out, r.s.id)
		}
		return strings.Join(out, ",")
	}
	m := press(newModel(sessions, "", options{}), keyDown)
	if got := ids(m); got != "scattered,inside,word" {
		t.Fatalf("no query: rows = %s, want the order they came in", got)
	}
	m = press(m, typed("plan")...)
	if got := ids(m); got != "word,inside,scattered" {
		t.Errorf("rows = %s, want the best match first and the scattered one last", got)
	}
	if m.cursor != 0 || m.current().id != "word" {
		t.Errorf("the cursor should sit on the best match: cursor = %d", m.cursor)
	}
	for i := 1; i < len(m.rows); i++ {
		if m.rows[i].score > m.rows[i-1].score {
			t.Errorf("rows are not ranked: %s", ids(m))
		}
	}
	for range "plan" {
		m = press(m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	if got := ids(m); got != "scattered,inside,word" {
		t.Errorf("query cleared: rows = %s, want newest first again", got)
	}
}

// TestEmptyListSaysWhy: a query that matches nothing says so in the list, as
// in every tool of the family (emptyList in listnav.go). With no query the
// list gives its own reason: nothing recorded yet, or nothing in this
// directory, with the key that widens the scope named as the help line does.
func TestEmptyListSaysWhy(t *testing.T) {
	sessions, _ := fixture(t)
	first := func(m model) string {
		next, _ := m.Update(tea.WindowSizeMsg{Width: 200, Height: 24}) // room for the whole reason
		return ansi.Strip(next.(model).listLines()[0])
	}
	m := press(newModel(sessions, "", options{}), typed("zzzzqq")...)
	if len(m.rows) != 0 {
		t.Fatalf("the query should match nothing, got %d rows", len(m.rows))
	}
	if list := first(m); !strings.HasPrefix(list, " No matches") {
		t.Errorf("the list should say there are no matches: %q", list)
	}
	if list := first(newModel(nil, "", options{})); !strings.HasPrefix(list, " No sessions yet") {
		t.Errorf("no sessions: %q", list)
	}
	m = newModel(sessions, "", options{dir: "/nowhere", here: true})
	if len(m.rows) != 0 || !m.here {
		t.Fatalf("no session lives in /nowhere: rows = %d, here = %v", len(m.rows), m.here)
	}
	if list := first(m); !strings.HasPrefix(list, " No sessions here") {
		t.Errorf("nothing in this directory: %q", list)
	}
	// The default split: the reason and the key that widens it, each whole.
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	lines := next.(model).listLines()
	if a, b := ansi.Strip(lines[0]), ansi.Strip(lines[1]); strings.TrimRight(a, " ") != " No sessions here" || strings.TrimRight(b, " ") != " ^a: everywhere" {
		t.Errorf("empty here at 120 columns: %q / %q", a, b)
	}
	// a query over an empty scope is still a query (one nothing matches
	// anywhere: a query in "this dir" searches every session)
	q := press(m, typed("zzzzqq")...)
	if list := first(q); !strings.HasPrefix(list, " No matches") {
		t.Errorf("a query in an empty scope: %q", list)
	}
	if next, _ := q.Update(tea.WindowSizeMsg{Width: 120, Height: 24}); strings.TrimSpace(ansi.Strip(next.(model).listLines()[1])) != "" {
		t.Error("with a query, the scope key is not offered")
	}
	// A query without terms is no query: the same two lines.
	for _, nq := range []string{"  ", "~", "'"} {
		next, _ := press(m, typed(nq)...).Update(tea.WindowSizeMsg{Width: 120, Height: 24})
		lines := next.(model).listLines()
		if a, b := ansi.Strip(lines[0]), ansi.Strip(lines[1]); strings.TrimRight(a, " ") != " No sessions here" || strings.TrimRight(b, " ") != " ^a: everywhere" {
			t.Errorf("query %q over an empty here: %q / %q", nq, a, b)
		}
	}
	// A load error with sessions from other accounts goes to the foot and
	// leaves the list's reasons alone.
	part := newModel(sessions, "cannot read b", options{dir: "/nowhere", here: true})
	if part.notice != "cannot read b" || part.loadErr != "" {
		t.Errorf("partial load error: notice %q, loadErr %q", part.notice, part.loadErr)
	}
	// A load error is the reason, with no key under it.
	e := newModel(nil, "cannot read", options{dir: "/nowhere", here: true})
	if next, _ := e.Update(tea.WindowSizeMsg{Width: 120, Height: 24}); strings.TrimSpace(ansi.Strip(next.(model).listLines()[1])) != "" {
		t.Error("with a load error, the scope key is not offered")
	}
}

func TestToggles(t *testing.T) {
	sessions, dir := fixture(t)
	m := newModel(sessions, "", options{dir: filepath.Join(dir, "sub")})
	// ctrl+a walks the scopes: everywhere, plus missing dirs, this dir, around.
	m = press(m, keyCtrlA)
	if len(m.rows) != 3 || !m.all || m.here {
		t.Errorf("all mode lists %d, want 3", len(m.rows))
	}
	m = press(m, keyCtrlA)
	if len(m.rows) != 1 || m.current().id != "s2" || m.all || !m.here {
		t.Errorf("here mode lists %d rows", len(m.rows))
	}
	m = press(m, keyCtrlA)
	if len(m.rows) != 2 || m.all || m.here {
		t.Errorf("back to default lists %d, want 2", len(m.rows))
	}
	// without a directory to narrow to, it only toggles the missing dirs
	n := press(newModel(sessions, "", options{}), keyCtrlA, keyCtrlA)
	if n.all || n.here || len(n.rows) != 2 {
		t.Errorf("no directory: two presses must be back to default, all=%v here=%v", n.all, n.here)
	}
}

func TestCursorSurvivesToggleWithEmptyQuery(t *testing.T) {
	sessions, _ := fixture(t)
	m := press(newModel(sessions, "", options{}), keyDown)
	if m.current().id != "s2" {
		t.Fatalf("current = %s", m.current().id)
	}
	m = press(m, keyCtrlA)
	if m.current().id != "s2" {
		t.Errorf("cursor jumped to %s", m.current().id)
	}
}

func TestEnterQueuesResume(t *testing.T) {
	sessions, _ := fixture(t)
	next, cmd := newModel(sessions, "", options{}).Update(keyEnter)
	m := next.(model)
	if m.chosen == nil || m.chosen.id != "s1" || cmd == nil {
		t.Fatalf("chosen = %+v, cmd nil = %v", m.chosen, cmd == nil)
	}
}

// TestEnterOnTheUnmarkedDuplicate: the same id in two accounts, live in a
// pane as the newest one; enter on the other runs that account's own
// command, never focuses the pane of the first.
func TestEnterOnTheUnmarkedDuplicate(t *testing.T) {
	_, dir := fixture(t)
	t.Setenv("ASGOTOSESSION_OPENER", "")
	now := time.Now()
	sessions := []*session{
		{id: "live-id", file: "/a/-w/live-id.jsonl", account: "personal", pin: true, cwd: dir, title: "Mine", last: now},
		{id: "live-id", file: "/b/-w/live-id.jsonl", account: "syft", configDir: "/h/.claude-syft", pin: true, cwd: dir, title: "Theirs", last: now.Add(-time.Hour)},
	}
	f := &fakeHerdr{replies: map[string]string{"pane list": panesJSON, "workspace list": spacesJSON, "workspace create": newTabOut}}
	markDuplicates(sessions)
	markLive(sessions, liveSessions(f.run))
	if sessions[0].pane != "w1:p1" || sessions[1].pane != "" {
		t.Fatalf("panes = %q, %q", sessions[0].pane, sessions[1].pane)
	}
	next, _ := press(newModel(sessions, "", options{}), keyDown).Update(keyEnter)
	chosen := next.(model).chosen
	if chosen != sessions[1] {
		t.Fatalf("chosen = %+v", chosen)
	}
	f.calls = nil
	if _, err := resumeInHerdr(f.run, chosen); err != nil {
		t.Fatal(err)
	}
	if f.called("agent focus") || !f.called("pane run w1:p9 CLAUDE_CONFIG_DIR=/h/.claude-syft claude --resume live-id") {
		t.Errorf("calls = %v", f.calls)
	}
	// The marked one goes to its pane.
	f.calls = nil
	if _, err := resumeInHerdr(f.run, sessions[0]); err != nil || !f.called("agent focus w1:p1") || f.called("pane run") {
		t.Errorf("marked row: calls = %v, err = %v", f.calls, err)
	}
}

func TestEnterOnMissingDirStays(t *testing.T) {
	sessions, _ := fixture(t)
	m := press(newModel(sessions, "", options{all: true}), keyDown, keyDown)
	next, cmd := m.Update(keyEnter)
	m = next.(model)
	if m.chosen != nil || cmd != nil || !strings.Contains(m.notice, "no longer exists") {
		t.Errorf("chosen = %+v, notice = %q", m.chosen, m.notice)
	}
}

func TestQQuitsOnlyWithEmptyFilter(t *testing.T) {
	sessions, _ := fixture(t)
	_, cmd := newModel(sessions, "", options{}).Update(typed("q")[0])
	if cmd == nil {
		t.Error("q with an empty filter should quit")
	}
	m := press(newModel(sessions, "", options{}), typed("x")...)
	m = press(m, typed("q")...)
	if m.ti.Value() != "xq" {
		t.Errorf("filter = %q, want q typed as text", m.ti.Value())
	}
}

func TestInitialQuery(t *testing.T) {
	sessions, _ := fixture(t)
	m := newModel(sessions, "", options{query: "canonical"})
	if m.ti.Value() != "canonical" || len(m.rows) != 1 || m.current().id != "s1" {
		t.Errorf("value = %q, rows = %d", m.ti.Value(), len(m.rows))
	}
}

func TestSessionLine(t *testing.T) {
	sessions, _ := fixture(t)
	m := newModel(sessions, "", options{})
	line := ansi.Strip(m.sessionLine(m.rows[0], false, 60))
	if !strings.Contains(line, "●") || !strings.Contains(line, "Canonical host fix") {
		t.Errorf("line = %q", line)
	}
	if w := ansi.StringWidth(ansi.Strip(m.sessionLine(m.rows[0], true, 60))); w != 60 {
		t.Errorf("selected row width = %d, want the full column", w)
	}
}

// TestSessionLineAccount: an account other than personal is named in the
// row, dimmed, and the row keeps its width; a narrow list drops it with the
// directory (the preview names both). The preview header names it too.
func TestSessionLineAccount(t *testing.T) {
	sessions, _ := fixture(t)
	sessions[0].account, sessions[1].account = "syft", "personal"
	sessions[0].configDir = "/h/.claude-syft"
	m := newModel(sessions, "", options{})
	for _, selected := range []bool{false, true} {
		line := m.sessionLine(m.rows[0], selected, 80)
		if plain := ansi.Strip(line); !strings.Contains(plain, " syft ") || ansi.StringWidth(plain) > 80 {
			t.Errorf("selected=%v: row %q", selected, plain)
		}
		if selected && ansi.StringWidth(ansi.Strip(line)) != 80 {
			t.Errorf("selected row width = %d", ansi.StringWidth(ansi.Strip(line)))
		}
	}
	if !strings.Contains(m.sessionLine(m.rows[0], false, 80), stDim.Render("syft")) {
		t.Error("the account is dimmed")
	}
	if plain := ansi.Strip(m.sessionLine(m.rows[1], false, 80)); strings.Contains(plain, "personal") {
		t.Errorf("personal is not named: %q", plain)
	}
	if plain := ansi.Strip(m.sessionLine(m.rows[0], false, 30)); strings.Contains(plain, "syft") {
		t.Errorf("a narrow list drops the account: %q", plain)
	}
	if h := ansi.Strip(previewHeader(sessions[0], 80, m.home)); !strings.Contains(h, "syft · ") {
		t.Errorf("header = %q", h)
	}
	if h := ansi.Strip(previewHeader(sessions[1], 80, m.home)); strings.Contains(h, "personal") {
		t.Errorf("header names personal: %q", h)
	}
	// Personal is told by its config dir, not its name: ~/.claude-personal
	// is another account and is named.
	sessions[1].configDir = "/h/.claude-personal"
	if h := ansi.Strip(previewHeader(sessions[1], 80, m.home)); !strings.Contains(h, "personal · ") {
		t.Errorf("header of ~/.claude-personal = %q", h)
	}
	sessions[1].configDir = ""
	// The account and the other directories are searchable.
	sessions[1].dirs = []string{sessions[1].cwd, "/elsewhere/zqxjk"}
	if rows := filterSessions(sessions, "syft", m.home); len(rows) != 1 || rows[0].s != sessions[0] {
		t.Errorf("filter by account: %d rows", len(rows))
	}
	if rows := filterSessions(sessions, "zqxjk", m.home); len(rows) != 1 || rows[0].s != sessions[1] {
		t.Errorf("filter by a later directory: %d rows", len(rows))
	}
}

// TestCursorKeepsTheTranscript: two accounts may hold the same id; the
// cursor goes back to the transcript it was on.
func TestCursorKeepsTheTranscript(t *testing.T) {
	sessions, _ := fixture(t)
	sessions[1].id = sessions[0].id
	m := press(newModel(sessions, "", options{}), keyDown)
	m = press(m, keyCtrlA)
	if m.current() != sessions[1] {
		t.Errorf("cursor on %s, want %s", m.current().file, sessions[1].file)
	}
}

func TestSelectedRowKeepsItsMatches(t *testing.T) {
	sessions, _ := fixture(t)
	m := newModel(sessions, "", options{query: "canonical"})
	for _, selected := range []bool{false, true} {
		line := m.sessionLine(m.rows[0], selected, 60)
		base := stTitle
		if selected {
			base = stSel
		}
		if want := matchOver(base).Render("C"); !strings.Contains(line, want) {
			t.Errorf("selected %v: no underlined match %q in %q", selected, want, line)
		}
		if w := ansi.StringWidth(line); w != 60 && selected {
			t.Errorf("selected row is %d cells wide, want 60", w)
		}
	}
	if !stMatch.GetUnderline() || matchOver(stSel).GetBackground() != stSel.GetBackground() {
		t.Errorf("a match is underlined and keeps the background it sits on")
	}
}

func TestRenderSession(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "s.jsonl")
	body := `{"type":"user","message":{"content":"first question"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"the answer"},{"type":"tool_use","name":"Bash"}]}}
{"type":"user","message":{"content":[{"type":"tool_result","content":"noise"}]}}
{"type":"user","message":{"content":"<system-reminder>noise</system-reminder>"}}
{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"text","text":"subagent noise"}]}}
`
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &session{id: "abc", file: file, cwd: dir, title: "A title", branch: "main", pane: "w1:p1"}
	out := ansi.Strip(previewHeader(s, 60, "") + "\n" + renderSession(s, 60))
	for _, want := range []string{"A title", "main · ", "abc", "live in pane w1:p1", "❯ first question", "the answer"} {
		if !strings.Contains(out, want) {
			t.Errorf("preview lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "noise") {
		t.Errorf("preview shows harness or subagent text:\n%s", out)
	}
}

func TestReadTailCapsTurns(t *testing.T) {
	var b strings.Builder
	for i := 0; i < previewMaxTurns+5; i++ {
		b.WriteString(`{"type":"user","message":{"content":"q"}}` + "\n")
	}
	file := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(file, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	turns, cut, err := readTail(file)
	if err != nil || len(turns) != previewMaxTurns || !cut {
		t.Errorf("turns = %d, cut = %v, err = %v", len(turns), cut, err)
	}
}

// TestFrameGeometry pins the single-frame layout: exactly height lines, each
// exactly width cells, with the sections where the click math expects them.
func TestFrameGeometry(t *testing.T) {
	sessions, _ := fixture(t)
	for _, size := range [][2]int{{94, 24}, {150, 16}, {61, 12}} {
		next, _ := newModel(sessions, "", options{}).Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m := next.(model)
		lines := strings.Split(m.render(), "\n")
		if len(lines) != size[1] {
			t.Errorf("%v: %d lines, want %d", size, len(lines), size[1])
		}
		for i, l := range lines {
			if w := ansi.StringWidth(l); w != size[0] {
				t.Errorf("%v: line %d is %d cells, want %d: %q", size, i, w, size[0], ansi.Strip(l))
			}
		}
		plain := strings.Split(ansi.Strip(m.render()), "\n")
		if !strings.HasPrefix(plain[0], "╭") || !strings.HasPrefix(plain[len(plain)-1], "╰") || !strings.HasPrefix(plain[1], "│ asgotosession") {
			t.Errorf("%v: frame corners missing", size)
		}
		if !strings.Contains(plain[len(plain)-3], "─ 2/2 ─┴") || !strings.Contains(plain[mainY], "┬") {
			t.Errorf("%v: counter or divider misplaced:\n%s\n%s", size, plain[len(plain)-3], plain[mainY])
		}
		if !strings.Contains(plain[listY], "▌●Canon") {
			t.Errorf("%v: first row is not at listY: %q", size, plain[listY])
		}
	}
}

func TestClickSelectsRow(t *testing.T) {
	sessions, _ := fixture(t)
	m := newModel(sessions, "", options{})
	next, _ := m.Update(tea.MouseClickMsg{X: 3, Y: listY + 1, Button: tea.MouseLeft})
	clicked := next.(model)
	if got := clicked.current().id; got != "s2" {
		t.Errorf("click on the second row selected %s", got)
	}
	// The divider, the preview and the frame's own lines select nothing.
	for _, c := range [][2]int{{0, listY + 1}, {m.listW() + 1, listY + 1}, {3, mainY}, {3, 1}} {
		next, _ = m.Update(tea.MouseClickMsg{X: c[0], Y: c[1], Button: tea.MouseLeft})
		clicked = next.(model)
		if got := clicked.current().id; got != "s1" {
			t.Errorf("click at %v moved the cursor to %s", c, got)
		}
	}
}

// TestStatusCarriesTheScope: there is no context line; what the list is
// narrowed or widened to sits on the top border, the counter under the list.
func TestStatusCarriesTheScope(t *testing.T) {
	sessions, dir := fixture(t)
	m := newModel(sessions, "", options{dir: dir})
	if c, s := ansi.Strip(m.counter()), m.status(); c != "2/2" || s != "" {
		t.Errorf("default counter = %q, status = %q", c, s)
	}
	// both at once only come from the flags: ctrl+a walks one scope at a time
	m = newModel(sessions, "", options{dir: dir, here: true, all: true})
	if c := ansi.Strip(m.counter()); c != "3/3" {
		t.Errorf("scoped counter = %q", c)
	}
	if s := ansi.Strip(m.status()); !strings.HasPrefix(s, "[in ") || !strings.HasSuffix(s, ", +missing dirs]") {
		t.Errorf("scope = %q", s)
	}
	plain := strings.Split(ansi.Strip(m.render()), "\n")
	if top := plain[0]; !strings.HasPrefix(top, "╭") || !strings.Contains(top, " [in ") || strings.Contains(top, "3/3") {
		t.Errorf("top border = %q", top)
	}
	if edge := plain[len(plain)-3]; !strings.Contains(edge, "─ 3/3 ─┴") {
		t.Errorf("edge under the list = %q", edge)
	}
}

// TestMain sandboxes the state dir: tests must never touch the real one.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "asgotosession-test")
	if err != nil {
		panic(err)
	}
	os.Setenv("HERDR_PLUGIN_STATE_DIR", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// TestResizeList: shift+arrows move the divider, the frame still fits, and
// the position is there for the next run.
func TestResizeList(t *testing.T) {
	t.Setenv("HERDR_PLUGIN_STATE_DIR", t.TempDir())
	sessions, _ := fixture(t)
	next, _ := newModel(sessions, "", options{}).Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m := next.(model)
	m.split = splitDefault
	m.resize()
	w := m.listW()
	shift := func(code rune) {
		next, _ := m.Update(tea.KeyPressMsg{Code: code, Mod: tea.ModShift})
		m = next.(model)
	}

	shift(tea.KeyRight)
	if m.listW() <= w || m.split != splitDefault-splitStep || loadSplit(stateDir()) != m.split {
		t.Errorf("grow: list %d -> %d, split=%d, saved=%d", w, m.listW(), m.split, loadSplit(stateDir()))
	}
	if m.listVP.Width() != m.listW() || m.prevVP.Width() != m.prevW() {
		t.Errorf("viewports %d | %d, want %d | %d", m.listVP.Width(), m.prevVP.Width(), m.listW(), m.prevW())
	}
	for i, l := range strings.Split(m.View().Content, "\n") {
		if got := ansi.StringWidth(l); got != m.width {
			t.Errorf("line %d is %d cells after the resize, want %d", i, got, m.width)
		}
	}

	shift(tea.KeyLeft)
	shift(tea.KeyLeft)
	if m.listW() >= w || m.split != splitDefault+splitStep {
		t.Errorf("shrink: list %d -> %d, split=%d", w, m.listW(), m.split)
	}
	for range 10 {
		shift(tea.KeyLeft)
	}
	if m.split != splitMax {
		t.Errorf("split should clamp at %d, got %d", splitMax, m.split)
	}
}

// TestMouseWheelFollowsThePointer: over the list the wheel moves the
// selection, as in asgitlog; anywhere else it scrolls the preview.
func TestMouseWheelFollowsThePointer(t *testing.T) {
	sessions, _ := fixture(t)
	next, _ := newModel(sessions, "", options{}).Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m := next.(model)
	wheel := func(x int, b tea.MouseButton) {
		next, _ := m.Update(tea.MouseWheelMsg{X: x, Y: listY, Button: b})
		m = next.(model)
	}
	first := m.cursor
	wheel(2, tea.MouseWheelDown)
	if m.cursor <= first {
		t.Errorf("wheel down over the list: cursor %d -> %d", first, m.cursor)
	}
	wheel(2, tea.MouseWheelUp)
	if m.cursor != first {
		t.Errorf("wheel up over the list: cursor = %d, want %d", m.cursor, first)
	}
	m.prevVP.SetContent(strings.Repeat("line\n", 200))
	wheel(m.listW()+10, tea.MouseWheelDown)
	if m.cursor != first || m.prevVP.YOffset() == 0 {
		t.Errorf("wheel over the preview: cursor = %d, preview at %d", m.cursor, m.prevVP.YOffset())
	}
}

// TestPanel: f1 lays the scope and the keys over a frame that keeps its
// size, takes every key while it is open, and esc closes it before it quits.
// `?` is text for the filter.
func TestPanel(t *testing.T) {
	sessions, dir := fixture(t)
	m := newModel(sessions, "", options{dir: filepath.Join(dir, "sub")})
	res, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m = res.(model)
	lines := func(m model) []string { return strings.Split(ansi.Strip(m.render()), "\n") }
	closed := lines(m)
	if len(closed) != 24 || !strings.Contains(closed[22], "f1 options") || strings.Contains(closed[22], "pgup") {
		t.Fatalf("help line = %q (%d lines)", closed[22], len(closed))
	}
	list := m.listVP.Height()
	m = press(m, tea.KeyPressMsg{Code: tea.KeyF1})
	open := lines(m)
	all := strings.Join(open, "\n")
	if len(open) != 24 || m.listVP.Height() != list {
		t.Fatalf("the panel changed the frame: %d lines, list %d -> %d", len(open), list, m.listVP.Height())
	}
	for _, want := range []string{"╭─ options ", "▌ Sessions", "this dir", "‹everywhere›", "+ missing dirs", "^a", "Keys", "pgup/pgdn", "scroll preview", "esc close"} {
		if !strings.Contains(all, want) {
			t.Errorf("the panel lacks %q:\n%s", want, all)
		}
	}
	for i, l := range open {
		if ansi.StringWidth(l) != 120 {
			t.Errorf("line %d is %d cells wide, want 120", i, ansi.StringWidth(l))
		}
	}
	m = press(m, tea.KeyPressMsg{Code: 'z', Text: "z"}, tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	if m.ti.Value() != "" || m.here || !m.all {
		t.Errorf("space moves to the missing dirs and nothing reaches the filter: %q here=%v all=%v", m.ti.Value(), m.here, m.all)
	}
	m = press(m, tea.KeyPressMsg{Code: tea.KeyLeft}, tea.KeyPressMsg{Code: tea.KeyLeft})
	if !m.here || m.all || !strings.Contains(ansi.Strip(m.render()), "‹this dir›") {
		t.Errorf("left twice narrows to this dir: here=%v all=%v", m.here, m.all)
	}
	res, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = res.(model)
	if m.panel.open || cmd != nil {
		t.Errorf("esc closes the panel and nothing else: open=%v cmd=%v", m.panel.open, cmd)
	}
	m = press(m, tea.KeyPressMsg{Code: 'x', Text: "x"}, tea.KeyPressMsg{Code: '?', Text: "?"})
	if m.panel.open || m.ti.Value() != "x?" {
		t.Errorf("filter = %q, panel open = %v, want ? typed as text", m.ti.Value(), m.panel.open)
	}
	// Without a directory to narrow to, the scope has two values.
	bare := newModel(sessions, "", options{})
	if got := bare.options()[0].values; len(got) != 2 || got[0] != scopeAll {
		t.Errorf("scopes without a directory = %q", got)
	}
}

// TestCopyKeyCopiesTheSessionID covers ctrl+y: the id of the session under
// the cursor goes to the clipboard, the help line confirms it for a moment,
// and the filter is left alone.
func TestCopyKeyCopiesTheSessionID(t *testing.T) {
	log := filepath.Join(t.TempDir(), "clip")
	stub := filepath.Join(t.TempDir(), "clipboard")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\ncat > "+log+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASGOTOSESSION_CLIPBOARD", stub)
	sessions, _ := fixture(t)
	m := press(newModel(sessions, "", options{}), keyDown)
	res, cmd := m.Update(tea.KeyPressMsg{Code: 'y', Mod: tea.ModCtrl})
	if cmd == nil {
		t.Fatal("ctrl+y returned no command")
	}
	res, _ = res.(model).Update(cmd())
	m = res.(model)
	if got, _ := os.ReadFile(log); string(got) != "s2" {
		t.Errorf("the clipboard got %q, want the id of the session under the cursor", got)
	}
	plain := strings.Split(ansi.Strip(m.View().Content), "\n")
	if help := plain[len(plain)-2]; !strings.Contains(help, "copied s2") {
		t.Errorf("help line = %q, want the confirmation", help)
	}
	if m.ti.Value() != "" {
		t.Errorf("ctrl+y leaked into the filter: %q", m.ti.Value())
	}
	res, _ = m.Update(clearFlashMsg(m.flash.seq))
	plain = strings.Split(ansi.Strip(res.(model).View().Content), "\n")
	if help := plain[len(plain)-2]; !strings.Contains(help, "type filter") {
		t.Errorf("after the timer the help is back (no directory, so no context): %q", help)
	}

	// with nothing under the cursor there is nothing to copy
	m = press(newModel(sessions, "", options{}), typed("zzzz")...)
	res, cmd = m.Update(tea.KeyPressMsg{Code: 'y', Mod: tea.ModCtrl})
	res, _ = res.(model).Update(cmd())
	if got := res.(model).flash.text; got != "nothing to copy" {
		t.Errorf("flash with an empty list = %q", got)
	}
}

// TestScopeIsRemembered: the scope is a setting, kept for the next run; the
// flags of the command line go before it.
func TestScopeIsRemembered(t *testing.T) {
	sessions, dir := fixture(t)
	sub := options{dir: filepath.Join(dir, "sub")}
	m := press(newModel(sessions, "", sub), keyCtrlA) // everywhere -> + missing dirs
	if !m.all || m.here || loadSetting(stateDir(), "scope") != "missing" {
		t.Fatalf("ctrl+a: here=%v all=%v saved=%q", m.here, m.all, loadSetting(stateDir(), "scope"))
	}
	if next := newModel(sessions, "", sub); !next.all || next.here {
		t.Errorf("the next run lists the missing dirs again: here=%v all=%v", next.here, next.all)
	}
	m = press(m, keyCtrlA) // -> this dir
	if next := newModel(sessions, "", sub); !next.here || next.all {
		t.Errorf("the next run narrows to this dir again: here=%v all=%v", next.here, next.all)
	}
	if next := newModel(sessions, "", options{}); next.here {
		t.Errorf("without a directory there is nothing to narrow to")
	}
	if next := newModel(sessions, "", options{dir: sub.dir, all: true}); next.here || !next.all {
		t.Errorf("-all goes before the remembered scope: here=%v all=%v", next.here, next.all)
	}
}

// TestPasteFilters: a paste changes the query without a key press, and the
// list must follow it (toInput); under the panel it is dropped.
func TestPasteFilters(t *testing.T) {
	sessions, _ := fixture(t)
	m := newModel(sessions, "", options{})
	res, _ := m.Update(tea.PasteMsg{Content: "zzzzqq"})
	m = res.(model)
	if m.ti.Value() != "zzzzqq" || len(m.rows) != 0 {
		t.Fatalf("a paste should filter: query %q, %d rows", m.ti.Value(), len(m.rows))
	}
	m.panel.open = true
	res, _ = m.Update(tea.PasteMsg{Content: "xx"})
	if got := res.(model).ti.Value(); got != "zzzzqq" {
		t.Errorf("a paste under the panel should be dropped, the query is %q", got)
	}
}

// -dump and the popup resolve the scope the same way: a flag wins, else the
// saved one, and "this dir" needs a directory.
func TestOptionsResolved(t *testing.T) {
	t.Setenv("HERDR_PLUGIN_STATE_DIR", t.TempDir())
	if o := (options{dir: "/x"}).resolved(); o.here || o.all || o.scopeName() != scopeAll {
		t.Errorf("nothing saved: %+v", o)
	}
	saveSetting(stateDir(), "scope", "missing")
	if o := (options{dir: "/x"}).resolved(); !o.all || o.scopeName() != scopeMissing {
		t.Errorf("saved missing: %+v", o)
	}
	if o := (options{dir: "/x", here: true}).resolved(); !o.here || o.all {
		t.Errorf("-here wins over the saved scope: %+v", o)
	}
	saveSetting(stateDir(), "scope", "here")
	if o := (options{}).resolved(); o.here {
		t.Errorf("this dir without a dir: %+v", o)
	}
}

// Changing an option is not a search: with a query typed, the cursor stays on
// the session it was on instead of jumping back to the best match.
func TestScopeChangeKeepsTheCursorWithAQuery(t *testing.T) {
	sessions, _ := fixture(t)
	m := press(newModel(sessions, "", options{}), typed("e")...)
	if len(m.rows) < 2 {
		t.Fatalf("the fixture must give two matches, got %d", len(m.rows))
	}
	m = press(m, tea.KeyPressMsg{Code: tea.KeyDown})
	want := m.current().id
	if m = press(m, keyCtrlA); m.current() == nil || m.current().id != want {
		t.Errorf("ctrl+a moved the cursor off %s", want)
	}
	if m = press(m, typed("s")...); m.cursor != 0 {
		t.Errorf("typing jumps to the best match, cursor = %d", m.cursor)
	}
}

// The header of the preview is not part of what scrolls: it is on screen
// before the transcript is read and stays there, one blank line above the
// conversation, and the column never outgrows the frame.
func TestPreviewHeaderStaysPut(t *testing.T) {
	sessions, _ := fixture(t)
	for _, size := range [][2]int{{100, 30}, {61, 12}, {40, 10}} {
		res, _ := newModel(sessions, "", options{}).Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m := res.(model)
		m.updatePreview()
		m.prevVP.SetContent(strings.Repeat("line\n", 200))
		m.prevVP.GotoBottom()
		right := m.rightLines()
		head := strings.Split(ansi.Strip(previewHeader(m.current(), m.prevW(), m.home)), "\n")
		if len(right) != m.bodyH() {
			t.Errorf("%v: right column %d lines, want bodyH %d", size, len(right), m.bodyH())
		}
		if size[1] >= 12 {
			if got := ansi.Strip(right[0]); got != head[0] {
				t.Errorf("%v: first line %q, want the header %q", size, got, head[0])
			}
			if right[len(head)] != "" {
				t.Errorf("%v: want one blank line under the header, got %q", size, right[len(head)])
			}
		}
		if got := len(strings.Split(m.render(), "\n")); got != size[1] {
			t.Errorf("%v: frame %d lines", size, got)
		}
	}
}

// TestRunDump covers -dump: the summary names the scope, then a line per
// session the scope lists, newest first, with its state, age, id, label and
// directory.
func TestRunDump(t *testing.T) {
	sessions, dir := fixture(t)
	accts := []account{{projectsDir: filepath.Join(dir, "projects")}}
	dump := func(opts options) []string {
		var out bytes.Buffer
		runDump(&out, sessions, accts, opts, time.Millisecond)
		return strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	}

	lines := dump(options{})
	if want := "transcripts: 1 account (" + filepath.Join(dir, "projects") + "), 3 resumable, 2 shown (scope: " + scopeAll + "), loaded in 1ms"; lines[0] != want {
		t.Errorf("summary %q, want %q", lines[0], want)
	}
	if len(lines) != 3 {
		t.Fatalf("got %d lines, want the summary and the 2 sessions whose directory exists:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	for i, want := range []string{"●   0m  s1  -  Canonical host fix", "    1h  s2  -  help pages markup"} {
		if l := lines[i+1]; !strings.HasPrefix(l, want) || !strings.HasSuffix(l, " "+sessions[i].cwd) {
			t.Errorf("row %q, want %q and then %s", l, want, sessions[i].cwd)
		}
	}

	lines = dump(options{all: true})
	if !strings.Contains(lines[0], "3 shown (scope: "+scopeMissing+")") {
		t.Errorf("summary with the missing ones: %q", lines[0])
	}
	if len(lines) != 4 || !strings.HasPrefix(lines[3], "x   2d  s3  -  Old branch") {
		t.Errorf("want the session of the removed dir last, marked x:\n%s", strings.Join(lines, "\n"))
	}

	lines = dump(options{here: true, dir: filepath.Join(dir, "sub")})
	if !strings.Contains(lines[0], "1 shown (scope: "+scopeHere+")") || len(lines) != 2 || !strings.Contains(lines[1], "  s2  ") {
		t.Errorf("want only the session of this dir:\n%s", strings.Join(lines, "\n"))
	}

	// Several accounts: the summary counts them and every row names its own.
	sessions[0].account, sessions[1].account = "personal", "syft"
	lines = func() []string {
		var out bytes.Buffer
		runDump(&out, sessions, []account{{name: "personal"}, {name: "syft"}}, options{}, time.Millisecond)
		return strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	}()
	if !strings.HasPrefix(lines[0], "transcripts: 2 accounts (personal, syft), 3 resumable") ||
		!strings.Contains(lines[1], "  s1  personal  Canonical") || !strings.Contains(lines[2], "  s2  syft      help") {
		t.Errorf("accounts in the dump:\n%s", strings.Join(lines, "\n"))
	}
}

// TestRunDumpQuery covers -dump -query: the matches with their scores, best
// first, instead of the list.
func TestRunDumpQuery(t *testing.T) {
	fixture(t) // the sandboxed state dir
	now := time.Now()
	sessions := []*session{
		{id: "scattered", cwd: "/w", title: "pull and rebase", last: now},
		{id: "other", cwd: "/w", title: "Zebra crossing", last: now.Add(-time.Minute)},
		{id: "inside", cwd: "/w", title: "An explanation", last: now.Add(-time.Hour)},
		{id: "word", cwd: "/w", title: "Plan the release", last: now.Add(-2 * time.Hour)},
	}
	var out bytes.Buffer
	runDump(&out, sessions, nil, options{query: "plan"}, time.Millisecond)
	got := out.String()
	summary, matches, ok := strings.Cut(got, "query \"plan\":\n")
	if !ok || strings.Count(summary, "\n") != 1 || !strings.Contains(summary, "4 shown (scope: "+scopeAll+")") {
		t.Fatalf("want the summary and the query line on top:\n%s", got)
	}
	lines := strings.Split(strings.TrimRight(matches, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d matches, want 3:\n%s", len(lines), got)
	}
	last := 0
	for i, m := range []struct{ id, title string }{{"word", "Plan the release"}, {"inside", "An explanation"}, {"scattered", "pull and rebase"}} {
		score, rest, _ := strings.Cut(strings.TrimSpace(lines[i]), "  ")
		n, err := strconv.Atoi(score)
		if err != nil || !strings.HasPrefix(rest, m.id+"  -  "+m.title) || !strings.HasSuffix(rest, " /w") {
			t.Errorf("match %d is %q, want a score, the id, the account, %q and the directory", i, lines[i], m.title)
		}
		if i > 0 && n > last {
			t.Errorf("score %d after %d, want the best first:\n%s", n, last, got)
		}
		last = n
	}
	// The matches replace the list: no session that does not match.
	for _, not := range []string{"Zebra", "other"} {
		if strings.Contains(got, not) {
			t.Errorf("the query dump has %q, a piece of the full listing:\n%s", not, got)
		}
	}
}

// TestFootShowsTheDirectory: with a directory to name, the foot carries it on
// the left and the panel's key alone on the right; a flash takes the
// directory's place and gives it back; without one the foot is the help.
func TestFootShowsTheDirectory(t *testing.T) {
	sessions, _ := fixture(t)
	dir := filepath.Join(t.TempDir(), "space")
	next, _ := newModel(sessions, "", options{dir: dir}).Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	m := next.(model)
	foot := func(m model) string {
		plain := strings.Split(ansi.Strip(m.View().Content), "\n")
		return strings.TrimRight(plain[len(plain)-2], " │")
	}
	if f := foot(m); !strings.HasPrefix(f, "│ "+tildePath(dir, m.home)) || !strings.HasSuffix(f, "f1 options") || strings.Contains(f, "enter resume") {
		t.Errorf("foot = %q, want the directory, then the panel key alone", f)
	}
	m.flash.set("copied s1")
	if f := foot(m); !strings.Contains(f, "copied s1") || strings.Contains(f, "space") || !strings.HasSuffix(f, "f1 options") {
		t.Errorf("a flash takes the directory's place, not the panel key's: %q", f)
	}
	res, _ := m.Update(clearFlashMsg(m.flash.seq))
	if f := foot(res.(model)); !strings.Contains(f, "space") || !strings.HasSuffix(f, "f1 options") {
		t.Errorf("after the timer the directory is back: %q", f)
	}
	next, _ = newModel(sessions, "", options{}).Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	if f := foot(next.(model)); !strings.Contains(f, "enter resume") || !strings.Contains(f, "esc/q quit") {
		t.Errorf("no directory: the foot is the help: %q", f)
	}
	next, _ = newModel(sessions, "", options{dir: dir}).Update(tea.WindowSizeMsg{Width: 40, Height: 20})
	if f := foot(next.(model)); !strings.HasSuffix(f, "f1 options") || !strings.Contains(f, "…") || ansi.StringWidth(f) > 39 {
		t.Errorf("a narrow foot cuts the directory's head, never the panel key: %q", f)
	}
}

// TestQueryInThisDirSearchesEverywhere: "this dir" narrows the list, never a
// search. A title query there finds the sessions of other directories too,
// this directory's on top whatever their score, and never the ones whose
// directory is gone; the border says so and the counter's total is what was
// searched. Without the query the list is the directory's again.
func TestQueryInThisDirSearchesEverywhere(t *testing.T) {
	fixture(t)
	here, other, now := t.TempDir(), t.TempDir(), time.Now()
	sessions := []*session{
		{id: "out-best", file: "/p/b/1.jsonl", cwd: other, title: "ticket-551", last: now},
		{id: "in", file: "/p/a/2.jsonl", cwd: here, title: "long notes about the ticket-551 follow up", last: now.Add(-time.Hour)},
		{id: "in-other", file: "/p/a/3.jsonl", cwd: here, title: "unrelated", last: now.Add(-2 * time.Hour)},
		{id: "out", file: "/p/b/4.jsonl", cwd: other, title: "review of ticket-551", last: now.Add(-3 * time.Hour)},
		{id: "gone", file: "/p/c/5.jsonl", cwd: "/gone", title: "ticket-551", last: now, missing: true},
	}
	ids := func(m model) string {
		var out []string
		for _, r := range m.rows {
			out = append(out, r.s.id)
		}
		return strings.Join(out, ",")
	}
	size := func(m model) model {
		next, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 24})
		return next.(model)
	}
	m := size(newModel(sessions, "", options{dir: here, here: true}))
	if got, c := ids(m), ansi.Strip(m.counter()); got != "in,in-other" || c != "2/2" || strings.Contains(m.status(), "first") {
		t.Fatalf("no query: rows = %s, counter = %q, status = %q", got, c, ansi.Strip(m.status()))
	}
	m = size(press(m, typed("ticket-551")...))
	if got := ids(m); got != "in,out-best,out" {
		t.Errorf("query in this dir: rows = %s, want this directory's first, then the rest by score", got)
	}
	if c := ansi.Strip(m.counter()); c != "3/4" {
		t.Errorf("counter = %q, want the matches over every session searched", c)
	}
	if st := ansi.Strip(m.status()); !strings.Contains(st, " first]") {
		t.Errorf("the border should say this directory goes first: %q", st)
	}
	if m.cursor != 0 || m.current().id != "in" {
		t.Errorf("cursor on %v, want the first row", m.current())
	}
	for range "ticket-551" {
		m = press(m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	if got := ids(m); got != "in,in-other" {
		t.Errorf("query cleared: rows = %s, want the directory's list again", got)
	}
	// Everywhere: plain ranking, no directory on top.
	all := press(newModel(sessions, "", options{dir: here}), typed("ticket-551")...)
	if got := ids(all); got != "out-best,out,in" && got != "out-best,in,out" {
		t.Errorf("everywhere: rows = %s", got)
	}
}
