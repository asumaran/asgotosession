# CLAUDE.md

Guidance for working in this repository.

## What this is

`asgotosession` is a herdr plugin popup that lists the user's Claude Code
sessions and resumes the chosen one in the herdr space of its directory. Open,
pick, exit: same lifecycle and look as `asgotonotes`, `asgotopr` and `asgoto`,
which this repo is modeled on. It started as the Go port of a bash + fzf
script; what it lists is the rule under Data source: every top-level
transcript of every account that recorded a `cwd`, whose directory still
exists unless the scope includes the missing ones.

It only reads the transcripts. What it writes is its own: its settings (the
panel's option and the list size), its cache and the conversation index
(`index/`, see Content search). The only things it runs are
herdr CLI calls (or `claude --resume` outside herdr), after the TUI has quit.

Distributed as a herdr plugin (`herdr plugin install asumaran/asgotosession`;
the manifest's `[[build]]` runs `scripts/fetch-binary.sh`). Each GitHub Release
attaches the `asgotosession-<os>-<arch>` binaries (macOS and Linux, arm64 and amd64). There is no published library.

## Data source

`<account dir>/projects/<project>/<session id>.jsonl`, written by Claude
Code, one JSON object per line, compact (no space after `:`). The accounts
(`accounts.go`) are `~/.claude` (`personal`, when that dir exists) and every
`~/.claude-<name>` with a `projects/` dir, found on disk with `os.ReadDir` (a
name is never a glob pattern), no fixed list; personal is told by its config
dir being unset, not by its name (`session.accountTag`); a session belongs to the
account whose dir holds its transcript, whatever repo it ran in. The override
`CLAUDE_PROJECTS_DIR` is one account without a name or a config dir. Only
files at that depth are sessions; deeper ones are subagent transcripts. What
is read from each:

- `cwd`: the line's own (top-level) `"cwd":"…"`, never one nested in a tool
  input or an attachment. The FIRST one is the directory Claude Code resumes
  from; a transcript without one never got past its first frame and is left
  out. `gitBranch` comes from the same line. Every distinct cwd, first seen
  first, is kept as the session's `dirs` (`-here` and the filter use them).
- Title: a `{"type":"custom-title"` line always wins; otherwise the LAST
  `{"type":"ai-title"` line.
- First prompt: the first `user` message, not a sidechain, whose text does not
  start with `<` (harness entries such as command output, reminders and
  caveats are wrapped in tags). Shown when there is no title.
- Last activity: the file mtime.

- Content search (`convindex.go`) reads more: every line that contains
  `"type":"user"` or `"type":"assistant"` (anywhere in the line: real lines
  start with `{"parentUuid":`; a line that starts with a `skipPre` type is
  dropped first), decoded and checked for its top-level type,
  sidechains left out; of its `message.content` (a string, or a list of
  typed blocks), the `text` blocks (typed by the user as for the first
  prompt, or written by the assistant) and, of `tool_use` (`input`) and
  `tool_result` (`content`) blocks, only the URLs, ticket keys and PR numbers
  found in their strings.

The format is owned by Claude Code: do not assume fields beyond these.

## Stack & layout

Go single module, single `package main`, static binary. TUI: Bubble Tea v2 +
bubbles v2 (`textinput`, `viewport`, `key`, `help`), lipgloss v2,
`sahilm/fuzzy` for matching. The charm v2 modules are imported under their
canonical `charm.land/<name>/v2` paths (the
`github.com/charmbracelet/<name>/v2` spelling is rejected by `go get`). Files
are split by concern:

- `main.go`: flags (`-version`, `-dump`, `-all`, `-here`, `-query`, `-grep`,
  `-index`, the internal `-await-focus`), `tea.NewProgram`, post-quit
  `runResume`, `runDump` (it writes to an `io.Writer`, so the tests read what
  `-dump` prints; its first line counts the accounts and each row names its
  account), `indexMain` / `runIndex` (`-index`) and `grepMain` / `runGrep`
  (`-dump -grep`); neither asks herdr for live sessions.
- `convindex.go`: the conversation index content search reads: `lineBlocks`
  / `parseLine` (what a transcript line contributes; the preview asks without
  tool blocks), `indexHead` and `indexUsable` (the one validity rule),
  `buildIndex` / `buildOne` / `prepareIndex` / `publishIndex` /
  `writeIndexFile` (built lazily, one file per transcript), `pruneIndex`,
  `loadIndex`, `originalText` (one record, read at its position),
  `contentTerms`, `searchIndex`, and the length-preserving case
  fold (`foldBytes`) that lets an offset in folded text mark the original.
- `accounts.go`: `accounts()`, the accounts on the machine (name, config
  dir, projects dir), and `accountNames`.
- `sessions.go`: `loadSessions` (every account in one parallel scan, one
  cache read and one write), `cacheFile`, `visibleSessions`, `workedIn`,
  `markLive`, `stateDir()`.
- `hereroots.go`: `hereRoots`, what "this dir" covers: the directory, its
  canonical path, and at a main checkout's root its live worktrees (git, run
  once with a timeout).
- `sessiontitle.go`: what a transcript says about its session:
  `projectsDir` (`CLAUDE_PROJECTS_DIR`), `scanTranscript` (raw-byte line
  matching: every top-level cwd with the first one's branch, custom title over
  the latest ai title, first typed prompt), `transcriptPath` and `readTranscript` (by session id). The
  same file in asagents, which titles agents with it.
- `herdr.go`: the herdr CLI behind a `runner` func (`herdrRun`, or `herdrAct`
  for `openInHerdr`, which may create a space; both of `herdrcli.go`, faked in
  tests):
  `liveSessions`, `openInHerdr` (with `openSpace` / `gitCheckout` for a
  directory with no space), `resumeLine` / `execPlan` (the account
  contract, below), `awaitAgentFocus` / `detachAgentFocus`, `runResume`.
- `filter.go`: fuzzy rows.
- `match.go`: `findTight`/`tighten`, the fuzzy matcher with one correction: it
  is greedy (first candidate for each rune, left to right), so a query that
  occurs in one piece could still match scattered letters before it. When the
  query occurs whole, that occurrence is the match, for the highlight and for
  the score. `hasTerms` says whether a query searches for anything: spaces and
  a bare `~` or `'` do not, so they never filter, rank or move the cursor. The
  same file in every tool of the family.
- `text.go`: `truncate`, `padRight`, `padLeft`: fitting text, styled or not,
  into cells. `errorBlock` is an error for a preview: every line of it cut to
  the width, in the error color. The same file in every tool of the family.
- `statedir.go`: `stateDirFor`: the state dir herdr injects
  (`HERDR_PLUGIN_STATE_DIR`) or, when the tool runs on its own, the same
  directory worked out
  (`${XDG_STATE_HOME:-~/.local/state}/herdr/plugins/asumaran.asgotosession`),
  so the popup and a run from the shell share settings and caches. The same
  file in every tool of the family.
- `setting.go`: `loadSetting`, `saveSetting`: a setting the tool remembers,
  one plain-text file each in the state dir. Every option of the panel is
  kept this way, per tool. The same file in every tool of the family that
  needs it.
- `age.go`: `compactAge` (`5m`, `3h`, `2d`, `6w`, `2y`) for a list column and
  `relTime` (`3h ago`) for a sentence. The same file in every tool of the
  family that shows an age.
- `listmouse.go`: `inList`, `rowUnder`, `wheelKey`: the mouse over the list.
  The wheel goes through the same code as the arrows; a click moves the
  cursor and never opens anything. The same file in every tool of the family.
- `prompt.go`: the filter input: its prompt (with the tool's name only outside
  herdr's popup), the placeholder, the `(dev)` mark on the edge over the
  input. `typeInto` hands a message to the input and reports whether the query
  changed: a key, a terminal paste and the input's own `ctrl+v` all edit it,
  and the caller filters again only when it did. The same file in every tool
  of the family.
- `helpfoot.go`: the line at the foot and the key that opens the panel.
  `footLine` is what the foot shows: a flash first, then a notice in the error
  color, else the help cut to the width; with a context (`info`, styled with
  `stInfo` and fitted to `footRoom`) the flash, the notice or the context on
  the left and the panel's key alone on the right (`panelHint`, taken from
  the tool's own `ShortHelp`). The same file in every tool of the family.
- `panel.go`: the panel `f1` opens over the frame: options to change in
  place and every key under them (`option`, `panel`, `panelLines`,
  `overlay`). The same file in every tool of the family.
- `listnav.go`: `listNav`: the keys that move the cursor through a list and
  where each one takes it, group headers skipped. `scrollTo` keeps the cursor
  in view together with the row `withHeader` names: the header of its group
  when that is the row right above. `emptyList` is what a list says instead of
  rows: the error that kept it from loading, in the error color, `No matches`,
  or the tool's own reason. The same file in every tool of the family.
- `highlight.go`: `highlight`/`highlightFrom`, `matchOver`, `onSel`,
  `selPad` and the `stSel`/`stMatch` styles: how a match and the selected row
  look. The same file in every tool of the family.
- `flash.go`: `flash`, `flashMsg`, `flashErrMsg`, `clearFlashMsg`: a word that
  takes the foot for a moment: a confirmation in green (`flash.set`), or
  a key that could do nothing (`nothing to copy`) in the error color
  (`flash.fail`). The same file in every tool of the family.
- `clipboard.go`: `copyCmd`: feeds a text to the system clipboard and reports
  it with a `flashMsg`, or with a `flashErrMsg` when there is nothing to copy
  or the copy fails; `ASGOTOSESSION_CLIPBOARD` replaces the command. The same
  file in every tool of the family.
- `border.go`: `hline`, `framed`, `fit`, `scrollPos`: the primitives the frame
  is drawn with (an edge with texts set into it, a line between the frame's
  sides, the position a scrolled viewport reports on an edge). `fitLines` is
  content as exactly so many lines of a width, and `popupView` is the
  `tea.View` every tool returns: the alt screen and, while the mouse is on,
  cell-motion mouse reports. The same file in every tool of the family.
- `homepath.go`: `tildePath`, `homeDir`, `homeRel`: a path with the home
  directory abbreviated to `~`. The same file in every tool of the family that
  shows paths.
- `rank.go`: `rank`: with a query the list is a search result, best score
  first; in a grouped list the groups go by their best item and keep their
  items together, and equal scores keep the list's own order. The same file in
  every tool of the family that ranks its matches.
- `herdrbin.go`: `herdrBin`: where the herdr executable is (`HERDR_BIN_PATH`,
  which the server hands to plugin commands, else `herdr` on `PATH`). The same
  file in every tool of the family that talks to herdr.
- `herdrcli.go`: `herdrRun`, `herdrAct`, `herdrDo`, `herdrError`: running the herdr CLI. A
  read (`herdrRun`) gets 5 seconds and a command that changes something
  (`herdrAct`, `herdrDo`) 30, so a server that does not answer is an error, never a hang,
  and a failure is said the way herdr said it (the message of its JSON error
  object). The same file in every tool of the family that runs herdr.
- `panecwd.go`: `paneDirs`, `paneCwd`, `enterPaneCwd`: which directory a popup
  was opened from. herdr starts a plugin pane in the plugin's own directory
  and hands over `focused_pane_cwd` and `workspace_cwd` in
  `HERDR_PLUGIN_CONTEXT_JSON`; a plain run uses the working directory. The
  same file in every tool of the family that needs it.
- `pathcells.go`: `pathCells`, `pathTail`, `tailCut`: a path cut to a width
  by its head, its prefix dimmed, its matches marked. The same file in every
  tool that lists paths.
- `opener.go`: `openerArgv`: the command `<TOOL>_OPENER` names, as words, or
  nothing when the variable is unset and the tool's own default applies. The
  value is a command line, not a path: `code -n` and a wrapper with flags both
  work, a path with spaces does not. The same file in every tool of the family
  that opens something.
- `jsonfile.go`: `readJSONFile`, `writeJSONFile`, `writeFileAtomic`: a JSON
  cache in the state dir. A file that is missing or does not parse reads as
  nothing, and a write goes through a temporary file and a rename, so a popup
  closed mid-write, or two of them writing at once, never leave half a file
  for the next run. The same file in every tool of the family that keeps one.
- `frame.go`: the single-frame layout the pickers share: `frameHead`,
  `splitMain` (list and preview) and the section rows (`mainY`, `listY`,
  `frameRows`), drawn with the
  primitives of `border.go`. Copied, not imported: the same file ships in
  asgoto, asgotopr, asgotoissues, asgotonotes and asgotochanged (all under
  github.com/asumaran), and there is no shared library. A pull request only
  needs to change it here; the maintainer ports the change to the other
  copies.
- `split.go`: the divider between the list and the preview: `loadSplit`,
  `saveSplit`, `stepSplit`, `splitWidths`, `moveSplit` (one step, remembered)
  and `sizePanes` (the list and the preview get their share of the main
  section). Copied, not imported, like `frame.go`: the same file ships in
  asgotopr, asgotoissues, asgotonotes and asgotochanged.
- `ui.go`: the bubbletea model/Update/View, toggles, mouse, styles.
- `preview.go`: session preview as a `tea.Cmd` (tail of the transcript,
  prompts and replies only; for a content search hit, `renderAnchored`: the
  turns around the block that matched, the block itself painted from the
  index), render cache, and the instant header
  (`previewHeader`: title, directory, branch and id, live pane) that stays
  fixed above the conversation with one blank line under it.
- `scripts/pty-check.py`: end-to-end TUI driver (see Testing).

## Build & run

```bash
go build -o asgotosession .    # plugin runs ./asgotosession from the repo root
./asgotosession -dump          # sessions as the popup would list them, no TTY
./asgotosession -dump -all     # include sessions whose directory is gone
./asgotosession -dump -query x # matches with scores
./asgotosession -dump -grep x  # content matches: kind of turn and excerpt; the first line times build, load, search and excerpts
./asgotosession -index         # build the conversation index and exit (1 if any transcript or account failed)
go vet ./... && go test ./...
scripts/pty-check.py ./asgotosession   # end-to-end TUI check on a pty (python3 + pyte)
herdr plugin link "$PWD"   # link does NOT run [[build]]; go build yourself
```

Keybinding (user config): `prefix+y` / `ctrl+alt+h` → `plugin_action`
`asumaran.asgotosession.open` → `scripts/open-pane.sh` → `herdr plugin pane open`.

## Behaviour / decisions

- **Layout**: one rounded frame of sections split by shared edges, the layout
  asgitlog introduced and every picker of the family follows (`frame.go`, the
  same file in each repo): the filter input (the border over it carries, in brackets, what the list is
  narrowed or widened to, like asgitlog's scope), the main section (list and
  preview split by a divider; its bottom edge carries the matches/total
  counter under the list and, while the preview overflows, its scroll position
  on the right), and the foot. The foot carries the context, the one thing
  the rest of the screen cannot say (here the directory the popup was opened
  from, `paneCwd`, kept in `hereDir`; a long one loses its head), and the
  panel's key at its right end; the actions are in the panel. When herdr gave
  no directory the foot is the help. The list starts on screen row `listY`,
  one cell in from the left side, which is what the click-to-row math uses.
  Errors and notices take the context's place.
- **Moving through the list** is the same in every tool of the family and
  comes from `listnav.go` (the same file in each repo): arrows or
  `ctrl+p`/`ctrl+n` a row, `pgup`/`pgdn` a page, `alt+↑`/`alt+↓` or
  `home`/`end` the ends. `home`/`end` are taken from the filter input's caret
  on purpose (`←`/`→` and `ctrl+e` still move it). The preview scrolls with
  `shift+↑`/`shift+↓` only. The keys are listed in the panel.
- **The filter input** comes from `prompt.go` (the same file in every tool of
  the family). Inside herdr's popup the prompt is the arrow alone, because the
  pane's title (`[[panes]] title` in the manifest, the tool's name) already
  says which tool it is, and a placeholder says what the filter searches. Run
  on its own the prompt carries the tool's name. A build that is not a release
  says `(dev)` on the edge over the input, never inside the
  prompt.
  herdr sets `HERDR_PLUGIN_ENTRYPOINT_ID` for a plugin pane; that is how the
  two cases are told apart.
  Whatever reaches the input goes through `toInput`: a key, a paste from the
  terminal (`tea.PasteMsg`) and the input's own `ctrl+v` filter the list the
  same way (`typeInto`), and a message that leaves the query alone (a caret
  move, the blink) never moves the cursor. A paste under the open panel is
  dropped. A query made only of spaces, or a bare `~` or `'`, is not a query
  (`hasTerms`): it does not filter, rank or move the cursor.
- **Help and options**: the line at the foot shows the context (the
  directory) and, at its right end, the panel's key alone (`helpfoot.go`);
  the tool's own actions are in the panel. `f1` opens the panel (`panel.go`, the same file in
  every tool of the family): the options on top, to change with `←`/`→` or
  `space`, and every key in columns under them, laid out by bubbles' `help`
  from `FullHelp()`. The panel is spliced over the middle of the frame, which
  keeps its size; while it is open it takes every key and the mouse, and `esc`
  closes it before it does anything else. `?` is not a help key: the filter
  has the focus, so it is text. `ShortHelp()` still lists the tool's own
  actions, the panel's key and the quit keys: the foot takes the panel's key
  from it, and shows it whole when there is no directory. A
  message takes the context's place (`footLine`): a flash for a moment (a
  confirmation in green, a key that could do nothing in the error color),
  else an error or a notice in the error color.
  This tool's options are the scope `ctrl+a` walks and what the query
  searches (`Search: titles | conversations`, `ctrl+f`): `options()` lists them as things stand and
  `setOption` is the one place that changes a setting, for the panel and for
  the keys that kept a shortcut. A setting that is chosen once has no key of
  its own; the panel is where it lives.
