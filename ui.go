package main

// The bubbletea model: one frame (see frame.go) holding the filter input, the
// sessions next to the conversation preview, and the help.
// Modeled on asgotonotes and asgotopr: the input is focused before the program
// starts, every printable key filters, and the chosen session is resumed
// AFTER the TUI exits (quitting is what closes the popup).

import (
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// ---- styles ----

var (
	stHeader = lipgloss.NewStyle().Foreground(lipgloss.Color("6")).Bold(true)
	stDim    = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	stTitle  = lipgloss.NewStyle().Bold(true)
	stError  = lipgloss.NewStyle().Foreground(lipgloss.Color("9")).Bold(true)
	stLive   = lipgloss.NewStyle().Foreground(lipgloss.Color("10"))
	stScope  = lipgloss.NewStyle().Foreground(lipgloss.Color("11"))
	stCount  = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	stUser   = lipgloss.NewStyle().Foreground(lipgloss.Color("6")).Bold(true)
)

// ---- key bindings ----

type keyMap struct {
	Nav      listNav
	Open     key.Binding
	Toggle   key.Binding
	Content  key.Binding
	Copy     key.Binding
	Quit     key.Binding
	PrevUp   key.Binding
	PrevDown key.Binding
	Shrink   key.Binding
	Grow     key.Binding
	Filter   key.Binding
	Help     key.Binding
}

// ShortHelp is the help: the tool's own actions, the panel's key and the
// quit keys. Moving, scrolling and resizing are in the expanded help, so the
// line stays short enough for a narrow popup (a cut line loses the quit keys
// first).
func (k keyMap) ShortHelp() []key.Binding {
	return []key.Binding{k.Filter, k.Open, k.Toggle, k.Content, k.Help, k.Quit}
}

// FullHelp is the panel's list of keys, one column per group: the
// filter and the preview, the list, the tool's actions, help and quit.
func (k keyMap) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{k.Filter, k.PrevUp, k.Shrink},
		{k.Nav.Up, k.Nav.PageUp, k.Nav.Top},
		{k.Open, k.Toggle, k.Content, k.Copy},
		{k.Help, k.Quit},
	}
}

func defaultKeys() keyMap {
	return keyMap{
		Nav:      defaultListNav(),
		Open:     key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "resume")),
		Toggle:   key.NewBinding(key.WithKeys("ctrl+a"), key.WithHelp("^a", "missing dirs")),
		Content:  key.NewBinding(key.WithKeys("ctrl+f"), key.WithHelp("^f", "search conversations")),
		Copy:     key.NewBinding(key.WithKeys("ctrl+y"), key.WithHelp("^y", "copy the session id")),
		Quit:     key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc/q", "quit")),
		PrevUp:   key.NewBinding(key.WithKeys("shift+up"), key.WithHelp("⇧↑/⇧↓", "scroll preview")),
		PrevDown: key.NewBinding(key.WithKeys("shift+down")),
		Shrink:   key.NewBinding(key.WithKeys("shift+left"), key.WithHelp("⇧←/⇧→", "resize the list")),
		Grow:     key.NewBinding(key.WithKeys("shift+right")),
		// Help-only entry: a binding without keys is disabled and the help
		// bubble would skip it. Nothing ever matches against it.
		Filter: key.NewBinding(key.WithKeys("type"), key.WithHelp("type", "filter")),
		Help:   helpBinding(true),
	}
}

// ---- model ----

type options struct {
	all   bool   // also list sessions whose directory is gone
	here  bool   // start narrowed to hereDir
	dir   string // what "this dir" means: the directory the popup was opened from
	query string // initial filter
	// content opens in content search (-grep): the query is searched inside
	// the conversations.
	content bool
	// prune lets the index drop the files of deleted transcripts: every
	// default projects dir was listed in full.
	prune bool
}

