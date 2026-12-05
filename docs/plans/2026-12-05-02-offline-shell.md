# Chunk 2: Offline shell

Drafted 2026-12-05 and revised the same day after a three-angle red-team review (browser
behaviour, security and privacy, plan quality). Approved by the maintainer 2026-12-05.

## Goal

Once a browser has visited DRADIS, the next open shows the last page immediately from a
service worker cache, with or without a network, while a fresh copy is fetched in the
background for next time. The worker stores the page at install, so this holds from the
second visit. The cached page and the assets it uses are served from the worker's cache, so a
deploy never leaves a page with a mix of old and new assets, and offline works even after the
browser's HTTP cache is cleared. The cache is tagged with an opaque owner value, wiped when a
fresh copy belongs to someone else or says "not signed in", and removed entirely if DRADIS
disappears from that URL. Static files have content-hashed names and long cache lifetimes.
DRADIS can be added to an iPhone home screen and opens as a standalone app. The CSP gains
Trusted Types now that DRADIS ships JavaScript. All of it works at the root and under a
sub-path (`/dradis`) and has been checked by hand in Chrome, Safari and Firefox and on a real
iPhone.

## Non-goals

- No users, sign-in or sessions (chunk 3). The owner tag is a fixed value for now. Wiping on
  sign-in and sign-out, the "signed out" notice, and dropping a refresh that started before a
  wipe are chunk 3's; this chunk records how they will work (Decisions) and carries them over.
- No widgets or per-widget refresh (chunk 4). The background refresh updates the cache for
  the next visit; it doesn't change the page on screen.
- No "showing a saved copy" or "offline" indicator. Not in the design; propose it separately
  if wanted.
- Only the home page is cached. No offline fallback page for other routes.
- No build step, bundler, TypeScript or npm packages. JavaScript is hand-written and served as
  is.
- No push notifications, background sync or periodic sync.
- The four items carried over from chunk 1b's review stay carried over: this chunk's code
  doesn't touch them.

## Approach

### Server side (Go)

- **Content-hashed static assets** (`internal/web/static.go`). `NewServer` walks
  `assets.Static()` recursively (`fs.WalkDir`, so `icons/` is included), takes the first 12
  hex characters of each file's SHA-256, and builds two maps on the `Server`: logical name to
  hashed name (`app.css` → `app.3f9a1c2e7b40.css`, `icons/icon-192.png` →
  `icons/icon-192.<hash>.png`) and back. Hashed names are resolved only by exact lookup in
  that map, never by stripping a hash out of the path.
  - Template function `asset "/app.css"` returns `<base>/static/app.<hash>.css` and fails the
    render for an unknown file, so a typo can't ship.
  - A hashed URL that resolves is served with `Cache-Control: public, max-age=31536000,
    immutable`, set only after the lookup succeeds, so a 404 is never cached for a year.
  - Plain names still resolve (a CSS `url()` is relative and can't know the hash), with
    `Cache-Control: no-cache` and an `ETag` from the content hash. Embedded files have no
    modification time, so without the ETag every revalidation would re-download the file.
  - Static file names are limited to URL-safe characters (letters, digits, `. _ ~ -` and `/`)
    by a test, because the asset list header is comma-separated.
  - `/static/` holds only files built into the binary, identical for every user. User content
    (chunk 5 images) never goes there.
  - Templates must use `asset`, not `path`, for anything under `/static/` (test in `assets/`).
    CSS `url()` targets aren't cached by the worker, so `internal/policy` rejects any CSS
    `url()` until a chunk needs one and handles it.
- **Page headers** (one function, `pageCacheHeaders`, so chunk 3 changes one place). The home
  page sends:
  - `Cache-Control: no-store`. The worker's cache is then the only stored copy of the page,
    and the owner checks and wipes reach all of it. `no-cache` would gain nothing (the page has
    no validators) and would leave a copy in the HTTP cache that no wipe touches. Cache
    Storage ignores `no-store`, so the worker can still keep the page.
  - `Dradis-Cache-Owner`: an opaque tag for whose page this is. Chunk 2 sends the constant
    `owner`; chunk 3 sends a value derived from the user ID that doesn't reveal it (for
    example a truncated HMAC with a server key), because response headers can end up in
    reverse-proxy logs. The worker only compares it.
  - `Dradis-Assets`: every hashed static URL, comma-separated. All static files rather than
    the ones the page uses: there are a handful, and the worker downloads only the ones it
    doesn't already have.
  - No other response carries these headers: not errors (404, 421, 500 from `render` or
    `Recover`), the `<base>` redirect, `sw.js`, the manifest or static files. Tested.
