package main

// Session preview for the right-hand column: a header (title, directory,
// branch, id) and the tail of the conversation, prompts and replies only.
// Transcripts run to tens of megabytes, so only the last previewTailBytes are
// read, off the update loop as a tea.Cmd; renders are cached per (file,
// width, mtime) so a session that kept going re-renders on its own.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	previewTailBytes = 2 * 1024 * 1024
	previewMaxTurns  = 40
	previewTurnRunes = 1200
)

// rendered is a preview: its content and the line it opens on, -1 for the
// end of the conversation.
type rendered struct {
	content string
	anchor  int
}

type previewMsg struct {
	key string
	rendered
}

// previewKey identifies a render. The mtime component makes stale renders
// unreachable after the transcript grows; a missing file has mtime 0.
func previewKey(file string, width int) string {
	var mtime int64
	if st, err := os.Stat(file); err == nil {
		mtime = st.ModTime().UnixNano()
	}
	return file + "|" + strconv.Itoa(width) + "|" + strconv.FormatInt(mtime, 10)
}

func renderPreviewCmd(s session, key string, width int) tea.Cmd {
	return func() tea.Msg {
		return previewMsg{key: key, rendered: rendered{content: renderSession(&s, width), anchor: -1}}
	}
}

func renderAnchoredCmd(s session, h contentHit, terms []string, key string, width int) tea.Cmd {
	return func() tea.Msg {
		text := originalText(indexDir(), s.file, h.anchor)
		if text == "" {
			text = h.anchor.text // the index moved on: the folded text still says where
		}
		content, line := renderAnchored(&s, h.anchor, text, terms, width)
		return previewMsg{key: key, rendered: rendered{content: content, anchor: line}}
	}
}

// turn is one side of the conversation.
type turn struct {
	user bool
	text string
}

// previewHeader is the instant block above the conversation: title,
// directory, then the account (when not personal), branch, date and id. It
// comes from what the list already knows, so it is there before the
// transcript is read, and it stays put while the conversation scrolls. rightLines puts one blank
// line under it, as in every tool of the family with a header.
func previewHeader(s *session, width int, home string) string {
	lines := []string{stHeader.Render(truncate(s.label(), width))}
	dir := tildePath(s.cwd, home)
	if s.missing {
		dir += " [missing]"
	}
	lines = append(lines, stDim.Render(truncate(dir, width)))
	meta := s.last.Format("02/01 15:04") + " · " + s.id
	if s.branch != "" {
		meta = s.branch + " · " + meta
	}
	if tag := s.accountTag(); tag != "" {
		meta = tag + " · " + meta
	}
	lines = append(lines, stDim.Render(truncate(meta, width)))
	if s.pane != "" {
		lines = append(lines, stLive.Render(truncate("● live in pane "+s.pane, width)))
	}
	return strings.Join(lines, "\n")
}

// renderSession builds the conversation of one session, the part of the
// right column that scrolls.
func renderSession(s *session, width int) string {
	var b strings.Builder
	turns, cut, err := readTail(s.file)
	switch {
	case err != nil:
		b.WriteString(errorBlock(err.Error(), width))
		return b.String()
	case len(turns) == 0:
		b.WriteString(stDim.Render("(no conversation yet)"))
		return b.String()
	}
	if cut {
		b.WriteString(stDim.Render("… earlier turns left out") + "\n\n")
	}
	for i, t := range turns {
		if i > 0 {
			b.WriteString("\n\n")
		}
		if t.user {
			b.WriteString(styleLines(wrapText("❯ "+t.text, width), stUser.Render))
		} else {
			b.WriteString(wrapText(t.text, width))
		}
	}
	return b.String()
}

// readTail returns the last previewMaxTurns turns found in the last
// previewTailBytes of the transcript, and whether anything came before them.
func readTail(file string) (turns []turn, cut bool, err error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	var r io.Reader = f
	if st.Size() > previewTailBytes {
		if _, err := f.Seek(-previewTailBytes, io.SeekEnd); err != nil {
			return nil, false, err
		}
		cut = true
	}
	br := bufio.NewReaderSize(r, 256*1024)
	if cut {
		_, _ = br.ReadBytes('\n') // the seek landed mid-line
	}
	for {
		line, rerr := br.ReadBytes('\n')
		if len(line) > 0 {
			turns = append(turns, turnsOf(line)...)
		}
		if rerr != nil {
			break
		}
	}
	if len(turns) > previewMaxTurns {
		turns, cut = turns[len(turns)-previewMaxTurns:], true
	}
	return turns, cut, nil
}

