package main

// What a Claude Code transcript says about its session: the directory it was
// started in and every other directory it worked in, its branch, its title (a
// custom title, else the latest ai title) and the first prompt the user typed. A transcript is
// <projects>/<project>/<session id>.jsonl, under ~/.claude/projects or
// CLAUDE_PROJECTS_DIR.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// projectsDir is where Claude Code keeps the transcripts.
func projectsDir() string {
	if p := os.Getenv("CLAUDE_PROJECTS_DIR"); p != "" {
		return p
	}
	return filepath.Join(homeDir(), ".claude", "projects")
}

// scanned is what one pass over a transcript yields.
type scanned struct {
	Cwd    string   `json:"cwd"`
	Dirs   []string `json:"dirs,omitempty"` // every cwd recorded, first seen first; Dirs[0] == Cwd
	Branch string   `json:"branch,omitempty"`
	Title  string   `json:"title,omitempty"`
	Prompt string   `json:"prompt,omitempty"`
}

var (
	cwdKey      = []byte(`"cwd":"`)
	aiTitlePre  = []byte(`{"type":"ai-title"`)
	customPre   = []byte(`{"type":"custom-title"`)
	userTypeKey = []byte(`"type":"user"`)
	// Harness records that are never conversation and are skipped whole, for
	// cost: a fifth of the bytes of a long transcript. They are not known to
	// carry a cwd the session's other lines lack; checked against a full JSON
	// decode of every top-level cwd of 449 real transcripts: 0 mismatches.
	skipPre = [][]byte{[]byte(`{"type":"api-request`), []byte(`{"type":"data-flow-records"`)}
)

const promptMaxRunes = 200

// scanTranscript reads a transcript line by line. Lines are matched on raw
// bytes and only the few that matter are decoded: transcripts run to tens of
// megabytes and almost every line is a message body.
func scanTranscript(r io.Reader) scanned {
	var out scanned
	custom := false
	seenRaw := map[string]bool{} // cwd values as written in the file, still JSON-encoded
	seenDir := map[string]bool{} // the same, decoded: two spellings of one path are one dir
	br := bufio.NewReaderSize(r, 256*1024)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 && !hasAnyPrefix(line, skipPre) {
			// Any line may carry the session's cwd, a title line too.
			if raws := newCwdsIn(line, seenRaw); len(raws) > 0 {
				if cwd, branch := topCwd(line); cwd != "" {
					for _, raw := range raws {
						if decodeRaw(raw) == cwd {
							seenRaw[raw] = true
						}
					}
					if !seenDir[cwd] {
						seenDir[cwd] = true
						if out.Cwd == "" {
							out.Cwd, out.Branch = cwd, branch
						}
						out.Dirs = append(out.Dirs, cwd)
					}
				}
			}
			switch {
			case bytes.HasPrefix(line, customPre):
				// A custom title always wins; otherwise keep the latest ai title.
				if t := titleOf(line); t != "" {
					out.Title, custom = t, true
				}
			case bytes.HasPrefix(line, aiTitlePre):
				if t := titleOf(line); t != "" && !custom {
					out.Title = t
				}
			default:
				if out.Prompt == "" && bytes.Contains(line, userTypeKey) {
					out.Prompt = promptOf(line)
				}
			}
		}
		if err != nil {
			return out
		}
	}
}

func hasAnyPrefix(line []byte, prefixes [][]byte) bool {
	for _, p := range prefixes {
		if bytes.HasPrefix(line, p) {
			return true
		}
	}
	return false
}

// newCwdsIn returns the raw (still JSON-encoded) values of the line's "cwd"
// keys that are not in seen. Only the line's top-level cwd counts, and a tool
// input or an attachment may nest another one, so a hit is only a candidate:
// topCwd decides. seen holds raw values, never decoded ones, so a path
// spelled with escapes is told apart from the path those escapes spell.
// Most lines repeat a known value and are never decoded.
func newCwdsIn(line []byte, seen map[string]bool) []string {
	var out []string
	for rest := line; ; {
		i := bytes.Index(rest, cwdKey)
		if i < 0 {
			return out
		}
		rest = rest[i+len(cwdKey):]
		j := rawStringEnd(rest)
		if j < 0 {
			return out
		}
		if raw := string(rest[:j]); !seen[raw] {
			out = append(out, raw)
		}
		rest = rest[j:]
	}
}

// rawStringEnd is the index of the quote that closes a JSON string whose
// body starts s, skipping escaped quotes; -1 when it does not close.
func rawStringEnd(s []byte) int {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			return i
		}
	}
	return -1
}

// decodeRaw decodes the body of a JSON string; "" when it does not decode.
func decodeRaw(raw string) string {
	var v string
	if json.Unmarshal([]byte(`"`+raw+`"`), &v) != nil {
		return ""
	}
	return v
}

// topCwd decodes the line's own cwd and branch.
func topCwd(line []byte) (cwd, branch string) {
	var v struct {
		Cwd       string `json:"cwd"`
		GitBranch string `json:"gitBranch"`
	}
	if json.Unmarshal(line, &v) != nil {
		return "", ""
	}
	return v.Cwd, v.GitBranch
}

func titleOf(line []byte) string {
	var t struct {
		AiTitle     string `json:"aiTitle"`
		CustomTitle string `json:"customTitle"`
	}
	if json.Unmarshal(line, &t) != nil {
		return ""
	}
	if t.CustomTitle != "" {
		return oneLine(t.CustomTitle)
	}
	return oneLine(t.AiTitle)
}

// message is the part of a transcript line the prompt and the preview need.
type message struct {
	Type        string `json:"type"`
	IsSidechain bool   `json:"isSidechain"`
	Message     struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// texts returns the text blocks of a message: the content is either a plain
// string or a list of typed blocks.
func (m *message) texts() []string {
	var s string
	if json.Unmarshal(m.Message.Content, &s) == nil {
		return []string{s}
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(m.Message.Content, &blocks) != nil {
		return nil
	}
	var out []string
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			out = append(out, b.Text)
		}
	}
	return out
}

// typedByUser reports whether a user text is something the person wrote:
// harness entries (command output, reminders, caveats) are wrapped in tags.
func typedByUser(text string) bool {
	t := strings.TrimSpace(text)
	return t != "" && !strings.HasPrefix(t, "<")
}

func promptOf(line []byte) string {
	var m message
	if json.Unmarshal(line, &m) != nil || m.Type != "user" || m.IsSidechain {
		return ""
	}
	for _, t := range m.texts() {
		if typedByUser(t) {
			r := []rune(oneLine(t))
			if len(r) > promptMaxRunes {
				r = r[:promptMaxRunes]
			}
			return string(r)
		}
	}
	return ""
}

// oneLine collapses whitespace so a title never breaks the row.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// transcriptPath finds the transcript of a session id under the projects
// dir; "" when there is none.
func transcriptPath(id string) string {
	if id == "" || strings.ContainsAny(id, `/\*?[`) {
		return ""
	}
	m, _ := filepath.Glob(filepath.Join(projectsDir(), "*", id+".jsonl"))
	if len(m) == 0 {
		return ""
	}
	return m[0]
}

// readTranscript scans the transcript of a session id; false when there is
// none or it cannot be opened.
func readTranscript(id string) (scanned, bool) {
	p := transcriptPath(id)
	if p == "" {
		return scanned{}, false
	}
	f, err := os.Open(p)
	if err != nil {
		return scanned{}, false
	}
	defer f.Close()
	return scanTranscript(f), true
}