- **`<base>/sw.js`**, embedded from `assets/sw.js` by its exact file name and served from the
  base path, so its default scope is the base path (a worker under `/static/` could only
  control `/static/`). `text/javascript; charset=utf-8`, `Cache-Control: no-cache`, the
  normal security headers (the CSP also governs the worker), no `Service-Worker-Allowed`.
  Never personalised.
- **`<base>/manifest.webmanifest`**, built in Go with `encoding/json`: `id`, `start_url` and
  `scope` all equal to the base path plus `/`, `display: standalone`, name, colours (named Go
  constants, also used for the `theme-color` tags), and icons by their hashed URLs.
  `application/manifest+json`, `Cache-Control: no-cache` with an ETag. Stays unauthenticated
  in chunk 3, because browsers fetch it without cookies.
- **Trusted Types.** The CSP gains `require-trusted-types-for 'script'; trusted-types
  dradis`. No `'allow-duplicates'` and no `default` policy, ever. The exact CSP string is
  already pinned by `middleware_test.go`.

### Browser side (JavaScript)

- **`assets/static/app.js`** (`<script type="module">` via `asset`, the first script on the
  page). If `'serviceWorker' in navigator` (missing on plain http other than localhost, and in
  some private modes), it registers the worker. The worker URL and scope come from
  `new URL('../sw.js', import.meta.url)` and `new URL('../', import.meta.url)`, so no
  template changes and no hard-coded base path. Where `window.trustedTypes` exists, the URL
  goes through a module-private policy `dradis` whose `createScriptURL` accepts only a
  same-origin URL whose path is the scope path plus `sw.js`, and throws otherwise. The policy
  isn't exported or put on `window`. A failed registration logs a fixed `console.warn`.