var (
	userPre      = []byte(`"type":"user"`)
	assistantPre = []byte(`"type":"assistant"`)
)

// turnsOf decodes one transcript line into the turns worth showing: what the
// user typed and what the assistant said. Tool calls, tool results, harness
// entries and subagent chatter are left out.
func turnsOf(line []byte) []turn {
	if !bytes.Contains(line, userPre) && !bytes.Contains(line, assistantPre) {
		return nil
	}
	var m message
	if json.Unmarshal(line, &m) != nil || m.IsSidechain {
		return nil
	}
	var out []turn
	for _, t := range m.texts() {
		switch m.Type {
		case "user":
			if typedByUser(t) {
				out = append(out, turn{user: true, text: clip(t)})
			}
		case "assistant":
			if strings.TrimSpace(t) != "" {
				out = append(out, turn{text: clip(t)})
			}
		}
	}
	return out
}

// clip bounds one turn so a pasted log does not push everything else away.
func clip(text string) string {
	text = strings.TrimSpace(text)
	if r := []rune(text); len(r) > previewTurnRunes {
		return string(r[:previewTurnRunes]) + "…"
	}
	return text
}

// wrapText prepares raw text for the viewport: tabs expanded, control
// characters dropped, lines wrapped at width.
func wrapText(text string, width int) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		l = strings.ReplaceAll(l, "\t", "    ")
		lines[i] = strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f {
				return -1
			}
			return r
		}, l)
	}
	return ansi.Wrap(strings.Join(lines, "\n"), width, "")
}

// ---- a content search hit ----

const (
	anchorTurns  = 20                   // turns shown on each side of the one that matched
	anchorWindow = previewTailBytes / 2 // bytes read on each side of it, at most
)

// lineAt is a transcript line and where it starts.
type lineAt struct {
	off  int64
	data []byte
}

// readAround reads the lines within anchorWindow bytes of the line at off,
// that line included, and reports whether anything was left out on each
// side. Seeking back lands mid-line, so the partial line is dropped; when
// that line runs past off (one huge line before the anchor), reading starts
// at off itself. Forward, reading stops at off+anchorWindow (the anchor line
// gets the window whatever its size): a line that does not fit is not
// loaded, and is said as cut. A read error other than the end of the file is
// returned.
func readAround(file string, off int64) (lines []lineAt, cutBefore, cutAfter bool, err error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, false, false, err
	}
	defer f.Close()
	start := max(0, off-anchorWindow)
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, false, false, err
	}
	br := bufio.NewReaderSize(f, 256*1024)
	pos := start
	if start > 0 {
		partial, rerr := br.ReadBytes('\n')
		if rerr != nil && rerr != io.EOF {
			return nil, false, false, rerr
		}
		pos += int64(len(partial))
		cutBefore = true
		if pos > off {
			if _, err := f.Seek(off, io.SeekStart); err != nil {
				return nil, false, false, err
			}
			br.Reset(f)
			pos = off
		}
	}
	for {
		limit := int64(anchorWindow)
		if pos >= off {
			limit = off + anchorWindow - pos
		}
		if limit <= 0 {
			_, perr := br.Peek(1)
			if perr != nil && perr != io.EOF {
				return nil, false, false, perr
			}
			return lines, cutBefore, perr == nil, nil
		}
		line, fits, rerr := readLineMax(br, limit)
		if !fits {
			return lines, cutBefore, true, nil // the rest of that line is never read
		}
		if len(line) > 0 {
			lines = append(lines, lineAt{off: pos, data: line})
			pos += int64(len(line))
		}
		if rerr == io.EOF {
			return lines, cutBefore, false, nil
		}
		if rerr != nil {
			return nil, false, false, rerr
		}
	}
}

// readLineMax reads one line, its newline included, of at most limit bytes.
// A longer one is not read past limit: fits is false and the line is
// dropped.
func readLineMax(br *bufio.Reader, limit int64) (line []byte, fits bool, err error) {
	for {
		chunk, err := br.ReadSlice('\n')
		if int64(len(line)+len(chunk)) > limit {
			return nil, false, nil
		}
		line = append(line, chunk...)
		if err != bufio.ErrBufferFull {
			return line, true, err
		}
	}
}