type model struct {
	// data
	sessions []*session // every resumable transcript, newest first
	loadErr  string     // the transcripts could not be listed
	all      bool
	here     bool
	hereDir  string
	hereSc   hereScope // what "this dir" covers (hereroots.go), worked out once
	hereDone bool      // hereSc is worked out
	home     string
	now      time.Time

	rows   []sessionRow
	cursor int

	// ui
	notice string // transient footer message, cleared by the next key
	flash  flash  // confirmation at the foot (flash.go)
	panel  panel  // options and keys, over the frame while it is open (panel.go)
	ti     textinput.Model
	listVP viewport.Model
	prevVP viewport.Model
	help   help.Model
	keys   keyMap
	width  int
	height int
	split  int // the preview's share of the width, percent

	// content search (convindex.go): a mode of its own, never remembered
	content  bool
	prune    bool       // the index may drop the files of deleted transcripts
	ix       *convIndex // loaded once per use of the mode; nil until then
	ixGen    int        // which load ix is: a result of an older one is stale
	indexing bool
	ixDone   int // transcripts indexed so far, for the foot
	ixTotal  int
	hitRows  []sessionRow // the last search's result
	hitKey   searchKey    // what that search was for
	seq      int          // the latest search scheduled; earlier ticks are dropped

	// preview render cache
	renders map[string]rendered
	prevKey string

	chosen *session // session to resume after quit (nil = none)
}

// resolved is the scope in effect, for the popup and for -dump alike: -here or
// -all when given, else the one left chosen last time. "This dir" needs a dir.
func (o options) resolved() options {
	if !o.here && !o.all {
		switch loadSetting(stateDir(), "scope") {
		case "here":
			o.here = true
		case "missing":
			o.all = true
		}
	}
	o.here = o.here && o.dir != ""
	return o
}

// scopeName is the scope as the panel words it.
func (o options) scopeName() string {
	switch {
	case o.here:
		return scopeHere
	case o.all:
		return scopeMissing
	}
	return scopeAll
}

func newModel(sessions []*session, loadErr string, opts options) model {
	opts = opts.resolved()
	here, all := opts.here, opts.all
	m := model{
		sessions: sessions,
		loadErr:  loadErr,
		all:      all,
		here:     here,
		hereDir:  opts.dir,
		home:     homeDir(),
		now:      time.Now(),
		ti:       newFilterInput("asgotosession", "Search by title, directory, branch…"),
		listVP:   viewport.New(viewport.WithWidth(50), viewport.WithHeight(20)),
		prevVP:   viewport.New(viewport.WithWidth(40), viewport.WithHeight(20)),
		help:     help.New(),
		keys:     defaultKeys(),
		split:    loadSplit(stateDir()),
		renders:  map[string]rendered{},
		content:  opts.content,
		prune:    opts.prune,
		width:    94,
		height:   24,
	}
	if loadErr != "" && len(sessions) > 0 {
		// Some account could not be read: say so at the foot while the rest
		// lists, and leave the list's own reasons (no matches, the scope key).
		m.notice, m.loadErr = loadErr, ""
	}
	if here {
		m.workOutHere()
	}
	m.ti.SetValue(opts.query)
	m.ti.CursorEnd()
	if m.content {
		m.indexing = true // Init starts it
		m.syncPlaceholder()
	}
	m.syncHelp()
	m.applyFilter()
	m.resize()
	m.renderList()
	return m
}

func (m *model) current() *session {
	if m.cursor >= 0 && m.cursor < len(m.rows) {
		return m.rows[m.cursor].s
	}
	return nil
}

// ---- layout ----

// innerW is the width inside the frame's sides.
func (m *model) innerW() int { return max(20, m.width-2) }

// detailsW is the preview's share of the main section, including the cell of
// padding on each side; prevW is the text width inside it.
func (m *model) detailsW() int { _, w := splitWidths(m.innerW(), m.split); return w }
func (m *model) prevW() int    { return max(10, m.detailsW()-2) }

// listW is what the divider leaves for the list.
func (m *model) listW() int { w, _ := splitWidths(m.innerW(), m.split); return w }

// bodyH is the height of the main section: everything but the frame's own
// lines and the foot.
func (m *model) bodyH() int { return max(1, m.height-frameRows-1) }

func (m *model) resize() {
	sizePanes(&m.listVP, &m.prevVP, m.listW(), m.prevW(), m.bodyH())
	m.syncPreviewHeight()
	m.help.SetWidth(max(0, m.width-4))
	sizeInput(&m.ti, m.width-4)
}

// syncPreviewHeight fits the conversation under the header of the selected
// session, whose height varies (a live session has one more line).
func (m *model) syncPreviewHeight() {
	hh := 0
	if s := m.current(); s != nil {
		hh = lipgloss.Height(previewHeader(s, m.prevW(), m.home)) + 1 // and the blank line under it
	}
	m.prevVP.SetHeight(max(1, m.bodyH()-hh))
}