- **`assets/sw.js`**, a classic script with no imports (`importScripts` would be a Trusted
  Types sink under the worker's CSP). It keeps its logic in small pure functions (does a
  response qualify, which assets are missing, which to prune) and a thin layer of Cache and
  fetch calls.
  - **Cache name** `dradis-v1 ` + `registration.scope`, so two DRADIS instances on one host
    (and the root and `/dradis` runs on one test port) don't share or prune each other's
    cache. `activate` deletes only caches starting `dradis-` that end with this scope and
    aren't the current name. It never touches another app's caches.
  - **Install:** fetches the scope URL (`redirect: 'manual'`) and stores it through the same
    store routine, so the second visit is already served from the cache. A failure there
    doesn't fail the install.
  - **Navigation to the scope URL** (`GET`, mode `navigate`, no query string): if a cached page
    exists, respond with the cached `Response` exactly as stored (its CSP included) and
    refresh in the background inside `event.waitUntil`; otherwise fetch `event.request` and
    store a clone (cloned before `respondWith`). Stored under the scope URL string, matched
    with `ignoreVary: true`.
  - **Same-origin GETs whose URL is in this cache** (the page's assets) are answered from the
    cache, falling back to the network. Everything else goes to the network untouched.
  - **What the refresh does with a response:**
    - Qualifies for storing only if `type === 'basic'`, not `redirected`, status 200, `url`
      equal to the scope URL, media type `text/html`, and both headers present.
    - 401, or an `opaqueredirect`, from the scope URL means "not signed in": delete this
      scope's cache. Chunk 2's home page never redirects or returns 401, so this only fires
      once chunk 3 adds sign-in; the signal is fixed now so chunk 3 builds to it.
    - 404 or 410 from the scope URL means DRADIS is gone from this URL (moved to another path
      or host): delete the cache and `registration.unregister()`, so no zombie worker keeps
      showing a stale page.
    - Anything else (5xx, 421, network error) leaves the cache alone and logs a fixed
      `console.warn`.
  - **Storing**, serialised through one promise chain so overlapping refreshes (several tabs,
    a deploy) can't interleave: if the owner differs from the cached page's, delete the cache
    first; add the listed assets not already cached (`addAll`, all or nothing); put the page;
    delete cached assets the new page doesn't list. This order leaves a consistent cache if
    the worker is killed between any two steps (iOS suspends background apps quickly).
  - `skipWaiting` and `clients.claim`, so a new worker takes over at the next navigation.
- **Recovery levers** if a worker or cache goes bad: bump the cache name (`activate` deletes
  the old one); a response with `Clear-Site-Data: "storage"`; or, last resort, a `sw.js` that
  deletes its caches and unregisters itself. Documented in `internal/web/AGENTS.md`; the first
  is exercised in task 8.

### Testing

- Go: headers, routes, both base paths, manifest, the canary test, the policy test.
- JavaScript (open question 1, recommended): Node's built-in test runner, no npm packages.
  Tests load `sw.js` into a `vm` context with Node's real `Request`, `Response` and `Headers`
  and an in-memory stub for `caches`; most tests target the pure functions. Test files live
  outside the embedded directories (`assets/sw_test.mjs`), so they're never served.
  Break-checks follow the same back up, break, restore, `git diff` routine as Go.
- By hand: a written checklist (task 8), in clean browser profiles with no extensions (password
  managers raise their own Trusted Types errors). The cache-API glue is only really proven
  here.

## Tasks

Each task updates the documentation its change makes wrong, in the same commit.

- [x] 1. Content-hashed static assets: recursive hashed-name maps on `Server`, `asset`
      template function, static handler (immutable only on a resolved hashed name; plain
      names `no-cache` with ETag), layout uses `asset` — `internal/web/static.go`,
      `internal/web/static_test.go`, `internal/web/server.go`, `internal/web/canary_test.go`,
      `assets/templates/layout.html`, `assets/embed_test.go`, `internal/policy/policy_test.go`
      (CSS `url()` ban); docs: `assets/embed.go`, `internal/web/AGENTS.md`, `docs/plans/README.md`
      (status "In progress")  (standard)
      Verify: tests at both base paths: the page links `app.<12 hex>.css`; it returns the file
      with the immutable header; an unknown hash 404s without `max-age`; a plain name returns
      `no-cache` with an ETag and a matching `If-None-Match` gets 304; a real file named like a
      hashed one isn't confused with one; directories and traversal attempts 404; static names
      are URL-safe; `asset` with an unknown file gives a 500 and logs only the template name;
      a template using `path "/static/…"` fails; a CSS `url()` fails the policy test; canary
      requests a hashed URL and an unknown hash containing the canary. Break each check once.
      Decided during the task:
      - `/static/{file...}` is served by `staticFiles` itself (`http.ServeContent` with the
        ETag), replacing `StripPrefix` + `FileServerFS` and the `filesOnly` wrapper. The route
        pattern in the request log is now `GET <base>/static/{file...}`.
      - Unsafe names and a real file named like another file's hashed name stop startup
        (checked in `loadStatic`), not only in a test.
      - The CSS ban covers `@import` as well as `url()`; hard rule 1 in `docs/design.md` and
        `AGENTS.md` updated to match. The status table moved to "In progress" in the plan's
        own commit.
      - The static handler has no logger, so the canary requests for static URLs guard future
        changes; there was nothing to break. Every other break was caught. (Correction found
        in task 3: the break that removed a canary request ran a test filter matching no
        test; it couldn't have failed anyway, as other requests cover the static route.)
- [x] 2. Page headers: `pageCacheHeaders` (no-store, owner tag, asset list), header names as
      Go constants — `internal/web/server.go`, `internal/web/server_test.go`; docs:
      `docs/design.md` "Page load" (the header protocol) and "Cache ownership"  (standard)
      Verify: tests at both base paths: the three headers on the home page; every listed URL
      returns 200; none of the headers on 404, 421, a render 500, a recovered-panic 500, the
      base redirect, `/healthz` or static responses.
      Decided during the task: `render` takes a `setHeaders` function applied only after the
      template executes, so a render 500 can't carry the page headers (a recovered panic is
      already covered by `Recover` clearing headers). The asset list is built once in
      `NewServer`, sorted. Every break caught.
- [x] 3. Trusted Types and registration, front-loaded to prove the approach on every engine
      before the worker has logic: CSP directives, `app.js`, a minimal `sw.js` (install and
      activate only), `<base>/sw.js` route, policy-test sink list extended
      (`setHTMLUnsafe`, `parseHTMLUnsafe`, `createContextualFragment`, `DOMParser`,
      `parseFromString`, `srcdoc`, `createHTML`, `createScript`, `createPolicy('default'`)
      and its guard requiring a `.js` file — `internal/web/middleware.go`,
      `internal/web/middleware_test.go`, `internal/web/server.go`, `internal/web/server_test.go`,
      `internal/web/canary_test.go`, `assets/embed.go`, `assets/embed_test.go`, `assets/sw.js`,
      `assets/static/app.js`, `assets/templates/layout.html`, `internal/policy/policy_test.go`;
      docs: `docs/design.md` (hard rule 2, Security defaults, the `assets/` tree:
      `sw.js` moves out of `static/`)  (complex)
      Verify: Go tests: the CSP string; `sw.js` at both base paths with its content type,
      `no-cache`, CSP, `nosniff` and no `Service-Worker-Allowed`; each new policy pattern
      caught. By hand in Chrome, Safari and Firefox (root on port 8080, `/dradis` on port
      8081): the worker registers with the right scope, no console errors; positive checks
      where Trusted Types is enforced: `document.body.innerHTML = 'x'` throws, and
      `navigator.serviceWorker.register('<sw url>')` with a plain string throws. Record which
      engines enforce it. iPhone smoke test: prove `tailscale serve` passes the Host header
      and the path through (curl), then register the worker and add to home screen.
      Results (maintainer, 2026-12-05): Chrome, Safari and Firefox, at the root (port 8080) and
      under `/dradis` (port 8081): one worker registered with the right scope, no console
      errors, and both positive checks threw, so all three engines enforce Trusted Types,
      including `register` as a sink. iPhone: page, assets and `sw.js` loaded over
      `tailscale serve`; added to the home screen and opened from it.
      Decided during the task:
      - `sw.js` is served by the same code as static files (`staticFile.serve`), with
        `no-cache` and an ETag; `assets.ServiceWorker()` returns it.
      - The policy patterns `DOMParser` and `parseFromString` both match a typical call, so it
        reports two violations on one line; accepted.
      - iPhone setup, for task 8: Homebrew's nginx holds port 443 on this Mac (with an expired
        self-signed certificate), so `tailscale serve` uses `--https=8443` and the base URL
        has `:8443`. The tailnet policy needed a grant from the maintainer's devices to the
        Mac on `tcp:8443`. Tailscale passes the Host header through (DRADIS's Host check
        accepted it). Path pass-through wasn't tested: the iPhone run uses the root base path.
