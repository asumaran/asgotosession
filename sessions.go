package main

// The sessions the popup lists: one <project>/<id>.jsonl per session under
// the projects dir of every account (accounts.go). A transcript is scanned
// once (scanTranscript, in sessiontitle.go) for the directory it must be
// resumed from, every directory it worked in, its branch, its title and its
// first prompt; the result is cached on disk per (path, mtime, size) so
// reopening the popup only reads the transcripts that changed.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// session is one resumable transcript.
type session struct {
	id        string
	file      string   // the transcript: what tells two sessions apart (an id may repeat across accounts)
	account   string   // account name (accounts.go); "" with CLAUDE_PROJECTS_DIR
	configDir string   // CLAUDE_CONFIG_DIR of that account; "" means unset
	pin       bool     // more than one account: resuming must set or clear CLAUDE_CONFIG_DIR
	cwd       string   // first cwd recorded: the directory to resume from
	dirs      []string // every cwd recorded, cwd first
	branch    string
	title     string // custom title, else the latest ai title
	prompt    string // first prompt typed by the user, shown when untitled
	last      time.Time
	missing   bool   // cwd no longer exists
	pane      string // herdr pane where the session is live, if any
	dupID     bool   // another listed session has the same id (another account)
}

// accountTag is the account a row and the preview name: none for the
// personal account (or the override), which resume with CLAUDE_CONFIG_DIR
// unset. Told by the config dir, not the name: ~/.claude-personal is named.
func (s *session) accountTag() string {
	if s.configDir == "" {
		return ""
	}
	return s.account
}

// label is what the title column shows.
func (s *session) label() string {
	switch {
	case s.title != "":
		return s.title
	case s.prompt != "":
		return s.prompt
	}
	return "(untitled)"
}

type cacheEntry struct {
	MTime int64 `json:"mtime"`
	Size  int64 `json:"size"`
	scanned
}

// cacheFile is the disk cache for these accounts. sessions.json was the
// cache of one projects dir without the directories; it is left alone. A
// CLAUDE_PROJECTS_DIR override gets a file of its own, so it never replaces
// the cache of every account.
func cacheFile(accts []account) string {
	if len(accts) == 1 && accts[0].name == "" {
		sum := sha256.Sum256([]byte(accts[0].projectsDir))
		return filepath.Join(stateDir(), "sessions-v2-"+hex.EncodeToString(sum[:4])+".json")
	}
	return filepath.Join(stateDir(), "sessions-v2.json")
}

func loadCache(path string) map[string]cacheEntry {
	c := map[string]cacheEntry{}
	readJSONFile(path, &c)
	return c
}

func saveCache(path string, c map[string]cacheEntry) { writeJSONFile(path, c) }

// ---- loading ----

// loadSessions lists the transcripts of every account, newest first, in one
// pass with one cache read and one cache write. Transcripts without a cwd
// (never got past the first frame) cannot be resumed and are left out. An
// account without a projects dir has no sessions; one that cannot be read is
// an error, returned along with the sessions of the others. cachePath ""
// disables the disk cache.
func loadSessions(accts []account, cachePath string) ([]*session, error) {
	var files []string
	owner := map[string]int{} // transcript -> index in accts
	var errs []error
	var failed []string // projects dirs that could not be listed
	found := 0
	for i, a := range accts {
		m, err := transcriptsIn(a.projectsDir)
		if err != nil {
			if !os.IsNotExist(err) {
				errs = append(errs, err)
				failed = append(failed, a.projectsDir)
			}
			continue
		}
		found++
		for _, f := range m {
			owner[f] = i
		}
		files = append(files, m...)
	}
	if found == 0 && len(errs) == 0 && len(accts) > 0 {
		return nil, fmt.Errorf("no transcripts at %s", tildePath(accts[0].projectsDir, homeDir()))
	}

	var cache map[string]cacheEntry
	if cachePath != "" {
		cache = loadCache(cachePath)
	}
	fresh := make(map[string]cacheEntry, len(files))
	var mu sync.Mutex
	dirty := false

	jobs := make(chan string)
	var wg sync.WaitGroup
	for w := 0; w < runtime.NumCPU(); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for file := range jobs {
				st, err := os.Stat(file)
				if err != nil {
					continue
				}
				e, ok := cache[file]
				if !ok || e.MTime != st.ModTime().UnixNano() || e.Size != st.Size() {
					f, err := os.Open(file)
					if err != nil {
						continue
					}
					e = cacheEntry{MTime: st.ModTime().UnixNano(), Size: st.Size(), scanned: scanTranscript(f)}
					f.Close()
					mu.Lock()
					dirty = true
					mu.Unlock()
				}
				mu.Lock()
				fresh[file] = e
				mu.Unlock()
			}
		}()
	}
	for _, f := range files {
		jobs <- f
	}
	close(jobs)
	wg.Wait()

	if cachePath != "" {
		// An account that could not be listed keeps what the cache knew of
		// it: a passing error must not throw valid entries away.
		save := make(map[string]cacheEntry, len(fresh))
		for f, e := range fresh {
			save[f] = e
		}
		for f, e := range cache {
			if _, ok := save[f]; !ok && underAny(f, failed) {
				save[f] = e
			}
		}
		if dirty || len(save) != len(cache) {
			saveCache(cachePath, save)
		}
	}

	pin := len(accts) > 1
	sessions := make([]*session, 0, len(fresh))
	for file, e := range fresh {
		if e.Cwd == "" {
			continue
		}
		a := accts[owner[file]]
		dirs := e.Dirs
		if len(dirs) == 0 {
			dirs = []string{e.Cwd}
		}
		sessions = append(sessions, &session{
			id:        strings.TrimSuffix(filepath.Base(file), ".jsonl"),
			file:      file,
			account:   a.name,
			configDir: a.configDir,
			pin:       pin,
			cwd:       e.Cwd,
			dirs:      dirs,
			branch:    e.Branch,
			title:     e.Title,
			prompt:    e.Prompt,
			last:      time.Unix(0, e.MTime),
			missing:   !dirExists(e.Cwd),
		})
	}
	sort.Slice(sessions, func(i, j int) bool {
		a, b := sessions[i], sessions[j]
		if !a.last.Equal(b.last) {
			return a.last.After(b.last)
		}
		if a.id != b.id {
			return a.id < b.id
		}
		return a.file < b.file
	})
	markDuplicates(sessions)
	if len(errs) > 0 {
		msgs := make([]string, len(errs))
		for i, e := range errs {
			msgs[i] = e.Error()
		}
		return sessions, errors.New(strings.Join(msgs, "; ")) // one line: it goes in a row of the frame
	}
	return sessions, nil
}

