## v0.15.1 (2026-12-10)

* fix(resume): open a worktree with no space under its repo in herdr (890d8af)

## v0.15.0 (2026-12-10)

* fix(search): one index validity rule, bounded preview reads, scope round trips (ea42191)
* fix(search): index growing sessions, stable tokens, phrases across lines (42f6c60)
* feat(search): find a session by what was said in its conversation (9b27d98)
* fix(resume): name a non-personal account even alone and recheck liveness on enter (8553fa5)
* fix(sessions): resume the chosen row, harden accounts, cache and here roots (be43a6f)
* fix(scan): key seen cwds by their raw spelling and read cwd on every line (cd88cc3)
* fix(sessions): keep a partial load error at the foot, on one line (e356e91)
* feat(sessions): list every account, -here by every recorded dir, resume with the session's account (ce4e756)
* feat(scan): collect every top-level cwd a transcript recorded (f7de575)
* refactor(shared): move the transcript reader to sessiontitle.go (2dbf6f4)

## v0.14.0 (2026-09-24)

* feat(ui): move the context to the foot next to the panel key (6951099)

## v0.13.0 (2026-09-21)

* docs: describe the new shared files and flashes (f96e87c)
* refactor: share the herdr runner and cache write (261570b)
* docs: describe the opener, -dump and the header (0905341)
* feat(env)!: rename the opener, fix the header (5274c52)
* docs: match the docs to the shared helpers (af947e8)
* fix(ui): filter on paste, share the frame helpers (ae0bd4f)
* test(pty): cover the panel's option and the mouse (08fb4a6)
* refactor(list): word the empty list with emptyList (7148652)

## v0.12.1 (2026-09-20)

* chore(git): ignore the linux release binaries (c600f0d)
* refactor(list): keep the cursor in view with scrollTo (aa9e53d)

## v0.12.0 (2026-09-20)

* feat(ui): remember the scope between runs (aae0440)

## v0.11.0 (2026-09-20)

* feat(ui): open an options and keys panel with f1 (f66aeda)

## v0.10.0 (2026-09-20)

* feat(keys): copy the session id with ctrl+y (ff2ad58)

## v0.9.0 (2026-09-20)

* refactor(state): share one state dir with the shell (880c55f)
* feat(keys): walk the scopes with ctrl+a (4f10d34)
* feat(search): match query terms in any order (6208869)

## v0.8.0 (2026-09-19)

* feat(ui): move the counter under the list (efedb89)

## v0.7.2 (2026-09-19)

* refactor: share the home path helpers (fcca303)

## v0.7.1 (2026-09-19)

* refactor: share the last duplicated helpers (80fb595)

## v0.7.0 (2026-09-19)

* feat(ui): placeholder in the filter, name only standalone (49ec548)
* feat(ui): page the list, jump to its ends, expand the help (db48a0e)
* feat(filter): rank the rows while a query is on (9fc8090)
* refactor(ui): one highlight implementation for the family (13373f4)
* fix(filter): match the query where it occurs whole (d36084c)

## v0.6.0 (2026-09-19)

* feat(ui): mark matches like asgitlog, selected row too (0c523d3)
* feat(ui): show the list's position under the list (ab14099)
* docs(readme): redraw the mockup at the default split (1f855bd)
* ci: spend less time on CI and on releases (c9ad327)

## v0.5.0 (2026-09-19)

* feat: support linux and share the release process (898898e)

## v0.4.0 (2026-09-19)

* refactor: rename gotosession to asgotosession (50d254c)

## v0.3.0 (2026-09-19)

* feat(mouse): move the selection with the wheel over the list (ddbf22e)
* feat(ui): resize the list with shift+arrows (fb6afa9)

## v0.2.0 (2026-09-18)

* feat(ui): adopt the family's single-frame layout (bcdbda3)
* ci: run gofmt, vet and tests on push (5546975)

## v0.1.0 (2026-09-18)

* feat: add gotosession, a claude session switcher (98c56b6)

