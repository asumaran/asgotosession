package main

// The conversation index: what content search (ctrl+f, -grep) looks in. One
// file per transcript under <state dir>/index, named by a hash of the
// transcript's full path, built the first time the search is used and again
// whenever the transcript changed. Building reads the whole transcript once;
// searching only reads the index files, which hold the text of the
// conversation and nothing else.
//
// File format, plain text, one record per line:
//
//	v1<TAB><mtime ns><TAB><size><TAB><transcript path>
//	<line offset><TAB><block ordinal><TAB><kind><TAB><text>
//	...
//
// The header names the transcript and the mtime and size it was built from;
// the index is valid while both still match. A record is one block of a
// message: its line's byte offset in the transcript, the block's position in
// that line's content, its kind (u: typed by the user, a: written by the
// assistant, t: a tool call or result) and its text on one line. A tool block
// contributes only its URLs, ticket keys and PR numbers, never its body.
// Searching looks at the text field only: a number in a query never matches
// an offset.
//
// The index keeps conversation text after its transcript is deleted, until the
// next build that may prune it (pruneIndex).

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	indexVersion      = "v1"
	indexMaxTokens    = 256 // tokens a tool block contributes at most
	indexBuildRetries = 3   // a transcript rewritten (shorter) while indexed this many times is an error
	staleTmpAge       = time.Hour
)

// indexDir is where the index files live.
func indexDir() string { return filepath.Join(stateDir(), "index") }

// indexPath is the index file of a transcript, named by a hash of its full
// path: two accounts, or an override, never share one.
func indexPath(dir, file string) string {
	sum := sha256.Sum256([]byte(file))
	return filepath.Join(dir, hex.EncodeToString(sum[:16])+".idx")
}

func indexHeader(file string, mtime, size int64) string {
	return indexVersion + "\t" + strconv.FormatInt(mtime, 10) + "\t" + strconv.FormatInt(size, 10) + "\t" + file + "\n"
}

// ---- what a line contributes ----

// block is one indexed block of a transcript line.
type block struct {
	ord  int  // position in the line's content (0 for a plain string)
	kind byte // 'u', 'a' or 't'
	text string
}

// lineBlocks returns what one transcript line contributes to the index, in
// the order of its content: what the user typed, what the assistant wrote,
// and the URLs, ticket keys and PR numbers of its tool calls and results. A
// candidate is any line that contains a user or assistant type (the type is
// not the first key: real lines start with "parentUuid"); the decode decides.
// Subagent lines and other types are left out.
func lineBlocks(line []byte) []block {
	if !bytes.Contains(line, userPre) && !bytes.Contains(line, assistantPre) {
		return nil
	}
	var m struct {
		Type        string `json:"type"`
		IsSidechain bool   `json:"isSidechain"`
		Message     struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &m) != nil || m.IsSidechain || (m.Type != "user" && m.Type != "assistant") {
		return nil
	}
	user := m.Type == "user"
	textBlock := func(ord int, t string) []block {
		switch {
		case user && typedByUser(t):
			return []block{{ord: ord, kind: 'u', text: t}}
		case !user && strings.TrimSpace(t) != "":
			return []block{{ord: ord, kind: 'a', text: t}}
		}
		return nil
	}
	var s string
	if json.Unmarshal(m.Message.Content, &s) == nil {
		return textBlock(0, s)
	}
	var parts []struct {
		Type    string          `json:"type"`
		Text    string          `json:"text"`
		Input   json.RawMessage `json:"input"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(m.Message.Content, &parts) != nil {
		return nil
	}
	var out []block
	for i, p := range parts {
		switch p.Type {
		case "text":
			out = append(out, textBlock(i, p.Text)...)
		case "tool_use":
			if t := toolTokens(p.Input); t != "" {
				out = append(out, block{ord: i, kind: 't', text: t})
			}
		case "tool_result":
			if t := toolTokens(p.Content); t != "" {
				out = append(out, block{ord: i, kind: 't', text: t})
			}
		}
	}
	return out
}

// tokenRe finds what a tool block is searched by: URLs, ticket keys
// (ESHOP-551) and PR numbers (#8972, pull/8972).
var tokenRe = regexp.MustCompile(`https?://[^\s"'<>` + "`" + `\\]+|\b[A-Z][A-Z0-9]+-\d+\b|pull/\d+|\B#\d+\b`)

// toolTokens is the tokens of a tool block's input or content, deduplicated,
// space-separated. The JSON is decoded first so an escaped newline never
// sticks to a URL.
func toolTokens(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	seen := map[string]bool{}
	var out []string
	var walk func(v any)
	walk = func(v any) {
		if len(out) >= indexMaxTokens {
			return
		}
		switch v := v.(type) {
		case string:
			for _, t := range tokenRe.FindAllString(v, -1) {
				t = strings.TrimRight(t, ".,;:!?)]}'")
				if t != "" && !seen[t] && len(out) < indexMaxTokens {
					seen[t] = true
					out = append(out, t)
				}
			}
		case []any:
			for _, e := range v {
				walk(e)
			}
		case map[string]any:
			// In key order: with the cap, map order would keep another
			// subset of tokens on every build.
			keys := make([]string, 0, len(v))
			for k := range v {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				walk(v[k])
			}
		}
	}
	walk(v)
	return strings.Join(out, " ")
}

// flatText puts a block's text on one line: every run of whitespace or
// control characters (tabs and newlines among them) becomes one space, so a
// phrase matches across a line break.
func flatText(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || r < 0x20 || r == 0x7f
	}), " ")
}