- [x] 4. JavaScript test harness, if open question 1 is approved: `make test-js` in `check`,
      Node version pin, CI step — `Makefile`, `.node-version`, `.github/workflows/ci.yml`,
      `assets/sw_test.mjs` (a first test against task 3's `sw.js`); docs: `AGENTS.md` (Tests
      rule, Commands), `README.md` (prerequisites), `docs/design.md` (dev tools)  (standard)
      Verify: `make check` runs the JS tests and fails when one fails; with Node missing it
      fails with a clear message naming the missing tool; actionlint passes the new CI step.
      Decided during the task: Node 24 (the current LTS, as installed here), pinned by major
      version only; `actions/setup-node` v7.2.0 pinned by SHA (Dependabot's github-actions
      entry already covers it). The harness loads `sw.js` into a `vm` context per test with a
      stub `self` and Node's own `Request`/`Response`/`Headers`. `.editorconfig` covers
      `.mjs`. Breaking `skipWaiting` or `clients.claim` fails `make test-js` and `make check`;
      `make test-js` without Node fails with the message. CI passed with the Node step; its log
      shows both JS tests ran.
- [x] 5. Service worker logic: navigation handling, install-time store, cached-asset serving,
      response classification (store / not signed in / gone / leave), serialised store with
      owner wipe and pruning, scoped cache name and cleanup — `assets/sw.js`,
      `assets/sw_test.mjs`; docs: `docs/design.md` "Page load" and "Cache ownership",
      `internal/web/AGENTS.md` (recovery levers)  (complex)
      Verify: JS tests: cached page served unchanged without a network call; no cache →
      network result stored; install stores the page; cached assets served from the cache;
      each non-qualifying response (5xx, 421, redirected, wrong URL, wrong type, missing
      header) not stored; 401 and opaque redirect wipe; 404/410 wipe and unregister; owner
      change wipes before storing; only missing assets fetched; a failing asset fetch leaves
      the old page and assets intact; pruning; two interleaved stores end consistent; another
      app's cache and another scope's cache survive `activate`; non-navigation and
      query-string requests untouched; an offline refresh leaves the cache intact. Break each
      rule once.
      Decided during the task:
      - The background refresh fetches the scope URL with `redirect: 'manual'` rather than
        re-using the navigation request, so install and navigation share one path.
      - `Dradis-Assets` entries outside `<scope>static/` (another origin, another path) are
        ignored, so a bad header can't make the worker cache anything else.
      - 23 JS tests. Node's `Response.clone()` drops fields set on an instance (a browser's
        keeps them), so the test helper patches `clone`; it was a harness bug, not a worker
        bug. 25 breaks, each caught once the activate test gained a foreign cache whose name
        ends with the scope (the first run missed dropping the `dradis-` prefix check).