- **Filter matches** look the same in every tool of the family and come from
  one place, `highlight.go` (the same file in each repo; it also owns `stSel`
  and `stMatch`): a match is the match color plus an underline on top of the
  style the text already has, and the selected row shows them too. That row
  is never one big `stSel.Render` around styled text, because the reset that
  ends a match would cut the background: every piece is rendered over `stSel`
  (`highlight(s, idx, stSel)`) and `selPad` fills the rest. Do not write a
  local highlighter.
- **Resizable list**: `shift+←/→` move the divider in 5% steps, as in
  asgitlog. The setting is the PREVIEW's share of the width, clamped to
  30-85 and saved as `split-columns` in the state dir; the default is 75
  (list 25%, preview 75%), the same in every picker of the family. Rows
  must degrade for a narrow list instead of truncating their last columns.
  A list too narrow for a readable title (under 24 cells) drops the directory
  column, which the preview shows anyway (`sessionLine`).
- **Scanning matches raw bytes**, decoding only title lines, the first cwd
  line and candidate prompt lines. Transcripts run to tens of megabytes and
  almost every line is a message body; decoding them all is what made the bash
  version need `rg`. A key inside a message body is escaped (`\"cwd\":`), so
  the raw match only ever hits real keys. A cwd value already seen is known
  by its raw, still-encoded spelling, so a line that repeats it is not
  decoded; the decoded dirs are deduplicated apart. Any line may carry a cwd
  (title lines too); `api-request*` and `data-flow-records` lines are skipped
  whole, for cost.