// rightLines is the right column: the header, a blank line, the conversation,
// never taller than the body.
func (m model) rightLines() []string {
	body := strings.Split(m.prevVP.View(), "\n")
	s := m.current()
	if s == nil {
		return body
	}
	lines := append(append(strings.Split(previewHeader(s, m.prevW(), m.home), "\n"), ""), body...)
	return lines[:min(len(lines), max(1, m.bodyH()))] // a frame too short for both keeps the header
}

// resizeList moves the divider between the list and the preview by one step.
func (m *model) resizeList(grow bool) tea.Cmd {
	m.split = moveSplit(stateDir(), m.split, grow)
	m.resize()
	m.renderList()
	return m.updatePreview()
}

// ---- filtering ----

func (m *model) visible() []*session {
	var here []string
	if m.here {
		here = m.hereSc.roots
	}
	return visibleSessions(m.sessions, m.all, here)
}

// hereRootsNow is what "this dir" covers while that is the scope, else nil.
func (m *model) hereRootsNow() []string {
	if m.here {
		return m.hereSc.roots
	}
	return nil
}

// searched is what the query runs over: the list, or every session when a
// query is typed in "this dir" (searchedSessions). The counter's total.
func (m *model) searched() []*session {
	return searchedSessions(m.sessions, m.all, m.hereRootsNow(), m.hasQuery())
}

// workOutHere finds what "this dir" covers, the first time the scope is
// used: it runs git, and visible() runs on every key and every frame.
func (m *model) workOutHere() {
	if !m.hereDone {
		m.hereSc, m.hereDone = hereRoots(m.hereDir), true
	}
}

func (m *model) applyFilter() {
	q := m.ti.Value()
	switch {
	case m.searching():
		// The rows of the last search stay until the next one is in; enter
		// and ctrl+y wait for it (pending).
		m.rows = m.hitRows
	case m.content:
		m.rows = filterSessions(m.visible(), "", m.home) // no terms: the plain list
	default:
		m.rows = hereFirst(filterSessions(m.searched(), q, m.home), m.hereRootsNow())
	}
	m.cursor = 0
	if len(m.rows) == 0 {
		m.cursor = -1
	}
}

// keepCursorOn puts the cursor back on a session, known by its transcript:
// an id may repeat across accounts.
func (m *model) keepCursorOn(file string) {
	for i, r := range m.rows {
		if r.s.file == file {
			m.cursor = i
			return
		}
	}
}

// refilter re-applies the query. Typing jumps to the best match; with an empty
// query, or when keep is set (an option changed, which is not a search), the
// cursor stays on the row it was on. A row that is gone leaves the cursor on
// the best match.
func (m *model) refilter(keep bool) {
	file := ""
	if s := m.current(); s != nil {
		file = s.file
	}
	m.applyFilter()
	if keep || !m.hasQuery() {
		m.keepCursorOn(file)
	}
}

// hasQuery reports whether the input holds a query as the mode reads it:
// content terms (contentTerms) in content search, else hasTerms. Without one
// nothing is filtered, so the list never says "No matches".
func (m *model) hasQuery() bool {
	if m.content {
		return len(contentTerms(m.ti.Value())) > 0
	}
	return hasTerms(m.ti.Value())
}

// nextScope is the scope ctrl+a, the family's "list more" key, moves to, and
// what the help calls it: this directory, everywhere, everywhere plus the
// sessions whose directory is gone, and around again. Without a directory to
// narrow to, the first step is left out.
func (m model) nextScope() (here, all bool, name string) {
	switch {
	case m.here:
		return false, false, "everywhere"
	case !m.all:
		return false, true, "missing dirs"
	case m.hereDir != "":
		return true, false, "this dir"
	}
	return false, false, "hide missing"
}

// The scopes as the panel names them, in the order ctrl+a walks them.
const (
	scopeHere    = "this dir"
	scopeAll     = "everywhere"
	scopeMissing = "+ missing dirs"
)

// The values of the search option.
const (
	searchTitles        = "titles"
	searchConversations = "conversations"
)