// transcriptsIn lists the transcripts of a projects dir: the .jsonl files
// one level down (deeper ones belong to subagents). Read with os.ReadDir, not
// a glob, so no character of the path is taken as a pattern.
func transcriptsIn(projects string) ([]string, error) {
	dirs, err := os.ReadDir(projects)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, d := range dirs {
		dir := filepath.Join(projects, d.Name())
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue // a file, or a project dir that cannot be read
		}
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
				out = append(out, filepath.Join(dir, e.Name()))
			}
		}
	}
	return out, nil
}

// underAny reports whether path is inside one of dirs.
func underAny(path string, dirs []string) bool {
	for _, d := range dirs {
		if insideDir(d, path) {
			return true
		}
	}
	return false
}

// visibleSessions applies the two list modes: all also lists sessions whose
// directory is gone, here (the roots of hereRoots, nil for everywhere) keeps
// the ones that worked in one of them or below. Whether a session is missing
// still goes by the directory it started in: that is where it resumes.
func visibleSessions(sessions []*session, all bool, here []string) []*session {
	out := make([]*session, 0, len(sessions))
	for _, s := range sessions {
		if s.missing && !all {
			continue
		}
		if here != nil && !workedIn(s, here) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// searchedSessions is what a query runs over. "This dir" narrows the list,
// never a search: a query there looks everywhere (missing directories
// excluded, as in that scope), and hereFirst puts this directory's sessions
// on top. In the other scopes it is the list itself.
func searchedSessions(sessions []*session, all bool, here []string, query bool) []*session {
	if query && here != nil {
		return visibleSessions(sessions, false, nil)
	}
	return visibleSessions(sessions, all, here)
}

// hereFirst moves the rows of the sessions that worked in one of the roots
// to the top; each part keeps its order. Without roots the rows are left
// alone.
func hereFirst(rows []sessionRow, roots []string) []sessionRow {
	if roots == nil {
		return rows
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return workedIn(rows[i].s, roots) && !workedIn(rows[j].s, roots)
	})
	return rows
}

// workedIn reports whether any directory the session recorded is one of the
// roots or below one.
func workedIn(s *session, roots []string) bool {
	dirs := s.dirs
	if len(dirs) == 0 {
		dirs = []string{s.cwd}
	}
	for _, d := range dirs {
		for _, r := range roots {
			if insideDir(r, d) {
				return true
			}
		}
	}
	return false
}

// markDuplicates flags the sessions whose id another one also has.
func markDuplicates(sessions []*session) {
	n := map[string]int{}
	for _, s := range sessions {
		n[s.id]++
	}
	for _, s := range sessions {
		s.dupID = n[s.id] > 1
	}
}

// markLive records the herdr pane each live session runs in. herdr names a
// live session by id only: when two accounts hold the same id, the first
// one listed (the newest) takes the pane.
func markLive(sessions []*session, live map[string]string) {
	taken := map[string]bool{}
	for _, s := range sessions {
		s.pane = ""
		if p := live[s.id]; p != "" && !taken[s.id] {
			s.pane, taken[s.id] = p, true
		}
	}
}

// ---- small helpers ----

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func insideDir(dir, path string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}

func countLabel(n int) string {
	if n == 1 {
		return "1 session"
	}
	return fmt.Sprintf("%d sessions", n)
}

// stateDir is where asgotosession keeps its runtime state.
func stateDir() string { return stateDirFor("asgotosession") }
