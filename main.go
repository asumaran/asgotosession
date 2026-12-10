// asgotosession: a herdr plugin popup that lists your Claude Code sessions and
// resumes the chosen one in the herdr space of its directory: the pane where
// it is already live, an idle shell of that space, a new tab in it, or a new
// space. Outside herdr it resumes in place, as a plain command.
//
// The data comes from the transcripts of every Claude Code account on the
// machine (~/.claude/projects and each ~/.claude-<name>/projects).
// asgotosession only reads them.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	tea "charm.land/bubbletea/v2"
)

// version is the release tag; overridden at build time via
// -ldflags "-X main.version=vX.Y.Z" (see scripts/release.sh and CI).
var version = "dev"

func main() {
	showVersion := flag.Bool("version", false, "print the embedded version")
	dump := flag.Bool("dump", false, "print the sessions (no TUI)")
	all := flag.Bool("all", false, "also list sessions whose directory no longer exists")
	here := flag.Bool("here", false, "only sessions that worked in the current directory or below it (at a main checkout's root, in its worktrees too)")
	query := flag.String("query", "", "initial filter; with -dump, print the matches and their scores")
	grep := flag.String("grep", "", "search inside the conversations (exact terms, all of them; \"a phrase\" in one turn); with -dump, print the sessions and an excerpt")
	index := flag.Bool("index", false, "build the conversation index content search uses, and exit")
	awaitFocus := flag.String("await-focus", "", "internal: focus this pane once herdr sees the agent in it")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: asgotosession [flags] [query]")
		flag.PrintDefaults()
	}
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return
	}
	if *awaitFocus != "" {
		awaitAgentFocus(herdrRun, *awaitFocus)
		return
	}
	if *query == "" && flag.NArg() > 0 {
		*query = flag.Arg(0)
	}

	opts := options{all: *all, here: *here, dir: paneCwd(), query: *query}
	if *grep != "" {
		opts.content, opts.query = true, *grep
	}
	// The modes that print no live state never ask herdr which sessions are
	// live (a call that may wait 5 seconds).
	if *index {
		os.Exit(indexMain(os.Stdout, os.Stderr))
	}
	if *dump && opts.content {
		os.Exit(grepMain(os.Stdout, os.Stderr, opts))
	}

	start := time.Now()
	accts, sessions, prune, err := loadAll()
	loadErr := ""
	if err != nil {
		loadErr = err.Error()
	}
	if inHerdr() {
		markLive(sessions, liveSessions(herdrRun))
	}
	opts.prune = prune
	if *dump {
		if err != nil {
			fmt.Fprintln(os.Stderr, "asgotosession:", err)
			if len(sessions) == 0 {
				os.Exit(1)
			}
		}
		runDump(os.Stdout, sessions, accts, opts, time.Since(start))
		return
	}

	// Alt screen and mouse mode are declared per frame by View().
	res, err := tea.NewProgram(newModel(sessions, loadErr, opts)).Run()
	if err != nil {
		fmt.Fprintln(os.Stderr, "asgotosession:", err)
		os.Exit(1)
	}
	if s := res.(model).chosen; s != nil {
		if err := runResume(s); err != nil {
			fmt.Fprintln(os.Stderr, "asgotosession:", err)
			os.Exit(1)
		}
	}
}

// loadAll lists the sessions of every account, and says whether the index
// may drop the files of deleted transcripts: only after every default
// projects dir was listed in full.
func loadAll() ([]account, []*session, bool, error) {
	accts := accounts()
	sessions, err := loadSessions(accts, cacheFile(accts))
	return accts, sessions, os.Getenv("CLAUDE_PROJECTS_DIR") == "" && err == nil, err
}

// indexMain is -index: the sessions are listed and indexed. An account that
// could not be listed is reported and makes the exit status 1, after what
// was listed is indexed all the same.
func indexMain(w, errw io.Writer) int {
	_, sessions, prune, err := loadAll()
	if err != nil {
		fmt.Fprintln(errw, "asgotosession:", err)
	}
	code := runIndex(w, errw, sessions, prune)
	if err != nil {
		return 1
	}
	return code
}

// grepMain is -dump -grep: the sessions are listed and searched.
func grepMain(w, errw io.Writer, opts options) int {
	_, sessions, prune, err := loadAll()
	if err != nil {
		fmt.Fprintln(errw, "asgotosession:", err)
		if len(sessions) == 0 {
			return 1
		}
	}
	opts.prune = prune
	return runGrep(w, errw, sessions, opts)
}

// runDump prints what the popup would list, without a TTY. With -query it
// prints the matches and their scores instead.
func runDump(w io.Writer, sessions []*session, accts []account, opts options, took time.Duration) {
	home, now := homeDir(), time.Now()
	opts = opts.resolved()
	var here []string
	scope := opts.scopeName()
	if opts.here {
		sc := hereRoots(opts.dir)
		here = sc.roots
		if sc.worktrees > 0 {
			scope += " +worktrees"
		}
	}
	visible := visibleSessions(sessions, opts.all, here)
	fmt.Fprintf(w, "transcripts: %s (%s), %d resumable, %d shown (scope: %s), loaded in %s\n",
		countOf(len(accts), "account"), accountNames(accts), len(sessions), len(visible), scope, took.Round(time.Millisecond))

	accW := 1
	for _, s := range visible {
		accW = max(accW, len(s.account))
	}
	acctOf := func(s *session) string {
		if s.account == "" {
			return "-"
		}
		return s.account
	}

	if opts.query != "" {
		fmt.Fprintf(w, "query %q:\n", opts.query)
		// As in the popup: a query in "this dir" searches everywhere, this
		// directory's sessions first.
		searched := searchedSessions(sessions, opts.all, here, hasTerms(opts.query))
		for _, r := range hereFirst(filterSessions(searched, opts.query, home), here) {
			fmt.Fprintf(w, "  %5d  %s  %-*s  %-40s %s\n", r.score, r.s.id, accW, acctOf(r.s),
				truncate(r.s.label(), 40), tildePath(r.s.cwd, home))
		}
		return
	}

	for _, s := range visible {
		state := " "
		switch {
		case s.pane != "":
			state = "●"
		case s.missing:
			state = "x"
		}
		fmt.Fprintf(w, "%s %4s  %s  %-*s  %-50s %s\n", state, compactAge(s.last, now), s.id,
			accW, acctOf(s), truncate(s.label(), 50), tildePath(s.cwd, home))
	}
}