// options is what the panel offers: the scope, which keeps ctrl+a (without a
// directory to narrow to there is no "this dir"), and what the query searches,
// which keeps ctrl+f.
func (m *model) options() []option {
	values, cur := []string{scopeAll, scopeMissing}, 0
	if m.all {
		cur = 1
	}
	if m.hereDir != "" {
		values, cur = append([]string{scopeHere}, values...), cur+1
		if m.here {
			cur = 0
		}
	}
	search := 0
	if m.content {
		search = 1
	}
	return []option{
		{id: "scope", label: "Sessions", values: values, cur: cur, key: "^a"},
		{id: "search", label: "Search", values: []string{searchTitles, searchConversations}, cur: search, key: "^f"},
	}
}

// optionValue is the name of value v of the option id; "" when there is none.
func (m *model) optionValue(id string, v int) string {
	for _, o := range m.options() {
		if o.id == id && v >= 0 && v < len(o.values) {
			return o.values[v]
		}
	}
	return ""
}

// setOption applies an option: the key and the panel both come through here.
func (m *model) setOption(id string, v int) tea.Cmd {
	name := m.optionValue(id, v)
	switch {
	case name == "":
		return nil
	case id == "search":
		return m.setContent(name == searchConversations)
	case id != "scope":
		return nil
	}
	// The scope moves and is remembered.
	m.here, m.all = name == scopeHere, name == scopeMissing
	if m.here {
		m.workOutHere()
	}
	saveSetting(stateDir(), "scope", map[string]string{scopeHere: "here", scopeAll: "everywhere", scopeMissing: "missing"}[name])
	// The old scope's rows go, whatever the query (they would flash on the
	// next key), and so does what they were for: a scope that comes back
	// around before the search ran is still a search to run.
	m.hitRows, m.hitKey = nil, searchKey{gen: -1}
	m.syncHelp()
	m.refilter(true)
	m.renderList()
	return tea.Batch(m.updatePreview(), m.scheduleSearch())
}

// syncHelp makes the toggles describe what pressing them would do next.
func (m *model) syncHelp() {
	_, _, name := m.nextScope()
	m.keys.Toggle.SetHelp("^a", name)
	if m.content {
		m.keys.Content.SetHelp("^f", "search titles")
	} else {
		m.keys.Content.SetHelp("^f", "search conversations")
	}
}

// ---- content search ----

// searchKey is what a content search was run for: a result is shown only
// while all of it is still what the popup is searching.
type searchKey struct {
	query     string
	here, all bool
	gen       int
}

func (m *model) wantKey() searchKey {
	return searchKey{query: m.ti.Value(), here: m.here, all: m.all, gen: m.ixGen}
}

// searching reports whether the list is a content search result: the mode
// is on and the query has terms as content search reads them
// (contentTerms). Without terms the list is the plain one.
func (m *model) searching() bool { return m.content && len(contentTerms(m.ti.Value())) > 0 }

// pending reports whether the rows are not yet the result of the query as it
// is: the index is being built, or the search has not come back.
func (m *model) pending() bool { return m.searching() && m.hitKey != m.wantKey() }

// syncPlaceholder says in the empty input what the query searches.
func (m *model) syncPlaceholder() {
	if m.content {
		m.ti.Placeholder = "Search inside conversations…"
	} else {
		m.ti.Placeholder = "Search by title, directory, branch…"
	}
}

// setContent turns content search on or off. The first time it goes on the
// index is built (what is missing of it) and loaded, off the update loop.
func (m *model) setContent(on bool) tea.Cmd {
	if on == m.content {
		return nil
	}
	m.content = on
	m.hitRows, m.hitKey = nil, searchKey{gen: -1}
	m.syncPlaceholder()
	m.syncHelp()
	m.refilter(true)
	m.renderList()
	var start tea.Cmd
	if on && m.ix == nil && !m.indexing {
		m.indexing = true
		start = indexCmd(indexDir(), m.sessions, m.prune)
	}
	return tea.Batch(start, m.updatePreview(), m.scheduleSearch())
}

// searchDebounce is how long typing must pause before a search runs.
const searchDebounce = 150 * time.Millisecond

type (
	// indexProgressMsg and indexDoneMsg come from the build, through ch.
	indexProgressMsg struct {
		done, total int
		ch          chan tea.Msg
	}
	indexDoneMsg struct {
		ix   *convIndex
		errs []error
	}
	searchTickMsg struct{ seq int }
	searchDoneMsg struct {
		key  searchKey
		hits []contentHit
	}
)