- **Disk cache**: `sessions-v2.json` in `HERDR_PLUGIN_STATE_DIR` (standalone:
  `~/.local/state/herdr/plugins/asumaran.asgotosession`), one file for every
  account, keyed by transcript path and valid while mtime and size match.
  With `CLAUDE_PROJECTS_DIR` it is `sessions-v2-<short hash of the dir>.json`,
  so an override never replaces the cache of the accounts (a relative
  override is made absolute first). The v1
  `sessions.json` (no `dirs`) is left alone: an older binary still reads it.
  Entries of deleted transcripts are dropped on the next save, but an
  account that fails to list keeps its cached entries in what is saved.
  It is read and written through the shared `jsonfile.go`.
  Whether the directory still exists is NOT cached: it is checked every run.
- **A query makes the list a search result**: rows are ranked, best match
  first, and the cursor sits on the first one (`rank` in `rank.go`, the same
  file in every picker of the family). Equal scores keep the list's own
  order, newest first, which is also the order without a query. A score says how
  good the match is and nothing about the length of the text (`match.go`).
  It matches the title column, the `~`
  path and a hidden corpus (branch, id, account and the session's other
  `dirs` as `~` paths). Matched indexes from `sahilm/fuzzy`
  are BYTE offsets. With an empty query the cursor stays on the row it was on
  (`refilter`).