// ---- building ----

var errChanged = errors.New("was rewritten while it was indexed")

// indexValid reports whether the index file of a transcript was built from
// the transcript as it is now (same path, mtime and size).
func indexValid(dir, file string, st os.FileInfo) bool {
	f, err := os.Open(indexPath(dir, file))
	if err != nil {
		return false
	}
	defer f.Close()
	head, err := bufio.NewReader(f).ReadString('\n')
	return err == nil && head == indexHeader(file, st.ModTime().UnixNano(), st.Size())
}

// indexTranscript reads the first size bytes of a transcript into index
// records (without the header).
func indexTranscript(file string, size int64) ([]byte, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	br := bufio.NewReaderSize(io.LimitReader(f, size), 256*1024)
	var out bytes.Buffer
	var off int64
	for {
		line, rerr := br.ReadBytes('\n')
		for _, b := range lineBlocks(line) {
			text := flatText(b.text)
			if text == "" {
				continue
			}
			out.WriteString(strconv.FormatInt(off, 10))
			out.WriteByte('\t')
			out.WriteString(strconv.Itoa(b.ord))
			out.WriteByte('\t')
			out.WriteByte(b.kind)
			out.WriteByte('\t')
			out.WriteString(text)
			out.WriteByte('\n')
		}
		off += int64(len(line))
		if rerr == io.EOF {
			return out.Bytes(), nil
		}
		if rerr != nil {
			return nil, rerr
		}
	}
}

// buildOne makes the index of one transcript valid: nothing to do when it
// already is (false), else it is built and published (true). The transcript
// is read up to the size it had when the build started, and checked again
// before the file is published. A transcript only grows while its session
// runs, so one that grew meanwhile still has what was read as its prefix:
// that is published, under the header of what was read, and the next build
// sees the difference and catches up. One that got shorter was rewritten:
// it is read again, up to indexBuildRetries times.
func buildOne(dir, file string) (bool, error) {
	for range indexBuildRetries {
		st, err := os.Stat(file)
		if err != nil {
			return false, err
		}
		if indexValid(dir, file, st) {
			return false, nil
		}
		body, err := indexTranscript(file, st.Size())
		if err != nil {
			return false, err
		}
		data := append([]byte(indexHeader(file, st.ModTime().UnixNano(), st.Size())), body...)
		err = writeIndexFile(indexPath(dir, file), data, func() error {
			now, err := os.Stat(file)
			if err != nil {
				return err
			}
			if now.Size() < st.Size() {
				return errChanged
			}
			return nil
		})
		if errors.Is(err, errChanged) {
			continue
		}
		return err == nil, err
	}
	return false, errChanged
}

// writeIndexFile puts data at path through a temporary file and a rename, so
// a reader never sees half a file and two builders of the same transcript
// never mix their writes. Unlike writeFileAtomic (jsonfile.go) it reports
// what failed: an index that is not written is a session search cannot find.
// check runs right before the rename; an error from it publishes nothing.
func writeIndexFile(path string, data []byte, check func() error) (err error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if check != nil {
		if err = check(); err != nil {
			return err
		}
	}
	return os.Rename(tmp.Name(), path)
}

// buildIndex makes the index of every session valid, NumCPU transcripts at a
// time. It returns how many it built (the others were already valid) and
// what failed, one error per transcript. progress, when given, is called
// after each transcript with how many are done out of the total; it may be
// called from several goroutines, never at the same time.
func buildIndex(dir string, sessions []*session, progress func(done, total int)) (int, []error) {
	jobs := make(chan *session)
	var mu sync.Mutex
	var errs []error
	built, done := 0, 0
	var wg sync.WaitGroup
	for range max(1, runtime.NumCPU()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for s := range jobs {
				ok, err := buildOne(dir, s.file)
				mu.Lock()
				done++
				if ok {
					built++
				}
				if err != nil {
					errs = append(errs, fmt.Errorf("%s: %w", tildePath(s.file, homeDir()), err))
				}
				if progress != nil {
					progress(done, len(sessions))
				}
				mu.Unlock()
			}
		}()
	}
	for _, s := range sessions {
		jobs <- s
	}
	close(jobs)
	wg.Wait()
	return built, errs
}