// indexCmd builds what is missing of the index, prunes it when allowed and
// loads it. A tea.Cmd returns one message, so the build runs in a goroutine
// that reports through a channel, and every progress message asks for the
// next one (waitIndex).
func indexCmd(dir string, sessions []*session, prune bool) tea.Cmd {
	return func() tea.Msg {
		ch := make(chan tea.Msg, 1)
		go func() {
			_, heads, errs := buildIndex(dir, sessions, func(done, total int) {
				select { // progress may be dropped; the end never is
				case ch <- indexProgressMsg{done: done, total: total, ch: ch}:
				default:
				}
			})
			if prune {
				_, _ = pruneIndex(dir, sessions)
			}
			ch <- indexDoneMsg{ix: loadIndex(dir, sessions, heads), errs: errs}
		}()
		return <-ch
	}
}

func waitIndex(ch chan tea.Msg) tea.Cmd { return func() tea.Msg { return <-ch } }

// scheduleSearch runs the search of the query as it is once typing pauses,
// unless the rows already are its result or the index is not loaded yet.
func (m *model) scheduleSearch() tea.Cmd {
	if !m.searching() || m.ix == nil || !m.pending() {
		return nil
	}
	m.seq++
	seq := m.seq
	return tea.Tick(searchDebounce, func(time.Time) tea.Msg { return searchTickMsg{seq: seq} })
}

// searchCmd searches the index off the update loop.
func (m *model) searchCmd() tea.Cmd {
	ix, sessions, key := m.ix, m.searched(), m.wantKey()
	return func() tea.Msg {
		return searchDoneMsg{key: key, hits: searchIndex(ix, sessions, key.query)}
	}
}

// showHits makes a search result the list: newest first, the cursor on the
// first row, or still on the row it was on when only the scope or the index
// changed.
func (m *model) showHits(key searchKey, hits []contentHit) tea.Cmd {
	file := ""
	if s := m.current(); s != nil && key.query == m.hitKey.query {
		file = s.file
	}
	rows := make([]sessionRow, len(hits))
	for i := range hits {
		rows[i] = sessionRow{s: hits[i].s, hit: &hits[i]}
	}
	m.hitRows, m.hitKey = hereFirst(rows, m.hereRootsNow()), key
	m.applyFilter()
	m.keepCursorOn(file)
	m.renderList()
	return m.updatePreview()
}

// ---- list rendering ----

const ageColW = 4

func (m *model) renderList() {
	w := m.listW()
	var b strings.Builder
	for i, r := range m.rows {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(m.sessionLine(r, i == m.cursor, w))
	}
	m.listVP.SetContent(b.String())
	m.ensureVisible()
}

// sessionLine renders one row in fixed columns: live mark, title, account
// (when not personal), directory, age. A list too narrow for a readable title
// drops the account and the directory, which the preview shows anyway. The selected row is padded to the full width before
// styling so its background spans the whole column.
func (m *model) sessionLine(r sessionRow, selected bool, width int) string {
	pathW := (width - 2) * 2 / 5
	if pathW < 12 {
		pathW = 12
	}
	titleW := width - 2 - 1 - pathW - 1 - ageColW
	acct := r.s.accountTag()
	if titleW < 24 {
		pathW, titleW = 0, max(8, titleW+pathW+1)
	}
	if acct != "" {
		aw := lipgloss.Width(acct) + 1
		titleW -= aw
		if titleW < 24 { // no room for both: the preview names the account
			titleW, acct = titleW+aw, ""
		}
	}
	dir := tildePath(r.s.cwd, m.home)
	age := padLeft(compactAge(r.s.last, m.now), ageColW)
	mark := " "
	if r.s.pane != "" {
		mark = "●"
	}
	if selected {
		line := stSel.Render("▌"+mark) + highlight(padRight(r.s.label(), titleW), r.titleIdx, stSel) + stSel.Render(" ")
		if acct != "" {
			line += stSel.Render(acct + " ")
		}
		if pathW > 0 {
			line += selPad(pathCells(dir, len(dir), r.pathIdx, pathW, true), pathW) + stSel.Render(" ")
		}
		return selPad(truncate(line+stSel.Render(age), width), width)
	}
	base := stTitle
	switch {
	case r.s.missing:
		base = stDim
	case r.s.title == "":
		base = lipgloss.NewStyle() // a prompt standing in for a title: not bold
	}
	line := " " + stLive.Render(mark) + padRight(highlight(r.s.label(), r.titleIdx, base), titleW) + " "
	if acct != "" {
		line += stDim.Render(acct) + " "
	}
	if pathW > 0 {
		line += padRight(pathCells(dir, len(dir), r.pathIdx, pathW, false), pathW) + " "
	}
	return truncate(line+stDim.Render(age), width)
}