- **Settings**: the scope is one file in the state dir (`scope`;
  `setting.go`, the same file in every tool of the family that remembers an
  option), next to the divider's `split-columns`.
- **Modes**: `ctrl+a`, the family's "list more" key, walks the scopes
  (`nextScope`): the sessions that worked in the directory the popup was
  opened from (`-here`; any of their `dirs` inside one of the `hereRoots`:
  the directory and, at the root of a main checkout (its git dir is the
  common one), its live worktrees (not those git marks prunable), with
  `+worktrees` on the border; inside a worktree only that worktree; git runs
  once, when the scope is first used, never per key),
  everywhere, everywhere plus the sessions whose directory is gone (`-all`),
  and around again. `tab` is left for marking rows, as in asgotonotes. In a
  plugin pane that directory is `focused_pane_cwd` from
  `HERDR_PLUGIN_CONTEXT_JSON` (herdr starts plugin panes in the plugin's own
  directory); in a plain run it is the cwd. Without one the cycle leaves
  that step out. The scope is remembered (setting `scope`); `-here` and
  `-all` go before it. The toggle's help text names the scope it moves to next.
  "This dir" narrows the list, never a search: with a query (titles or
  content, `hasQuery`) it runs over every session whose directory exists
  (`searchedSessions`, what `model.searched` and `-dump -query` use) and
  `hereFirst` puts this directory's sessions on top, each part in its own
  order; the border says `[in <dir> first]` and the counter's total is what
  was searched. `-dump -grep -here` still searches only that scope.