// runIndex builds the conversation index of every session and says how it
// went: how many it built, how many failed (each on stderr) and the time.
// The exit code is 1 when any failed.
func runIndex(w, errw io.Writer, sessions []*session, prune bool) int {
	start := time.Now()
	built, _, errs := buildIndex(indexDir(), sessions, progressTo(errw))
	pruned := 0
	if prune {
		pruned, _ = pruneIndex(indexDir(), sessions)
	}
	for _, e := range errs {
		fmt.Fprintln(errw, "asgotosession:", e)
	}
	fmt.Fprintf(w, "indexed %d of %d transcripts, %d failed, %d pruned, in %s\n",
		built, len(sessions), len(errs), pruned, time.Since(start).Round(time.Millisecond))
	if len(errs) > 0 {
		return 1
	}
	return 0
}

// runGrep is -dump -grep: the sessions of the scope whose conversation has
// the query, newest first, each with the kind and an excerpt of the turn that
// matched best. What is missing from the index is built first (progress and
// errors on stderr); the first line times the build, the load, the search and
// the excerpts apart. A query without terms (a bare ") searches nothing: it
// is a usage error, exit 2. A session that could not be indexed was not
// searched: it is reported and the exit status is 1.
func runGrep(w, errw io.Writer, sessions []*session, opts options) int {
	terms := contentTerms(opts.query)
	if len(terms) == 0 {
		fmt.Fprintf(errw, "asgotosession: -grep %q has nothing to search for\n", opts.query)
		return 2
	}
	home, now := homeDir(), time.Now()
	opts = opts.resolved()
	var here []string
	scope := opts.scopeName()
	if opts.here {
		sc := hereRoots(opts.dir)
		here = sc.roots
		if sc.worktrees > 0 {
			scope += " +worktrees"
		}
	}
	visible := visibleSessions(sessions, opts.all, here)

	t0 := time.Now()
	built, heads, errs := buildIndex(indexDir(), visible, progressTo(errw))
	if opts.prune && !opts.here {
		_, _ = pruneIndex(indexDir(), sessions)
	}
	for _, e := range errs {
		fmt.Fprintln(errw, "asgotosession:", e)
	}
	t1 := time.Now()
	ix := loadIndex(indexDir(), visible, heads)
	t2 := time.Now()
	hits := searchIndex(ix, visible, opts.query)
	t3 := time.Now()
	texts := make([]string, len(hits))
	for i, h := range hits {
		if texts[i] = originalText(indexDir(), h.s.file, h.anchor); texts[i] == "" {
			texts[i] = h.anchor.text
		}
	}
	t4 := time.Now()

	round := func(d time.Duration) time.Duration { return d.Round(100 * time.Microsecond) }
	fmt.Fprintf(w, "grep %q: %d of %d sessions (scope: %s), built %d in %s, loaded in %s, searched in %s, excerpts in %s\n",
		opts.query, len(hits), len(visible), scope, built, round(t1.Sub(t0)), round(t2.Sub(t1)), round(t3.Sub(t2)), round(t4.Sub(t3)))
	accW := 1
	for _, h := range hits {
		accW = max(accW, len(h.s.account))
	}
	for i, h := range hits {
		acct := h.s.account
		if acct == "" {
			acct = "-"
		}
		fmt.Fprintf(w, "%s  %-*s  %4s  %-50s %s\n", h.s.id, accW, acct, compactAge(h.s.last, now),
			truncate(h.s.label(), 50), tildePath(h.s.cwd, home))
		fmt.Fprintf(w, "    %c  %s\n", h.anchor.kind, excerpt(texts[i], terms, 60))
	}
	if ix.missing > 0 {
		fmt.Fprintf(errw, "asgotosession: %s could not be indexed; their conversations were not searched\n", countOf(ix.missing, "session"))
	}
	if len(errs) > 0 || ix.missing > 0 {
		return 1
	}
	return 0
}

// progressTo reports the build on a terminal, on one line it rewrites; on
// anything else it stays quiet.
func progressTo(w io.Writer) func(done, total int) {
	f, ok := w.(*os.File)
	if !ok {
		return nil
	}
	if st, err := f.Stat(); err != nil || st.Mode()&os.ModeCharDevice == 0 {
		return nil
	}
	return func(done, total int) {
		fmt.Fprintf(f, "\rindexing %d/%d…", done, total)
		if done == total {
			fmt.Fprint(f, "\r\033[K")
		}
	}
}

// countOf is n things, in words.
func countOf(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}
	return fmt.Sprintf("%d %ss", n, thing)
}