// pruneIndex deletes the index files of transcripts that are gone: not among
// the sessions and no longer on disk. The caller only asks for it after
// listing every account's default projects dir completely and without error:
// never with CLAUDE_PROJECTS_DIR, never for a narrowed scope, never when an
// account could not be read, so an index is only dropped with its transcript.
func pruneIndex(dir string, sessions []*session) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	keep := make(map[string]bool, len(sessions))
	for _, s := range sessions {
		keep[filepath.Base(indexPath(dir, s.file))] = true
	}
	n := 0
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() && strings.HasPrefix(name, ".tmp-") {
			// A build that was killed mid-write leaves its temporary file,
			// conversation text and all; a live one is younger than this.
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > staleTmpAge {
				if os.Remove(filepath.Join(dir, name)) == nil {
					n++
				}
			}
			continue
		}
		if e.IsDir() || !strings.HasSuffix(name, ".idx") || keep[name] {
			continue
		}
		p := filepath.Join(dir, name)
		src := indexSource(p)
		if src == "" {
			continue // not ours, or unreadable: leave it
		}
		if _, err := os.Stat(src); !os.IsNotExist(err) {
			continue // the transcript is still there (a session without a directory, say)
		}
		if os.Remove(p) == nil {
			n++
		}
	}
	return n, nil
}

// indexSource is the transcript an index file was built from, "" when the
// header cannot be read.
func indexSource(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	head, err := bufio.NewReader(f).ReadString('\n')
	if err != nil {
		return ""
	}
	parts := strings.SplitN(strings.TrimSuffix(head, "\n"), "\t", 4)
	if len(parts) != 4 || parts[0] != indexVersion {
		return ""
	}
	return parts[3]
}

// ---- loading and searching ----

// record is one block as the search sees it: its text case-folded.
type record struct {
	off  int64
	ord  int
	kind byte
	text string // folded (foldBytes): same bytes as the original but for case
}

// convIndex is the index of the listed sessions, loaded in memory once per
// use of the mode: every search after that only reads memory.
type convIndex struct {
	byFile map[string][]record
}

// loadIndex reads the index files of the sessions. A session without one
// (never built, or it failed) has no records; a file that does not belong to
// the session is not read.
func loadIndex(dir string, sessions []*session) *convIndex {
	ix := &convIndex{byFile: make(map[string][]record, len(sessions))}
	jobs := make(chan *session)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range max(1, runtime.NumCPU()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for s := range jobs {
				recs, ok := readRecords(indexPath(dir, s.file), s.file)
				if !ok {
					continue
				}
				mu.Lock()
				ix.byFile[s.file] = recs
				mu.Unlock()
			}
		}()
	}
	for _, s := range sessions {
		jobs <- s
	}
	close(jobs)
	wg.Wait()
	return ix
}

// readRecords parses an index file of file, its text case-folded in place:
// one string for the whole file, and every record a piece of it.
func readRecords(path, file string) ([]record, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	nl := bytes.IndexByte(data, '\n')
	if nl < 0 {
		return nil, false
	}
	parts := strings.SplitN(string(data[:nl]), "\t", 4)
	if len(parts) != 4 || parts[0] != indexVersion || parts[3] != file {
		return nil, false
	}
	body := data[nl+1:]
	foldBytes(body)
	all := string(body)
	var recs []record
	for len(all) > 0 {
		end := strings.IndexByte(all, '\n')
		if end < 0 {
			end = len(all)
		}
		if r, ok := parseRecord(all[:end]); ok {
			recs = append(recs, r)
		}
		all = all[min(len(all), end+1):]
	}
	return recs, true
}

func parseRecord(line string) (record, bool) {
	f := strings.SplitN(line, "\t", 4)
	if len(f) != 4 || len(f[2]) != 1 {
		return record{}, false
	}
	off, err1 := strconv.ParseInt(f[0], 10, 64)
	ord, err2 := strconv.Atoi(f[1])
	if err1 != nil || err2 != nil {
		return record{}, false
	}
	return record{off: off, ord: ord, kind: f[2][0], text: f[3]}, true
}

// originalText is the text of one record as it was written, case and all,
// read again from the index file; "" when it is no longer there.
func originalText(dir, file string, off int64, ord int) string {
	data, err := os.ReadFile(indexPath(dir, file))
	if err != nil {
		return ""
	}
	_, body, ok := bytes.Cut(data, []byte{'\n'})
	if !ok {
		return ""
	}
	for len(body) > 0 {
		line := body
		if i := bytes.IndexByte(body, '\n'); i >= 0 {
			line, body = body[:i], body[i+1:]
		} else {
			body = nil
		}
		if r, ok := parseRecord(string(line)); ok && r.off == off && r.ord == ord {
			return r.text
		}
	}
	return ""
}

