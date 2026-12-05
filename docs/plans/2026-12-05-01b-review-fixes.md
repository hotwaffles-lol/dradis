# Chunk 1b: Review fixes

A hardening chunk between chunks 1 and 2, from the post-merge code review on 2026-12-05.

## Goal

The chunk 1 foundations meet common Go practice before more is built on them: a panicking
handler gives a logged 500 instead of a dropped connection; the database has a single-writer
pool and a separate read pool; `dradis serve` start-up and shutdown are tested; the root
package that embeds templates and static files no longer shares the name `web` with
`internal/web`; CI runs `staticcheck`, `govulncheck`, a `go.mod` tidiness check and a
cgo-free build; Dependabot keeps Go modules and pinned actions current; and the items
carried over from chunk 1's review are done.

## Non-goals

- No new queries or tables. The read pool exists but nothing reads from it until chunk 3.
- No `golangci-lint`: `staticcheck` alone covers the bug-finding checks with one tool.

## Approach

- **Tooling lives in its own module, `tools/go.mod`**, run with
  `go tool -modfile=tools/go.mod <tool>` (Go 1.24+ `tool` directive). Putting the tools in the
  main `go.mod` would mix their dependencies into DRADIS's module graph, and Go's version
  selection could then upgrade a library the binary links (e.g. `golang.org/x/sys`) just
  because a linter wants a newer one. Tools: `honnef.co/go/tools/cmd/staticcheck`,
  `golang.org/x/vuln/cmd/govulncheck`. Neither is linked into the binary.
- **`make check`** gains `staticcheck` and a `go mod tidy -diff` check. `govulncheck` needs
  the network (it downloads the vulnerability database), so it's a separate `make vuln`,
  run by CI, not part of the offline `make check`. CI also builds with `CGO_ENABLED=0`,
  because `-race` needs cgo and so never proves the cgo-free build.
- **Dependabot**, weekly: `gomod` for `/` and `/tools`, and `github-actions` (bumps the
  pinned SHAs).
- **Rename** root `web/` to `assets/` (`package assets`); `internal/web` keeps its name.
- **Panic recovery middleware** inside the request logger, so the request log line records
  the 500 and the matched route. It logs a fixed message (the panic value can contain request
  data, hard rule 4) and re-panics `http.ErrAbortHandler`, which handlers use on purpose to
  abort a response. If the handler already started writing, it can't send a 500; it lets
  net/http abort the connection instead of appending an error to half a page.
- **Store: two `*sql.DB` pools on one file.**
  - Writer: `SetMaxOpenConns(1)`, `_txlock=immediate`. Writes queue in Go rather than
    spinning on `busy_timeout`.
  - Reader: a few connections, `_pragma=query_only(1)` so a write through it fails loudly,
    and deferred transactions so reads never take the write lock. Opened after the writer has
    set WAL mode (persistent in the file).
  - Both: `synchronous(NORMAL)`, `foreign_keys(1)`, `busy_timeout(5000)`. With WAL, NORMAL
    never corrupts the database; a power cut or OS crash can lose the last few commits, an app
    crash loses nothing. SQLite's recommendation for WAL.
  - `Migrate` uses the writer; `Ping` checks both; `Close` closes both (`errors.Join`).
- **`serve` becomes testable**: config comes in through the lookup func and the listener is
  created by the caller, so a test can listen on port 0, make a request, cancel, and check a
  clean exit. Handler contexts derive from a base context (`http.Server.BaseContext`) that is
  cancelled if graceful shutdown times out, so a handler still running then sees
  cancellation instead of a closed database.
- **Carried-over items from chunk 1's review** (`docs/plans/README.md`) are folded in as
  task 7. Over-limit chunked bodies: `http.MaxBytesReader` can only ask net/http to close the
  connection when it is given net/http's own `ResponseWriter` (the hook is an unexported
  method, so the logging wrapper can't forward it). So the body is wrapped by a thin
  outermost handler, before the request logger, and the declared `Content-Length` 413 check
  stays where it is.
- **`Config.BaseURL` by value** (`url.URL`), so copies of `Config` can't share and mutate one
  URL.

## Tasks

- [x] 1. Tooling: `tools/go.mod`; `Makefile` targets `lint`, `tidy-check`, `vuln`,
      `build-nocgo`, with `lint` and `tidy-check` in `check`; CI runs `make check`,
      `make vuln` and `make build-nocgo`; `.github/dependabot.yml`; fix whatever
      `staticcheck` reports — `tools/`, `Makefile`, `.github/`, `docs/design.md` (approved
      dev tools), `AGENTS.md` and `README.md` (commands)  (standard)
      Verify: `make check`, `make vuln`, `make build-nocgo` pass; `go.mod` unchanged; a
      deliberate staticcheck violation (unused variable in a test) and an untidy `go.mod`
      each make `make check` fail. If staticcheck reports more than a handful of findings,
      stop and report before fixing.
      Decided during the task: staticcheck v0.8.2 and govulncheck v1.10.0 found nothing.
      The tools want `golang.org/x/sys` v0.50.0 while DRADIS uses v0.49.0, which is exactly
      the drift the separate module prevents. `tidy-check` checks both modules; CI's Go cache
      keys on both `go.sum` files. Both deliberate breaks failed `make check` as expected.
