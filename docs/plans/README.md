# Plans and status

Start here when picking up work. The chunks themselves are defined in
[`../design.md#build-chunks`](../design.md#build-chunks); this page tracks where they stand.

## Status

| # | Chunk | Status | Plan |
|---|---|---|---|
| 1 | Skeleton | **Done** (2026-12-05), merged to `main` | [`2026-12-03-01-skeleton.md`](2026-12-03-01-skeleton.md) |
| 1b | Review fixes | **Done** (2026-12-05), merged to `main` | [`2026-12-05-01b-review-fixes.md`](2026-12-05-01b-review-fixes.md) |
| 1c | Go conventions and enforcement | **Done** (2026-12-05), merged to `main` | [`2026-12-05-01c-conventions.md`](2026-12-05-01c-conventions.md) |
| 2 | Offline shell | **In progress** | [`2026-12-05-02-offline-shell.md`](2026-12-05-02-offline-shell.md) |
| 3 | Users and passkey login | Not started | |
| 4 | Widget contract and layout | Not started | |
| 5 | Bookmarks widget | Not started | |
| 6 | Read-later | Not started | |
| 7 | Admin and invites | Not started | |
| 8 | Deployment | Not started | |
| 9 | Drop-in widget packages | Not started | |

Update this table in the same commit that changes a chunk's state.

## Starting a chunk

1. Read [`AGENTS.md`](../../AGENTS.md), the relevant sections of
   [`docs/design.md`](../design.md), the previous plan's **Outcome** section, and the
   carried-over items below.
2. Write the plan as `YYYY-MM-DD-NN-<slug>.md` (NN = chunk number), with: Goal, Non-goals,
   Approach, Tasks (each with files, a complexity tag and a Verify line), Risks, Decisions,
   Open questions. Use the chunk 1 plan as the template.
3. Get the plan approved by the maintainer before writing code.
4. Branch `chunk-N-<slug>` from `main`. One commit per task; tick the task and add a
   "Decided during the task" note in the same commit. Report after each task and wait for
   the maintainer before starting the next.
5. Finish: every box ticked, check the work against the Goal, run a code review, fix or
   record its findings, write the **Outcome** section, update the status table above.

## Carried over

Open items from earlier chunks. Fold each into a plan (or reject it, with a reason) and then
remove it from here.

### From chunk 1b's review

- **No request log line when a connection is aborted** (`internal/logging/logging.go`):
  `Requests` logs after `next` returns, so a re-panic of `http.ErrAbortHandler` (deliberate
  abort, or a panic after the response started) skips it. The "handler panicked" line still
  appears for panics. Fix by logging in a `defer` if it matters.
- **`/healthz` waits on the single write connection** (`internal/store/store.go`, `Ping`):
  a write transaction longer than the 2 s health timeout (a slow migration, say) makes the
  health check return 503. Decide whether that's the wanted signal before chunk 8's
  container health check.
- **`make vuln` in CI** turns a PR red when a new vulnerability is published or the
  vulnerability database is unreachable. Policy choice; revisit if it gets noisy.
- **Hijacked connections and `Recover`**: after a handler hijacks the connection and then
  panics, `Recover` tries to write a 500 to it. No handler hijacks today (WebSockets would).

### For chunk 2 to settle while planning

- **Cache ownership needs a user ID, but users arrive in chunk 3.** The design tags the
  cached page with the user who rendered it and wipes it on sign-out or user change. Decide
  how chunk 2 builds this before users exist (e.g. a fixed owner ID now, with the wipe hooks
  wired up in chunk 3) and record the decision.
- **First JavaScript.** Chunk 2 adds `sw.js` and `app.js`. Hard rule 2 calls for Trusted
  Types in the CSP (`require-trusted-types-for 'script'`) once there is JS; the CSP change
  needs a design doc update and a test (see `internal/web/middleware.go`). The policy test
  already scans `.js` files for HTML sinks.
- **Content-hashed static assets** and their cache headers (design, "Page load"). Today
  `/static/` has no `Cache-Control` and pages have none either.
- **Service worker scope is the base path** (design, "Base URL and sub-paths"), so all of it
  must be tested at the root and under `/dradis`, like chunk 1's routes.
- **CI has never run.** It needs the repo on GitHub (`hotwaffles-lol/dradis`); the first
  push will show whether the workflow and pinned action SHAs are right.
