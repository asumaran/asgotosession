# asgotosession

A [herdr](https://github.com/asumaran/herdr) plugin popup that lists your
Claude Code sessions and resumes the one you pick in the herdr space of its
directory. It also runs as a plain command in any shell, where it resumes the
session in place.

Sibling of [asgotonotes](https://github.com/asumaran/asgotonotes),
[asgotopr](https://github.com/asumaran/asgotopr) and
[asgoto](https://github.com/asumaran/asgoto): same open-pick-exit
popup, same fuzzy search.

```
╭──────────────────────────────────────────────────────────────────────────────────────────────────────────────╮
│ ❯ Search by title, directory, branch…                                                                        │
├───────────────────────────┬──────────────────────────────────────────────────────────────────────────────────┤
│▌●Checkout form valid…  17m│ ~/wt/shop/fix-checkout-form-validation                                           │
│ ●Release plan          46m│ fix/checkout-form-validation · 19/09 10:42 · 3f9c2a1e                            │
│  Remove the old fzf …   1h│                                                                                  │
│  Cache layer rewrite    4h│ ❯ now the error messages                                                         │
│                           │                                                                                  │
│                           │ Done: each field reports its own error under the input. …                        │
├───────────────── 358/358 ─┴────────────────────────────────────────────────────────────────────────── 12/12 ─┤
│ ~/wt/shop/fix-checkout-form-validation                                                          f1 options │
╰──────────────────────────────────────────────────────────────────────────────────────────────────────────────╯
```

## Requirements

Claude Code (the `claude` CLI), macOS or Linux and, for the popup, herdr >= 0.7.5.
The sessions are read from the transcripts Claude Code already keeps, for
every account on the machine: `~/.claude/projects` (when `~/.claude` exists)
and the `projects/` dir of each `~/.claude-<name>` (a `CLAUDE_CONFIG_DIR` of
its own); there is nothing to set up. `CLAUDE_PROJECTS_DIR` points it at one other directory instead.

## Install

```
herdr plugin install asumaran/asgotosession
```

The manifest's `[[build]]` runs `scripts/fetch-binary.sh`, which downloads the
release binary matching the manifest version and falls back to `go build`
(`ASGOTOSESSION_BUILD_FROM_SOURCE=1` skips the download).

Bind a key to the `open` action in `~/.config/herdr/config.toml`:

```toml
[[keys.command]]
key = ["prefix+y", "ctrl+alt+h"]
type = "plugin_action"
command = "asumaran.asgotosession.open"
description = "asgotosession (Claude session switcher)"
```

To use it outside herdr, put the binary on your `PATH`:

```
ln -s "$(herdr plugin list --json | jq -r '.result.plugins[] | select(.plugin_id == "asumaran.asgotosession") | .plugin_root')/asgotosession" ~/.local/bin/asgotosession
```

## Usage

The filter input is focused on open, so just type. A query of several words matches them in any order (`login fix` finds "fix login flow"), and a word starting with `'` must occur as typed instead of fuzzily (`'dex`). One row per session,
newest activity first: title, account (when it is not the personal one,
dimmed), directory and age (a narrow list leaves the directory, and then the
account, to the preview). The title is the one you gave
the session, otherwise the one Claude generated, otherwise the first prompt
you typed. A `●` marks the sessions that are running in some herdr pane right
now. The filter matches the title, the directory, the branch, the session
id, the account and every other directory the session worked in.

The edge under the list shows how many sessions match out of the total. The
frame's top border shows, in brackets, what the list is narrowed or widened to
(`[in ~/some/dir]`, `[in ~/some/repo +worktrees]`, `[+missing dirs]`).

Pasting into the filter (a terminal paste or `ctrl+v`) filters like typing
does. A query of spaces only, or a bare `~` or `'`, is not a query yet: the
list stays as it is and the cursor does not move.

The right side shows the session under the cursor: directory, account (when
not personal), branch, id and the end of the conversation, your prompts and Claude's replies only. It opens
scrolled to the bottom, since the last exchange is usually how you recognize a
session.

| key | action |
| --- | --- |
| `enter` | resume the session |
| `ctrl+y` | copy the session id (what `claude --resume` takes) to the clipboard; the foot confirms it |
| `ctrl+a` | list more: from the sessions that worked in the directory the popup was opened from (the `-here` start, see below) to everywhere, then also the sessions whose directory no longer exists, and around again. The scope is remembered; `-here` and `-all` go before it |
| `↑/↓`, `ctrl+p`/`ctrl+n` | move the cursor |
| PgDn/PgUp | move the cursor a page |
| `alt+↑`/`alt+↓`, Home/End | top or bottom of the list |
| `shift+↓`/`shift+↑`, mouse wheel over the preview | scroll the preview |
| mouse wheel over the list | move the cursor |
| `f1` | open the panel: the scope to change in place, and every key (`esc` closes it) |
| `shift+←`/`shift+→` | resize the list; the split is remembered (the list takes a quarter of the width by default) |
| click | select a row |
| `esc`, `ctrl+c`, `q` with an empty filter | quit |

### Where a session is resumed

Inside herdr, `enter` picks the first of these that applies:

1. The session is live in some pane: that pane takes the focus and nothing
   new is started.
2. The directory has a space and an idle shell sits in it, in that directory:
   `claude --resume <id>` runs there.
3. The directory has a space: a new tab labelled `claude` opens in it.
4. Otherwise a new space is created for the directory.

Outside herdr the process changes to the session's directory and becomes
`claude --resume <id>`.

A session resumes with its own account: the one whose directory holds its
transcript. For an account with a config dir of its own (`~/.claude-<name>`)
the command is always `CLAUDE_CONFIG_DIR=<account dir> claude --resume <id>`,
even when it is the only account on the machine. For the personal account
(`~/.claude`) it is `(unset CLAUDE_CONFIG_DIR; claude --resume <id>)` when
there are other accounts, and the plain `claude --resume <id>` when it is the
only one (never `CLAUDE_CONFIG_DIR=~/.claude`, which Claude Code treats as a
new, unconfigured account). With `CLAUDE_PROJECTS_DIR` it is the plain
command. Both forms work with a `claude` shell function and without one.
Outside herdr that line runs through `$SHELL -ic`, so such a function
applies; with `ASGOTOSESSION_OPENER`, or without `$SHELL`, the command runs
directly with the variable set or removed. The plain command runs directly.

When you press `enter`, the panes are checked again: a session that went live
while the popup was open is focused instead of started twice. herdr knows a
live session by id only, so if two accounts hold the same id, the first one
listed is the one marked live, and only that row goes to the live pane;
`enter` on the other runs its own account's command.

A session whose directory is gone cannot be resumed (Claude Code resumes from
the directory the session started in); the popup stays up and says so.

### As a command

```
asgotosession [-here] [-all] [query]
```

`-here` starts narrowed to the sessions that worked in the current directory
or below it, at any point (not only where they started); at the root of a
repository's main checkout it also takes in that repository's live worktrees,
and inside a worktree it is that worktree alone. A session whose starting
directory is gone stays hidden without `-all`. When nothing matches, the list
says so and names the key that widens it. `-all` starts with the missing
directories listed, and `query` is the initial filter.
`ASGOTOSESSION_OPENER` replaces `claude` (a command line: a wrapper, or extra
flags).

## Behavior notes

- asgotosession only reads the transcripts. What it writes is its own: its
  settings (the scope and the size of the list) and its cache.
- Transcripts that cannot be listed are reported in the list, in red; the
  popup still opens.
- A transcript is scanned once for its directories, branch, title and first
  prompt, and the result is cached per (path, mtime, size) in the plugin state
  dir. About 900 transcripts (3 GB, four accounts) list in a third of a second
  the first time and in under 20 ms after that.
- The preview reads only the last 2 MB of a transcript, off the UI loop.
- A session resumes from the first directory it recorded, the one Claude
  Code resumes from, even if it moved around later; the later ones count for
  `-here` and for the filter.
- After starting `claude` in a pane, a detached helper waits for herdr to
  recognize the agent and focuses it, so the popup closes right away.

## Development

```bash
go build -o asgotosession .   # local build (plugin runs ./asgotosession from the repo root)
./asgotosession -dump         # print the sessions as the popup would list them, with their account (no TTY)
./asgotosession -dump -all    # include the ones whose directory is gone
./asgotosession -dump -query eshop   # matches with their scores
./asgotosession -version      # print the embedded version
go vet ./... && go test ./...
scripts/pty-check.py ./asgotosession   # end-to-end TUI check on a pty (python3 + pyte)
herdr plugin link "$PWD"   # register the working copy (no build step)
```

`-dump` lists what the popup would: `-here` or `-all` when given, else the
scope left chosen last time. The first line counts the accounts and says the
scope (`transcripts: 4 accounts (personal, able, mas, syft), … (scope: everywhere)`).

Runtime state (the cache `sessions-v2.json`, the settings `scope` and
`split-columns`) lives in `HERDR_PLUGIN_STATE_DIR`; standalone runs use the
same directory (`~/.local/state/herdr/plugins/asumaran.asgotosession/`).

`CLAUDE_PROJECTS_DIR` points at another transcripts directory (one account,
cached in a file of its own, `sessions-v2-<hash>.json`) and
`ASGOTOSESSION_OPENER` replaces `claude`. `ASGOTOSESSION_CLIPBOARD` replaces the
clipboard command `ctrl+y` feeds the session id to (`pbcopy` on macOS, else
`wl-copy`, `xclip` or `xsel`); the pty check points it at a logging stub.
`ASGOTOSESSION_POPUP_WIDTH` / `ASGOTOSESSION_POPUP_HEIGHT` override the popup
size from the manifest.

## Releasing

`scripts/release.sh <X.Y.Z>` gates on a clean tree + green vet/build/test,
generates the CHANGELOG entry from commit subjects, syncs the manifest
version, commits, tags and publishes the GitHub release; CI then attaches
the `asgotosession-<os>-<arch>` binaries (macOS and Linux, arm64 and amd64), the assets `fetch-binary.sh` downloads on installs.