func (m *model) setCursor(i int) {
	if i < 0 || i >= len(m.rows) {
		return
	}
	m.cursor = i
}

func (m *model) ensureVisible() {
	m.listVP.SetYOffset(scrollTo(m.listVP.YOffset(), m.listVP.Height(), len(m.rows), m.cursor, m.cursor))
}

// ---- preview ----

// updatePreview refreshes the right column with the session under the
// cursor, rendered off the update loop and cached.
func (m *model) updatePreview() tea.Cmd {
	m.syncPreviewHeight()
	s := m.current()
	if s == nil {
		m.prevKey = ""
		m.prevVP.SetContent("")
		return nil
	}
	key := previewKey(s.file, m.prevW())
	hit := m.rows[m.cursor].hit
	var terms []string
	if hit != nil {
		// The same session anchored elsewhere, or for other terms, is
		// another render.
		terms = contentTerms(m.hitKey.query)
		key += "|" + m.hitKey.query + "|" + strconv.FormatInt(hit.anchor.off, 10) + ":" + strconv.Itoa(hit.anchor.ord)
	}
	if key == m.prevKey {
		return nil
	}
	m.prevKey = key
	if c, ok := m.renders[key]; ok {
		m.showPreview(c)
		return nil
	}
	m.prevVP.SetContent(stDim.Render("reading…"))
	if hit != nil {
		return renderAnchoredCmd(*s, *hit, terms, key, m.prevW())
	}
	return renderPreviewCmd(*s, key, m.prevW())
}

// showPreview lands on the end of the conversation, where it was left, which
// is what tells one session from another; a content search result lands on
// the turn that matched.
func (m *model) showPreview(r rendered) {
	m.prevVP.SetContent(r.content)
	if r.anchor < 0 {
		m.prevVP.GotoBottom()
		return
	}
	m.prevVP.SetYOffset(r.anchor)
}

// ---- resuming ----

// queueResume quits so the session can be resumed after the TUI is gone.
// With nowhere to resume it, it stays in the popup and says why: anything
// printed after the popup closes is lost.
func (m *model) queueResume(s *session) tea.Cmd {
	if s == nil {
		return nil
	}
	if !dirExists(s.cwd) {
		m.notice = "cannot resume: " + tildePath(s.cwd, m.home) + " no longer exists"
		return nil
	}
	m.chosen = s
	return tea.Quit
}

// ---- bubbletea ----

// Init starts no preview: the size is not known yet, and a render at a made-up
// width is one nobody sees that holds a slot. The first tea.WindowSizeMsg
// starts it, as in asgitlog.
// Opened in content search (-grep), it starts the index.
func (m model) Init() tea.Cmd {
	if m.content && m.ix == nil {
		return tea.Batch(textinput.Blink, indexCmd(indexDir(), m.sessions, m.prune))
	}
	return textinput.Blink
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.resize()
		m.renderList()
		return m, m.updatePreview()

	case previewMsg:
		m.renders[msg.key] = msg.rendered
		if msg.key == m.prevKey {
			m.showPreview(msg.rendered)
		}
		return m, nil

	case indexProgressMsg:
		m.ixDone, m.ixTotal = msg.done, msg.total
		return m, waitIndex(msg.ch)

	case indexDoneMsg:
		m.indexing, m.ix, m.ixDone, m.ixTotal = false, msg.ix, 0, 0
		m.ixGen++
		// A transcript whose build failed has no usable index, so it is
		// among the missing ones too.
		if n := max(len(msg.errs), msg.ix.missing); n > 0 {
			m.notice = plural(n, "transcript") + " could not be indexed"
			if len(msg.errs) > 0 {
				m.notice += ": " + msg.errs[0].Error()
			}
		}
		return m, m.scheduleSearch()

	case searchTickMsg:
		if msg.seq != m.seq || !m.pending() || m.ix == nil {
			return m, nil // typing went on, or nothing is left to search
		}
		return m, m.searchCmd()

	case searchDoneMsg:
		if msg.key != m.wantKey() || !m.searching() {
			return m, nil // the query, the scope, the mode or the index moved on
		}
		return m, m.showHits(msg.key, msg.hits)

	case flashMsg:
		return m, m.flash.set(string(msg))

	case flashErrMsg:
		return m, m.flash.fail(string(msg))

	case clearFlashMsg:
		m.flash.clear(msg)
		return m, nil

	case tea.KeyPressMsg:
		return m.handleKey(msg)

	case tea.MouseWheelMsg:
		if m.panel.open {
			return m, nil
		}
		// Over the list the wheel moves the selection, as in asgitlog; anywhere
		// else it scrolls the preview.
		if m.overList(msg.X, msg.Y) {
			if k, ok := wheelKey(msg); ok {
				return m.handleKey(k)
			}
			return m, nil
		}
		m.prevVP, _ = m.prevVP.Update(msg)
		return m, nil

	case tea.MouseClickMsg:
		if m.panel.open {
			return m, nil
		}
		return m.handleClick(msg)

	case tea.PasteMsg:
		if m.panel.open {
			return m, nil // nothing is typed under the panel
		}
		return m.toInput(msg)

	default:
		// Whatever else the input takes (its own paste, the cursor's blink).
		return m.toInput(msg)
	}
}