// contentTerms splits a content query into what must appear: words separated
// by spaces, and a double-quoted stretch as one phrase (an unclosed quote runs
// to the end). Every term is case-folded.
func contentTerms(q string) []string {
	var out []string
	q = strings.TrimSpace(q)
	for q != "" {
		var t string
		if q[0] == '"' {
			if end := strings.IndexByte(q[1:], '"'); end >= 0 {
				t, q = q[1:1+end], q[2+end:]
			} else {
				t, q = q[1:], ""
			}
			t = strings.Join(strings.Fields(t), " ") // as the index flattens it
		} else {
			end := strings.IndexAny(q, " \t\"")
			if end < 0 {
				end = len(q)
			}
			t, q = q[:end], q[end:]
		}
		if t != "" {
			out = append(out, foldString(t))
		}
		q = strings.TrimLeft(q, " \t")
	}
	return out
}

// contentHit is a session whose conversation has every term.
type contentHit struct {
	s      *session
	turns  []int  // the records that have at least one term
	anchor record // the record that has the most terms, the latest on a tie
}

// searchIndex finds the sessions, among the ones given and in their order
// (newest first), whose conversation has every term of the query: each word,
// and each quoted phrase, in some block of it. A session not given never
// comes out, whatever its index holds.
func searchIndex(ix *convIndex, sessions []*session, query string) []contentHit {
	terms := contentTerms(query)
	if ix == nil || len(terms) == 0 {
		return nil
	}
	var out []contentHit
	found := make([]bool, len(terms))
	for _, s := range sessions {
		recs := ix.byFile[s.file]
		if len(recs) == 0 {
			continue
		}
		clear(found)
		var turns []int
		best, bestN := -1, 0
		for i := range recs {
			n := 0
			for j, t := range terms {
				if strings.Contains(recs[i].text, t) {
					n++
					found[j] = true
				}
			}
			if n == 0 {
				continue
			}
			turns = append(turns, i)
			if n >= bestN { // records come in transcript order: >= keeps the latest
				best, bestN = i, n
			}
		}
		all := true
		for _, f := range found {
			all = all && f
		}
		if all {
			out = append(out, contentHit{s: s, turns: turns, anchor: recs[best]})
		}
	}
	return out
}

// ---- case folding ----

// foldBytes lowercases b in place without changing its length: a rune whose
// lowercase has another UTF-8 length is left as it is. Byte offsets found in
// folded text are therefore offsets in the original too.
func foldBytes(b []byte) {
	for i := 0; i < len(b); {
		c := b[i]
		if c < utf8.RuneSelf {
			if 'A' <= c && c <= 'Z' {
				b[i] = c + ('a' - 'A')
			}
			i++
			continue
		}
		r, n := utf8.DecodeRune(b[i:])
		if lr := unicode.ToLower(r); lr != r && utf8.RuneLen(lr) == n {
			utf8.EncodeRune(b[i:], lr)
		}
		i += n
	}
}

func foldString(s string) string {
	b := []byte(s)
	foldBytes(b)
	return string(b)
}

// termSpans returns the byte offsets of every occurrence of the terms in s,
// for highlight (highlight.go).
func termSpans(s string, terms []string) []int {
	if len(terms) == 0 {
		return nil
	}
	low := foldString(s)
	var idx []int
	for _, t := range terms {
		if t == "" {
			continue
		}
		for from := 0; ; {
			i := strings.Index(low[from:], t)
			if i < 0 {
				break
			}
			for k := from + i; k < from+i+len(t); k++ {
				idx = append(idx, k)
			}
			from += i + len(t)
		}
	}
	return idx
}

// firstTerm is the byte offset of the earliest term in s, -1 when none is.
func firstTerm(s string, terms []string) (at, length int) {
	low := foldString(s)
	at = -1
	for _, t := range terms {
		if i := strings.Index(low, t); i >= 0 && (at < 0 || i < at) {
			at, length = i, len(t)
		}
	}
	return at, length
}

// excerpt is about width runes of s around its first term, with an ellipsis
// where it was cut.
func excerpt(s string, terms []string, width int) string {
	r := []rune(s)
	if len(r) <= width {
		return s
	}
	at, n := firstTerm(s, terms)
	if at < 0 {
		return string(r[:width]) + "…"
	}
	center := utf8.RuneCountInString(s[:at]) + utf8.RuneCountInString(s[at:at+n])/2
	start := max(0, min(center-width/2, len(r)-width))
	out := string(r[start : start+width])
	if start > 0 {
		out = "…" + out
	}
	if start+width < len(r) {
		out += "…"
	}
	return out
}