- **Content search** (`ctrl+f`, `-grep`; `convindex.go`): a mode of its
  own, not merged into the fuzzy filter, and not remembered between
  openings. Terms are exact, case-insensitive substrings; every one must
  appear in the session, and a double-quoted phrase within one block. With
  no terms (`contentTerms`, read through `hasQuery`) the list is the plain
  one and never says `No matches`. The border over the input
  adds `[content]` and the placeholder says what is searched.
  - The index is built lazily: the first time the mode is used (or `-grep`,
    `-index`), never when the popup opens. One file per transcript in
    `<state dir>/index/<hash of the full transcript path>.idx`: a header
    (`v1`, mtime, size, source path; see validity below) and one record
    per block: line offset, block ordinal, kind (`u` typed by the user, `a`
    the assistant's text, `t` a tool block's URLs, ticket keys and PR numbers,
    never its body) and the text on one line. Search reads only the text
    field, flattened (every run of whitespace is one space, so a phrase
    matches across a line break; a tool block's tokens are walked in key
    order). A build reads the transcript up to the size it had when it was
    opened and checks it again right before publishing through
    `writeIndexFile`, which reports its errors (not `writeFileAtomic`): the
    same file (`os.SameFile`) and no shorter, else it is read again.
  - Validity is one rule, `indexUsable`, for the build and the load: an
    index answers for its transcript when its header is the transcript as
    it is now (same mtime and size), or when it covers at least what this
    run's build accepted for it (`buildIndex` returns that header per
    transcript) and no more than the transcript holds now (a session that
    kept writing). A builder that finds an index in place usable against
    its own (another builder read more) keeps it and drops its own. The
    load reads only usable indexes: a transcript whose rebuild failed has no
    accepted header, so an index left over from before it changed is never
    searched; such sessions are counted (`convIndex.missing`) and said at
    the foot and by `-dump -grep` (exit 1).
  - The popup builds in a goroutine that reports through a channel; each
    progress message re-dispatches the command that waits for the next.
    The progress goes in the foot's context slot (`indexing 312/920…`), not
    in `notice`. Then the index text of every session is loaded in memory,
    case-folded, once per use of the mode, and searched there in a `tea.Cmd`
    after a 150 ms pause in typing. A result is taken only while its query,
    scope and index load (`searchKey`) are still the current ones; until
    then the previous rows stay (a scope change drops them and what they
    were for, whatever the query, so a scope that comes back around still
    searches) and `enter` and
    `ctrl+y` do nothing. What counts as a term is `contentTerms` (a bare `"`
    is none; `~` is one).
  - Results are only sessions the list contains, newest first. The anchor
    is the block with most terms, the latest on a tie; the preview reads at
    most 1 MB on each side of its line (straight from its offset when a
    huge line comes before; forward it stops at the budget, and a line that
    does not fit is not read, so the turns after it are cut), returns a
    read error to show it through `errorBlock`, shows up to 20 turns on
    each side, paints the
    anchor from the index text (a `t` block as a dimmed `tool:` line, a
    long turn clipped around the match, the ordinal picking one of two
    blocks in a line), marks the terms with `highlight` (found in the text
    before the wrap, so a split phrase or URL stays marked on both lines,
    and never in the `❯ `/`tool: ` prefix), and opens with the line of the
    first match at the top (`rendered.anchor`, also from the render cache).
  - `-dump -grep` with a query without terms (a bare `"`) is a usage error
    (exit 2); its first line times the build, the load, the search and the
    excerpts apart.
  - The index keeps conversation text after a transcript is deleted, until
    a build that may prune: only after every default projects dir was listed
    without error (never with `CLAUDE_PROJECTS_DIR`; `-dump -grep -here`,
    which builds only that scope, does not prune either), and only files
    whose transcript is neither listed nor on disk, plus temporary files a
    killed build left over an hour ago. A transcript that grew while it was
    indexed is published as the prefix that was read (transcripts only
    grow), under that size's header, so the next build catches up; only one
    that got shorter is retried and then reported.