func (m model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	m.notice = ""
	switch {
	case msg.String() == "ctrl+c":
		return m, tea.Quit
	case m.panel.open:
		// The panel takes every key: esc closes it before anything else.
		if a := m.panel.update(msg, m.options()); a.id != "" {
			return m, m.setOption(a.id, a.value)
		}
		return m, nil
	case isHelpKey(msg):
		m.panel.toggle()
		return m, nil
	case msg.String() == "q" && m.ti.Value() == "":
		// q quits only while the filter is empty; otherwise it is text.
		return m, tea.Quit
	case key.Matches(msg, m.keys.Quit):
		return m, tea.Quit
	case key.Matches(msg, m.keys.Open):
		if m.pending() {
			return m, nil // the rows are not the result of this query yet
		}
		return m, m.queueResume(m.current())
	case key.Matches(msg, m.keys.Toggle):
		return m, m.setOption("scope", nextValue(m.options(), "scope"))
	case key.Matches(msg, m.keys.Content):
		return m, m.setOption("search", nextValue(m.options(), "search"))
	case key.Matches(msg, m.keys.Copy):
		// The id is what `claude --resume` takes. A row of a search that is
		// not the query's yet is not copied.
		if s := m.current(); s != nil && !m.pending() {
			return m, copyCmd("asgotosession", "", s.id)
		}
		return m, copyCmd("asgotosession", "", "")
	case m.keys.Nav.matches(msg):
		m.setCursor(m.keys.Nav.move(msg, m.cursor, len(m.rows), m.listVP.Height(), nil))
		m.renderList()
		return m, m.updatePreview()
	case key.Matches(msg, m.keys.Shrink):
		return m, m.resizeList(false)
	case key.Matches(msg, m.keys.Grow):
		return m, m.resizeList(true)
	case key.Matches(msg, m.keys.PrevUp):
		m.prevVP.ScrollUp(3)
		return m, nil
	case key.Matches(msg, m.keys.PrevDown):
		m.prevVP.ScrollDown(3)
		return m, nil
	}

	return m.toInput(msg)
}

// toInput hands a message to the filter input and, when that changed the
// query, filters again: a key, a paste from the terminal (tea.PasteMsg) or the
// input's own ctrl+v all come through here, so the list never lags behind
// what the input shows. A message that leaves the query alone moves nothing.
func (m model) toInput(msg tea.Msg) (tea.Model, tea.Cmd) {
	cmd, changed := typeInto(&m.ti, msg)
	if !changed {
		return m, cmd
	}
	m.refilter(false)
	m.renderList()
	return m, tea.Batch(cmd, m.updatePreview(), m.scheduleSearch())
}

// overList reports whether a screen cell is inside the list.
func (m *model) overList(x, y int) bool {
	return inList(x, y, listY, m.listW(), m.bodyH())
}