- [x] 2. Rename root `web/` to `assets/` — `assets/`, `internal/web/server.go`,
      `docs/design.md`, `internal/web/AGENTS.md`  (simple)
      Verify: `make check`; `grep` finds no stale `web/templates`, `web/static` or
      `dradis/web"` outside the chunk 1 plan (a historical record, left as written).
      Decided during the task: `docs/design.md`'s layout also lists `tools/`. The policy
      test walks the whole repo, so it needed no change; its no-files guard still passes.
- [x] 3. Panic recovery middleware — `internal/web/middleware.go`,
      `internal/web/middleware_test.go`, `internal/web/server.go` (order),
      `internal/web/canary_test.go`, `internal/web/AGENTS.md`  (standard)
      Verify: tests: a panicking route gives 500 with security headers; the request log
      line is at ERROR with the route; the panic value never appears in logs (canary);
      `http.ErrAbortHandler` is re-panicked; a panic after the body started writing doesn't
      append a 500. Breaks: removing the middleware, logging the panic value.
      Decided during the task: the middleware chain moved to `Server.middleware` so a test
      can run a panicking route through the full stack. On a recovered panic every header the
      handler set is cleared (a half-built response might have set a cookie) and the
      security headers re-applied. The log includes the stack trace (function names and
      argument words, not string contents; the canary test panics with the canary to check)
      and `response_started`. Five breaks, one at a time, each caught. The code was written
      just before its tests rather than after; the breaks confirm the tests bite.
- [x] 4. Store read/write pools and `synchronous(NORMAL)` — `internal/store/store.go`,
      `internal/store/store_test.go`, `internal/store/migrate.go`,
      `internal/store/AGENTS.md`, `docs/design.md`  (complex)
      Verify: tests: every connection in each pool has the expected pragmas (WAL,
      foreign keys, busy timeout, synchronous=1, query_only on readers only); writer
      `MaxOpenConnections` is 1; an INSERT through the reader fails; a read transaction
      doesn't block a concurrent write; `Ping` fails if either pool is closed; a failed
      ping during `Open` closes the pool and reports both errors. Existing migration tests
      pass unchanged.
      Decided during the task: 4 read connections (`maxReadConns`), idle connections kept
      open in both pools. The immediate-lock test now uses a separate pool as the "other
      process", since the write pool's one connection is held by the transaction. Instead of
      provoking a failed ping, a test opens a corrupt database file and expects an error.
      Six breaks, one at a time, each caught. `internal/store/AGENTS.md` records the
      single-connection deadlock rule (never use `s.write` inside a transaction on it).
- [x] 5. Testable `serve` with shutdown cancellation — `cmd/dradis/main.go`,
      `cmd/dradis/main_test.go`, `internal/web/limits.go`  (standard)
      Verify: test: listen on `127.0.0.1:0`, `GET /healthz` with the base URL's Host gives
      200, cancel the context, `serve` returns nil and logs "stopped". Test: a handler
      blocked on its request context is cancelled when the shutdown timeout (shortened for
      the test) expires. Manual: `go run ./cmd/dradis serve`, Ctrl-C exits 0.
      Decided during the task: `run` loads config and listens; `serve` takes the config and
      listener; the HTTP lifecycle is split into `serveHTTP` so the cancellation test can use
      a blocking handler. A failed `config.Load` now logs "invalid configuration" rather than
      "dradis stopped with an error". The cancellation test POSTs an unread body, because
      for a plain GET, closing the connection alone would cancel the context and the test
      couldn't tell whether `BaseContext` works. Four breaks, each caught. Manual run:
      `/healthz` 200, SIGINT logs "stopped", a port clash exits 1 with "can't listen".
- [x] 6. Small fixes: `Config.BaseURL` by value; handle the ignored `w.Write` and
      `file.Close` errors in `internal/web/server.go`; `TestWarnIfDataDirOpen` uses
      `t.Run` — `internal/config/`, `internal/web/`, `cmd/dradis/`  (simple)
      Verify: `make check`; `grep` for `_ = ` and bare `.Close()` calls in non-test code
      finds none unhandled.
      Decided during the task: `HostCheck` takes a `url.URL` value too. Left as is: `defer
      rows.Close()` in `migrate.go` (the idiomatic form; `rows.Err()` is checked, which
      reports what Close would) and `fmt.Fprintln` of the usage line.