// renderAnchored is the conversation around the block a content search
// anchored on: up to anchorTurns turns on each side, read from the
// transcript, and the anchor itself painted from the index text, which shows
// what the turns of the transcript cannot: a tool block (only its URLs, keys
// and PR numbers), the right one of two blocks in a line, and a long turn
// clipped around the match instead of from its start. The terms are marked.
// It returns the content and the line it opens on: the display line of the
// anchor's first match, so the marked term is on screen in a short pane.
func renderAnchored(s *session, anchor record, text string, terms []string, width int) (string, int) {
	lines, cutBefore, cutAfter, err := readAround(s.file, anchor.off)
	if err != nil {
		return errorBlock(err.Error(), width), -1
	}
	var before, after []turn
	for _, l := range lines {
		for _, b := range parseLine(l.data, false) { // tool blocks are not shown
			if l.off == anchor.off && b.ord == anchor.ord {
				continue
			}
			t := turn{user: b.kind == 'u', text: clip(b.text)}
			if l.off < anchor.off || (l.off == anchor.off && b.ord < anchor.ord) {
				before = append(before, t)
			} else {
				after = append(after, t)
			}
		}
	}
	if len(before) > anchorTurns {
		before, cutBefore = before[len(before)-anchorTurns:], true
	}
	if len(after) > anchorTurns {
		after, cutAfter = after[:anchorTurns], true
	}

	var b strings.Builder
	if cutBefore {
		b.WriteString(stDim.Render("… earlier turns left out") + "\n\n")
	}
	for _, t := range before {
		b.WriteString(renderTurn(t, width) + "\n\n")
	}
	hit, at := renderHit(anchor.kind, text, terms, width)
	line := strings.Count(b.String(), "\n") + at
	b.WriteString(hit)
	for _, t := range after {
		b.WriteString("\n\n" + renderTurn(t, width))
	}
	if cutAfter {
		b.WriteString("\n\n" + stDim.Render("… later turns left out"))
	}
	return b.String(), line
}

// renderTurn is one turn as the preview shows it.
func renderTurn(t turn, width int) string {
	if t.user {
		return styleLines(wrapText("❯ "+t.text, width), stUser.Render)
	}
	return wrapText(t.text, width)
}

// renderHit is the block a search matched, from its index text: a turn of
// the user or of the assistant, or a tool block's tokens, dimmed. A long one
// is clipped around its first match. The terms are found in the text before
// it is wrapped, so a phrase or a URL that the wrap splits stays marked on
// both lines, and never in the prefix (❯, tool:) the preview adds. It also
// returns the line of the first match within the block (0 without one).
func renderHit(kind byte, text string, terms []string, width int) (string, int) {
	text = excerpt(text, terms, previewTurnRunes)
	prefix, base := "", lipgloss.NewStyle()
	switch kind {
	case 'u':
		prefix, base = "❯ ", stUser
	case 't':
		prefix, base = "tool: ", stDim
	}
	src := prefix + text
	marked := map[int]bool{}
	first := -1
	for _, i := range termSpans(text, terms) {
		marked[len(prefix)+i] = true
		if first < 0 || len(prefix)+i < first {
			first = len(prefix) + i
		}
	}
	lines := strings.Split(wrapText(src, width), "\n")
	at, cur := 0, 0
	for li, l := range lines {
		start := strings.Index(src[cur:], l)
		if start < 0 {
			// Not a piece of the text (it never happens with flat text):
			// mark what this line holds on its own.
			lines[li] = highlight(l, termSpans(l, terms), base)
			continue
		}
		start += cur
		var idx []int
		for k := range len(l) {
			if marked[start+k] {
				idx = append(idx, k)
			}
		}
		if first >= start && first < start+len(l) {
			at = li
		}
		lines[li] = highlight(l, idx, base)
		cur = start + len(l)
	}
	return strings.Join(lines, "\n"), at
}

// styleLines styles a block line by line: lipgloss pads a multi-line block to
// its widest line.
func styleLines(block string, style func(...string) string) string {
	lines := strings.Split(block, "\n")
	for i, l := range lines {
		lines[i] = style(l)
	}
	return strings.Join(lines, "\n")
}