// handleClick moves the cursor to the row under a left click on the list. It
// never resumes anything: that stays on enter.
func (m model) handleClick(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	if msg.Button != tea.MouseLeft || !m.overList(msg.X, msg.Y) {
		return m, nil
	}
	i, ok := rowUnder(msg.Y, listY, m.listVP.YOffset(), len(m.rows))
	if !ok || i == m.cursor {
		return m, nil
	}
	m.setCursor(i)
	m.renderList()
	return m, m.updatePreview()
}

func (m model) View() tea.View { return popupView(m.render(), true) }

// render stacks the sections in one frame (see frame.go). The foot carries
// the directory the popup was opened from; what the list is narrowed to fits
// next to the counter.
func (m model) render() string {
	w := m.width
	out := frameHead(w, withDevMark(m.status()), m.ti.View())
	out = append(out, splitMain(m.listLines(), m.rightLines(),
		m.listW(), m.detailsW(), m.counter(), scrollPos(&m.prevVP))...)
	out = append(out, framed(w, footLine(m.flash, m.notice, m.context(), m.help, m.keys, w-4)), hline(w, "╰", "╯", "", ""))
	if m.panel.open {
		keys := keyLines(m.help, m.keys, w-10)
		out = overlay(out, panelLines(m.options(), m.panel.cursor, keys, w-4, len(out)-2), w)
	}
	return strings.Join(out, "\n")
}

// context is the directory the popup was opened from, for the foot, fitted to
// the room the panel's key leaves: a long directory loses its head. Empty
// when herdr gave none (paneCwd), and then the foot is the help.
func (m model) context() string {
	if m.indexing {
		p := "indexing conversations…"
		if m.ixTotal > 0 {
			p = "indexing " + strconv.Itoa(m.ixDone) + "/" + strconv.Itoa(m.ixTotal) + "…"
		}
		return stInfo.Render(truncate(p, footRoom(m.help, m.keys, m.width-4)))
	}
	if m.hereDir == "" {
		return ""
	}
	return stInfo.Render(pathTail(tildePath(m.hereDir, m.home), footRoom(m.help, m.keys, m.width-4)))
}

// counter is the matches/total count of the current mode, for the edge under
// the list.
func (m model) counter() string {
	return stCount.Render(strconv.Itoa(len(m.rows)) + "/" + strconv.Itoa(len(m.searched())))
}

// status is what the list is narrowed or widened to (the scope, as in
// asgitlog), for the edge over the input.
func (m model) status() string {
	var scope []string
	if m.here {
		// A long directory loses its head, not its tail, like the list's paths.
		in := "in " + pathTail(tildePath(m.hereDir, m.home), max(10, m.width/3))
		if m.hereSc.worktrees > 0 {
			in += " +worktrees"
		}
		if m.hasQuery() {
			in += " first" // a query searches everywhere, this directory on top
		}
		scope = append(scope, in)
	}
	if m.all {
		scope = append(scope, "+missing dirs")
	}
	var out []string
	if len(scope) > 0 {
		out = append(out, stScope.Render("["+strings.Join(scope, ", ")+"]"))
	}
	if m.content {
		out = append(out, stScope.Render("[content]"))
	}
	return strings.Join(out, " ")
}

// listLines is the list as exactly bodyH lines of listW cells.
func (m model) listLines() []string { return fitLines(m.leftColumn(), m.bodyH(), m.listW()) }

// leftColumn is the list, or the reason there is nothing to list.
func (m model) leftColumn() string {
	if len(m.rows) > 0 {
		return m.listVP.View()
	}
	q := m.ti.Value()
	if !m.hasQuery() {
		q = "" // not a query in this mode (spaces; a bare ~ or ' for titles, a bare " for content): not "No matches"
	}
	if m.pending() && m.loadErr == "" {
		what := " Searching…"
		if m.indexing {
			what = " Indexing conversations…"
		}
		return stDim.Render(truncate(what, m.listW()))
	}
	if !m.here {
		return emptyList(m.loadErr, q, "No sessions yet", m.listW())
	}
	// The reason is short enough for the default list; the key that widens
	// the scope goes on a line of its own, as the help names it.
	out := emptyList(m.loadErr, q, "No sessions here", m.listW())
	if m.loadErr == "" && q == "" {
		_, _, next := m.nextScope()
		out += "\n" + stDim.Render(truncate(" ^a: "+next, m.listW()))
	}
	return out
}