- [x] 7. Carried over from chunk 1's review — `internal/config/`, `cmd/dradis/main.go`,
      `internal/web/limits.go`, `internal/web/server.go`, `internal/store/store_test.go`,
      `internal/id/id.go`, `docs/plans/README.md`  (standard)
      - Warn at startup when the base URL is loopback and its port differs from
        `DRADIS_LISTEN`'s port. Verify: config tests for match, mismatch, default ports, and
        non-loopback base URLs (no warning: a proxy may sit in front).
      - A second Ctrl-C force-quits: `stop()` once the first signal arrives. Verify: manual,
        start a slow shutdown and press Ctrl-C twice; process exits.
      - Over-limit chunked bodies close the connection. Verify: test with a real
        `httptest.Server` sends a chunked body over 1 MiB to a handler that reads it; the
        response has `Connection: close`. Break: wrap the logging middleware's writer again.
      - Store test opens a data dir whose path has a space, `%`, `?` and `#`.
      - `internal/id` builds its validation pattern from `randomLen`.
      Verify (all): `make check`; carried-over list in `docs/plans/README.md` emptied.
      Decided during the task: the body limit is now two middlewares, `CapBody` (outermost,
      the reader cap) and `RejectLargeBody` (inside, the declared-length 413). Found on the
      way: the comment saying a route can raise the cap with its own `MaxBytesReader` was
      already wrong (it would only wrap the capped body); corrected, and chunk 6 will need a
      per-route exception. Second signal: checked by hand with SIGTERM (a connection with
      half a request line holds shutdown open; one signal waits ~5 s and exits 0, two exit
      143 at once). SIGINT couldn't be checked this way because background jobs in a
      non-interactive shell start with SIGINT ignored, and `stop()` restores that. The
      path test first passed with the escaping removed, because `Open` creates the file
      itself; it now asks SQLite (`PRAGMA database_list`) which file each pool opened, and
      the break is caught. Breaks for the warning, `CapBody` placement and `randomLen`
      were each caught.

## Risks

- **`go tool -modfile` behaves differently than expected** (e.g. needs the tools module to
  require DRADIS, or CI caching misses it). Warning sign: task 1's commands fail. Fallback:
  pin exact versions with `go run pkg@vX.Y.Z` in the Makefile, recorded as a decision.
- **Two pools on one file surprise later code**, e.g. a write in a read helper. The reader's
  `query_only` makes that fail loudly in tests rather than silently.
- **Read-after-write visibility.** A read on the reader pool after a committed write sees it
  (WAL readers see all commits made before they start), but not a write still inside an
  open transaction. Chunk 3 code that reads its own uncommitted writes must use the
  transaction, not the reader. Recorded in `internal/store/AGENTS.md`.

## Decisions

Agreed with the maintainer on 2026-12-05:

- Separate chunk (this one) on branch `chunk-1b-review-fixes`, merged before chunk 2.
- Split read/write pools now, rather than deferring to chunk 3.
- `synchronous(NORMAL)`.
- Rename root `web/` to `assets/`.
- Adding `staticcheck` and `govulncheck` as dev tools (approved by "address all of these").
- Run every task straight through and report once at the end (one commit per task still).
- Fold all five carried-over chunk 1 items in (task 7).

## Open questions

None.

## Outcome (2026-12-05)

Done: all seven tasks checked; goal met. `make check`, `make build-nocgo` and `make vuln` pass
locally. CI still hasn't run (the repo isn't on GitHub yet).

- **Grew beyond the original plan:** the five chunk 1 carry-overs (task 7, agreed at plan
  approval); the body limit split into `CapBody` and `RejectLargeBody`; `serveHTTP` split out
  of `serve`.
- **Code review** found nothing blocking. Fixed:
  - The port-mismatch warning fired wrongly behind Docker port mapping and for https base
    URLs (which always mean a proxy). It now warns only when DRADIS listens on loopback and
    the base URL is plain http on loopback, and the message no longer claims certainty.
  - A handler that flushed and then panicked got "Internal server error" appended to a 200:
    `http.ResponseController` flushed past the start tracker via `Unwrap`. The tracker now
    implements `FlushError`.
  - `debug.Stack()` in the panic log printed argument words, and numeric arguments passed on
    the stack appear there as real values (hard rule 4). The log now has function names and
    file:line only; a test panics through a function taking an array and was confirmed to
    fail with `debug.Stack()` restored. (Register arguments print as stale `0x...?` words,
    so the first version of that test proved nothing; caught by its break.)
  - Recorded for later in `docs/plans/README.md`: no request log line on aborted
    connections, `/healthz` waiting behind a long write, `make vuln` failing CI on new
    advisories, `Recover` and hijacked connections.
- **Lessons:** a break that isn't caught means the test is wrong, not that the code is right:
  twice this chunk (the data path test, the stack-arguments test) the first test passed with
  the code broken.
