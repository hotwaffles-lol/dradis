# Plans and status

Start here when picking up work. The chunks themselves are defined in
[`../design.md#build-chunks`](../design.md#build-chunks); this page tracks where they stand.

## Status

| # | Chunk | Status | Plan |
|---|---|---|---|
| 1 | Skeleton | **Done** (2026-12-05), merged to `main` | [`2026-12-03-01-skeleton.md`](2026-12-03-01-skeleton.md) |
| 1b | Review fixes | **Done** (2026-12-05), merged to `main` | [`2026-12-05-01b-review-fixes.md`](2026-12-05-01b-review-fixes.md) |
| 1c | Go conventions and enforcement | **Done** (2026-12-05), merged to `main` | [`2026-12-05-01c-conventions.md`](2026-12-05-01c-conventions.md) |
| 2 | Offline shell | **Done** (2026-12-05), merged to `main` | [`2026-12-05-02-offline-shell.md`](2026-12-05-02-offline-shell.md) |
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

### From chunk 2

- **Wiping the cached page on sign-in and sign-out** (chunk 3): build the decision recorded
  in the chunk 2 plan's Decisions: sign-in and sign-out responses send
  `Clear-Site-Data: "storage"` (check Safari's support on a device; fall back to a message to
  the worker), and replace the fixed `owner` tag in `pageCacheHeaders` with an opaque per-user
  value, never the raw user ID.
- **The "not signed in" notice** (chunk 3): a 401 or redirect from the home URL already wipes
  the stored copy (`assets/sw.js`, `classify`); the page on screen stays, and chunk 3 adds the
  notice the design describes.
- **A refresh that started before a wipe must not store its page afterwards** (chunk 3). Today
  a slow refresh that began signed in can finish after the wipe and store the old user's page.
  A generation counter in the worker, bumped on each wipe and checked before storing, closes
  it within one worker. It doesn't cover two workers: when `sw.js` changes without a
  `CACHE_VERSION` bump, the old and the new worker can write the same cache at once (the
  store queue is per worker). Bump `CACHE_VERSION` with every `sw.js` change, or coordinate
  through the cache itself.
- **One Trusted Types policy name** (chunk 4): the CSP allows only `trusted-types dradis`,
  with no duplicates, and `assets/static/app.js` creates that policy. Widget code that needs a
  trusted value must go through one shared module, or the CSP must name a new policy (a
  design change, not a quick fix).
- **`apple-mobile-web-app-title` comes from the page title** (`assets/templates/layout.html`)
  (chunk 3): right while the home page is the only page, but adding a "Sign in" page to the
  home screen would label the icon "Sign in". Fill it from `appName` instead (`newPage`).
- **The manifest stays unauthenticated** (chunk 3): browsers fetch `manifest.webmanifest`
  without cookies, so it must never need a session or carry anything personal.
- **A proxy's 404 deletes the offline copy** (chunk 8): a reverse proxy that answers 404
  while DRADIS restarts (Traefik with the Docker provider) makes the worker unregister (design,
  Risks). Say so in the deployment docs, and prefer setups that answer 502/503 instead.
- **`/static/` is build-time files only** (chunks 5 and 6): favicons, preview images and any
  other user-supplied content must never be served from there, because the worker caches
  `/static/` URLs and they are served as immutable. See `internal/web/AGENTS.md`.