- **Keys vs. filter**: every printable key filters, so `q` quits only while
  the filter is empty. `ctrl+a` and `ctrl+f` are intercepted before the
  textinput (which would treat them as line-start and caret-forward).
- **Copy**: `ctrl+y` copies the id of the session under the cursor (what
  `claude --resume` takes) with `copyCmd` (`clipboard.go`) and the foot
  flashes `copied <id>` in green, or `nothing to copy` and `copy failed: ...`
  in the error color (`flash.go`, shown before the notice); both files are
  the same in every tool of the family. `ASGOTOSESSION_CLIPBOARD` replaces
  the clipboard command, which is how the tests and the pty check log it.
- **Paths** that do not fit lose their head, not their tail (`pathCells`), so
  the worktree name is always visible.
- **Accounts when resuming** (`envMode`): an account with a config dir of
  its own always resumes with `CLAUDE_CONFIG_DIR=<dir> claude --resume <id>`,
  even as the only account (without it claude would open `~/.claude`).
  Personal (`configDir` empty) gets `(unset CLAUDE_CONFIG_DIR; claude --resume
  <id>)` when other accounts exist (`session.pin`), and the plain command when
  it is alone; `CLAUDE_PROJECTS_DIR` is plain too (`resumeLine`). Never
  `CLAUDE_CONFIG_DIR=$HOME/.claude`, which is a new, unconfigured account.
  Outside herdr (`execPlan`) the plain command is exec'd directly; otherwise
  the default launcher execs `$SHELL -ic '<that line>'`, so the user's
  `claude()` function applies, and an opener, or no `$SHELL`, is exec'd
  directly with the variable set or removed. Every word is quoted for the
  shell (`shellQuote`). herdr knows a live session by id only: with the same
  id in two accounts (`session.dupID`) the first listed takes the pane
  (`markLive`), and only the row that carries it (`s.pane`) is focused there;
  any other row runs its own command (`resumeInHerdr`).