- [x] 6. Home-screen app: manifest route, colour constants, icons and their generator, layout
      tags (manifest link, `apple-touch-icon`, two `theme-color` with `media`,
      `apple-mobile-web-app-status-bar-style`) — `internal/web/manifest.go`,
      `internal/web/manifest_test.go`, `internal/web/server.go`, `internal/web/canary_test.go`,
      `assets/static/icons/`, `assets/genicons.go` (`//go:build ignore`, draws the mark from
      shapes with the standard library), `assets/templates/layout.html`, `assets/embed_test.go`
      (standard)
      Verify: tests at both base paths: content type, valid JSON, `id`/`start_url`/`scope`
      equal the base path plus `/`, every icon URL is hashed and returns a PNG of the stated
      size, headers as specified; `go run assets/genicons.go` reproduces the committed icons
      byte for byte.
      Decided during the task:
      - The icons are drawn by `assets/icons_test.go` (a golden-file test with an
        `-update-icons` flag) instead of a `//go:build ignore` generator: `make check` then
        proves the committed icons match the drawing code, with nothing to run by hand.
      - No `mobile-web-app-capable` (the manifest's `display` covers it) and no
        `apple-mobile-web-app-status-bar-style` (the default suits both colour schemes);
        `apple-mobile-web-app-title` added so iOS labels the icon "DRADIS".
      - The manifest is built once at startup and served like `sw.js` (`fileHandler`,
        `no-cache` with ETag). Colours are named constants in `manifest.go`, filled into
        pages by `newPage`; app.css and the icon code repeat them, with comments to keep the
        three in step.
      - Nine breaks, each caught.
- [x] 7. Design doc: the sub-path caveat strengthened (a co-tenant app can write DRADIS's
      cache and register a worker over its scope, not only read it); Safari's storage limits
      in Risks; the Risks row on shared devices matched to Cache ownership — `docs/design.md`
      (simple)
      Verify: each statement checked against the code and this plan.
      Decided during the task: also corrected the "stale widgets" risk row, which said the
      background refresh fixes the page within seconds; it only saves the page for the next
      visit until chunk 4's widget refresh.
- [x] 8. Manual verification with the maintainer, results recorded in the Outcome — checklist
      below  (standard)
      Verify: every item passes or is recorded as a known limit with a reason.
      Differed from the plan: the deploy, cache-name bump and removal checks were run once, in
      Chrome at the root path, not in every browser at both base paths. They exercise the
      worker's own logic, which is the same in every engine, and the JS tests cover it.
- [x] 9. Finish: `README.md` (installing on iPhone, HTTPS needed for offline, removing a test
      worker), carried-over items in `docs/plans/README.md`, code review, Outcome, status table
      (simple)
      Verify: `make check` passes; review findings fixed or recorded.
      Decided during the task: the review's fixes (Outcome) were agreed with the maintainer
      before they were made, as one of them changed `sw.js`.

### Manual checklist (task 8)

Clean profiles, normal reloads only (a hard reload bypasses the worker). "Offline" means the
DevTools offline toggle and, separately, the DRADIS process stopped. Root on port 8080,
`/dradis` on port 8081. Unregister leftover workers between runs (`chrome://serviceworker-internals`,
Safari Develop > Service Workers).

- Chrome, Safari, Firefox, at both base paths:
  - First visit, then offline reload: cached page shown (install-time store).
  - Repeat visit: page and every asset served by the worker (DevTools Network column).
  - Clear the HTTP cache only, keep site storage, go offline, reload: page has its styles.
  - Deploy: keep a cached page, rebuild with a visible `app.css` change, open once online:
    old page shows fully styled; next open shows the new styles; no 404s in the console.
  - Cache name bump (recovery lever): old cache deleted on activate.
  - Remove DRADIS from the URL (stop it and serve a 404 there): the worker unregisters.
  - Cached response still carries the CSP (DevTools).
- `/dradis` without the trailing slash offline: fails unless the browser cached the 301.
  Recorded as a known limit; the manifest's `start_url` avoids it.
- Plain http on a LAN IP: the page works, no worker, no console errors.
- Firefox private window: the page works whether or not a worker registers.
- iPhone over `tailscale serve` (HTTPS, root base path): add to home screen; opens standalone
  with the icon; launch once online; force-quit; airplane mode; launch: cached page shown
  (relaunching from the app switcher without force-quitting proves nothing).

## Risks

- **A broken worker keeps serving a bad page after a fix is deployed.** Recovery levers above;
  the worker never caches `sw.js`. Warning sign: a fixed deploy not picked up within two
  visits in task 8.
- **Trusted Types or `register` behaves differently per engine.** Front-loaded in task 3,
  including Firefox, with positive checks rather than "no errors".
- **iOS and Safari evict storage**: home-screen apps unused for weeks, and Safari tabs after
  about 7 days of use without a visit. Not fixable; the page loads from the server and the
  cache rebuilds. Recorded in the design.
- **Another user's page on a shared device.** The owner comparison runs after the cached page
  is shown, so it's only a backstop; chunk 3's wipe on sign-in and sign-out is the real
  protection (Decisions). Chunk 2 tests the wipe paths in JS tests only.
- **Co-tenant apps under a sub-path** can poison the cache or take over the worker's scope.
  The design's caveat is strengthened in task 7; a dedicated host remains the recommendation.
- **`tailscale serve` strips the path or rewrites Host.** Checked with curl in task 3; the
  iPhone run uses the root base path.
- **The JS test stubs model the Cache API wrongly.** Pure functions carry most of the logic;
  the glue is proven by hand in task 8.
- **`Dradis-Assets` grows** with widgets and plugins (chunks 4, 9). Warning sign: a few KiB.
  Then list only the assets the page uses.

## Decisions

- **Cache owner:** a fixed `owner` tag until chunk 3, produced in one function; chunk 3 sends
  an opaque per-user tag, not the raw user ID. (Settles the carried-over question.)
- **Chunk 3's wipe** (recorded now, built then): sign-in and sign-out responses send
  `Clear-Site-Data: "storage"` (Safari support to be checked on a device in chunk 3, with a
  worker message as the fallback); a "not signed in" refresh (401 or redirect from the home
  URL) wipes the cache while the page already on screen stays, with the notice. This resolves
  the apparent contradiction in design "Cache ownership": the stored copy is wiped; the copy on
  screen stays until the user leaves it.
- **Asset list in a response header** rather than caching assets as pages request them
  (breaks the first offline view of a page refreshed in the background) or a precache list
  built into `sw.js` (could come from a different binary than the cached page).
- **Hashes computed at startup** from the embedded files: no build step, and the binary can't
  disagree with itself.
- **`sw.js` lives at `assets/sw.js`**, not under `static/` (design tree updated in task 3).
- **Page is `no-store`**, so the worker cache is the only stored copy.
- **Only the home page is cached.**

- **Maintainer's answers (2026-12-05):** JavaScript tests use Node's built-in test runner
  (task 4 stays); placeholder icons from a committed generator; push to GitHub after task 3,
  before task 4, so CI is proven before the Node step is added.
- **First push and CI (2026-12-05, after task 3):** the maintainer created the public repo
  `hotwaffles-lol/dradis` and pushed `main` and this branch (every commit's email checked
  first: all `jason@hotwaffles.lol`). Actions was disabled on the new repo, so nothing ran
  until the maintainer enabled it; an empty commit triggered the first run, which passed
  every step (`make check`, `make build-nocgo`, `make vuln`) in 2m14s. Carried-over item
  removed from `docs/plans/README.md`.

## Open questions

None.

## Outcome

### Manual verification (task 8, 2026-12-05)

Run by the maintainer on macOS (Chrome, Safari, Firefox) and an iPhone, against the task 6
build. Every item passed or is a known limit.

- **Chrome, root and `/dradis`:** first visit then offline reload shows the styled page;
  repeat visits serve the page and assets from the worker; with the HTTP cache disabled and
  offline, the page still has its styles; the cached page carries the CSP with
  `trusted-types dradis`. Each scope gets its own cache (`dradis-v1 <scope>`).
- **Server stopped (not the DevTools switch):** the saved page is shown; `/?x=1` fails, as
  only the exact scope URL is answered.
- **Deploy** (a build with a red heading): the first reload shows the old page, the second the
  new one; the cache then held the new `app.<hash>.css` and the old one was pruned.
- **Cache-name bump** (`dradis-v2`): the new worker installed and activated with none
  waiting; only `dradis-v2 <scope>` remained, holding the page, app.js, app.css and the three
  icons.
- **DRADIS removed** (404 at the scope): the first reload showed the saved page; the worker
  then deleted its cache and unregistered; the next reload showed the 404.
- **Safari and Firefox (root):** load, and load offline with the server stopped.
- **Firefox private window:** no worker; the page works online and doesn't load offline.
- **Plain http on a LAN IP:** the page works, no worker.
- **iPhone over `tailscale serve`:** added to the home screen with the icon, opens standalone,
  and after a force-quit launches offline (airplane mode) with the cached page.

Known limits, recorded:

- `/dradis` without the trailing slash fails offline in Chrome (it didn't keep the 301). The
  manifest's `start_url` has the slash, so the home-screen app is unaffected.
- Offline, each page load logs a failed `manifest.webmanifest` request: the browser fetches it
  on every load and the worker caches only the page and `static/`. Harmless; installed apps
  keep the manifest read at install time.
- Offline, the worker logs "page refresh failed (offline?)" as a warning: expected.
- After DRADIS is removed, the browser's own `sw.js` update check logs a 404: expected.

### Code review (task 9)

An independent review of the whole branch found nothing blocking and ten minor findings.

Fixed:

- Reading the cache could fail a request while online (a storage error had no fallback), and
  `caches.open` recreated an empty cache for a request arriving just after a wipe. Reads now
  go through `caches.match` with the cache name, which never creates one, and a storage error
  counts as a miss (`lookup` in `sw.js`; two new tests, each break caught).
- Test gaps: a 404 with nothing saved (shown, and the worker unregisters); `Dradis-Assets`
  absent from the worker script and the manifest.
- Named literals: `STATIC_DIR` in `sw.js`, `cacheNever` (`no-store`) in Go.
- Docs: a proxy's own 404 while DRADIS restarts deletes the offline copy (design Risks); an
  old hostname answered with 421 keeps its saved page (design, README); the
  `Clear-Site-Data` lever is untested and must ride on a response loaded from the network
  (`internal/web/AGENTS.md`); README's removal wording.

Carried over (`docs/plans/README.md`): `apple-mobile-web-app-title` follows the page title
(chunk 3); two workers can write one cache at once when `sw.js` changes without a
`CACHE_VERSION` bump (chunk 3, with the generation counter); the proxy 404 (chunk 8).

Known limits, accepted:

- A background refresh prunes the previous page's assets while that page may still be on
  screen. Assets in `<head>` load long before, so only late requests are exposed: Add to
  Home Screen on an old page after an icon change gets a 404 for the icon and iOS uses a
  screenshot.
- The JS tests run at the `/dradis/` scope only. The URL logic is plain string prefixing,
  the same at the root; the Go tests and task 8 cover both base paths.

### Summary

The goal is met: DRADIS opens instantly from its saved page and works offline at the root
and under a sub-path, in Chrome, Safari and Firefox and as an iPhone home-screen app, with
Trusted Types enforced. Two things took longer than planned: getting `tailscale serve`
reachable (nginx on 443, then a tailnet grant), and enabling Actions on the new repo before
CI could run.