- **Resuming** happens after the TUI quits (quitting closes the popup and
  anything printed after that is lost). Order in `openInHerdr`, on a fresh
  `pane list`: the pane the chosen row is live in (`s.pane`) if it still
  runs that session (`agent_session.value`), or, for an id unique in the
  list, any pane running it now → idle shell in the directory's
  space (`foreground_process_group_id == shell_pid`) → new tab in that space →
  new space. The space is found by `worktree.checkout_path`, else by any pane
  sitting in that directory. The new space (`openSpace`): a directory inside
  a git checkout (`gitCheckout`, one git call with `gitTimeout`, against the
  session's cwd) opens with `worktree open --cwd <main checkout root> --path
  <checkout top> --focus`, so herdr files a linked worktree under its repo
  (herdr refuses a linked worktree as `--cwd`; the main checkout is the
  directory holding the common git dir). The reply's `root_pane` runs the
  command when the cwd is the checkout's top and the workspace is new;
  otherwise (a subdirectory, or `already_open`) a `claude` tab with `--cwd
  <cwd>` in the reply's `workspace`. Not a checkout, or `worktree open`
  failing: `workspace create --cwd <cwd>`; once `worktree open` succeeded
  nothing falls back (it would make a second space). A missing directory never quits: the popup stays
  open with a notice at the foot, in the error color, until the next key
  (`footLine`).
- **Errors**: transcripts that cannot be listed are reported in the list in
  the error color (`loadErr` through the shared `emptyList`), as in every
  tool of the family; the popup still opens. An account without `projects/`
  is no error; one that cannot be read is, and the other accounts still list
  (the error then shows at the foot). "no transcripts" means no account has
  a `projects/` dir.
- **Empty "this dir"**: the list says `No sessions here` (short enough for
  the default split, since `emptyList` cuts one line to the width) and, on a
  second line, the key that widens the scope, only without a load error or a
  query.
- **Agent focus is detached**: herdr needs a moment to recognize claude in the
  pane, and polling for it in-process would leave an empty popup on screen.
  `detachAgentFocus` re-runs the binary with `-await-focus <pane>` in its own
  session (`Setsid`) and returns.
- **Outside herdr** (`HERDR_ENV` != 1) the process `chdir`s and `exec`s
  `claude --resume <id>`; `ASGOTOSESSION_OPENER` replaces the command words
  (`opener.go`).
- **Preview** reads at most the last 2 MB, keeps the last 40 turns clipped to
  1200 runes each, skips tool calls, tool results, tagged harness entries and
  sidechains, and lands scrolled to the bottom (a content search hit lands
  on its anchor, see Content search). Cached per (file, width, mtime), plus
  query and anchor for a hit. A transcript that cannot be read shows the error through the
  shared `errorBlock` (`text.go`). There is no markdown rendering, so the
  program never needs the terminal background color.
- **Mouse**: the wheel follows the pointer, as in asgitlog: over the list
  (`overList`) it moves the cursor through the same code as the arrow keys,
  anywhere else it scrolls the preview. A left click on a list row moves the
  cursor and never resumes anything.
- **Alt screen and mouse mode** are declared per frame in `View()`; there is
  no `tea.WithAltScreen` program option in v2.

## Testing

Unit tests cover the pure logic with fixtures: transcript scanning, the disk
cache, the accounts, the list modes (`hereRoots` against a real git repo in
a temp dir), filtering, the four ways of resuming (through a fake `runner`; a new space for a git worktree against real repos in a temp dir),
the account contract of the resume command, preview rendering and key
handling, and content search: what is indexed, invalidation, failed and
concurrent writes, pruning, the query semantics, stale results, and the
preview anchored on a hit (`convindex_test.go`, `content_test.go`).

For end-to-end verification without a TTY, `scripts/pty-check.py
./asgotosession` (python3 + `pyte`) spawns the binary on a pty, answers the
terminal queries, replays keystrokes and asserts on pyte-rendered frames. It
runs in a throwaway sandbox (fake `HOME`, synthetic transcripts via
`CLAUDE_PROJECTS_DIR`, or two accounts under the fake `HOME` for the account
runs, which assert the account prefix of the resume command, and transcripts in the
real shape, `parentUuid` first, for the content search runs, which assert the
`-dump -grep` rows, the kind and excerpt, the row found in the popup, the
preview on the hit and not at the end, and the underlined term; logging stubs as `ASGOTOSESSION_OPENER`,
`HERDR_BIN_PATH` and `ASGOTOSESSION_CLIPBOARD`), so it never reads the real transcripts, never talks to a
herdr server and never starts claude. Fixture transcripts must be compact
JSON, like the real ones.

## Commits & branches

- Conventional Commits: `type(scope): description` (feat, fix, chore, docs,
  style, refactor, test, perf).
- Never mention AI tooling in commits, PRs, or any repo-visible text as the
  author of changes.
- Default branch is `main`. Don't commit, tag, or push unless explicitly
  asked (releasing is an explicit, separate request).
- `HANDOFF.md` and `REPORT.md` at the root are local notes and are gitignored.

## Releasing

`scripts/release.sh <X.Y.Z>`: clean-tree + vet/build/test gate, CHANGELOG
generation from commit subjects, manifest version sync, commit + tag + GitHub
release; CI (`.github/workflows/release.yml`) attaches
the `asgotosession-<os>-<arch>` binaries (macOS and Linux, arm64 and amd64). Releasing never touches the linked plugin's
`./asgotosession`; rebuild locally to keep testing dev code.
