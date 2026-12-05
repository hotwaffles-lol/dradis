# DRADIS design

Status: agreed 2026-12-03, revised 2026-12-04 after red-team review. Module
`github.com/hotwaffles-lol/dradis`, licence AGPL-3.0. This is the lasting
reference for the project's shape. Each build chunk gets its own plan in `docs/plans/`; if a
chunk changes a decision here, update this file in the same change.

## Problem

DRADIS is a self-hosted personal start page, opened many times a day on desktop and iPhone.
It must:

- **Load instantly.** Effectively zero wait on repeat visits, and still show the last-known
  content with no internet.
- **Be private.** Each user sees only their own data. Two modes: single-user `network` mode
  (reachable only over a private network such as Tailscale) and multi-user `passkey` mode
  (no passwords; admin-issued activation links).
- **Accept items from outside.** A per-user, token-authenticated API for sending read-later
  items (iOS Shortcut, bookmarklet, later a browser extension).
- **Be modular.** Widgets are added, removed and rearranged often. Bookmarks change often, so
  editing them in-app must be quick.
- **Look minimal.** The DRADIS name, quiet UI, no chrome.
- **Work as an open-source project.** Easy to self-host (Docker or single binary), easy to
  contribute to, and safe by default for people who configure it wrong.

**Success:** you open a new tab or tap the home-screen icon and the dashboard is already there,
offline included. Sharing a link from Safari on iPhone puts it in your read-later list. A
family member has their own separate page on the same server.

**Out of scope for now:** sync with outside services (Pocket, Raindrop), sharing between
users, a native mobile app, Tailscale-identity multi-user, and community plugins (until
chunk 9).

## Hard rules

These apply to every chunk and every widget, built-in or community.

1. **Nothing loads from outside DRADIS.** No CDNs, no third-party scripts, fonts, images or
   API calls from the browser. Third-party data is fetched and processed on the server, then
   rendered by the server or sent to the frontend as data. Enforced by the browser via
   `Content-Security-Policy: default-src 'self'` with no inline scripts. CSS has no `url()`
   or `@import` for now (the service worker couldn't cache what they load), enforced by the
   policy test (`internal/policy`).
2. **Never render HTML that comes from data.**
   - Server: `html/template` escaping only. Its trusted types (`template.HTML` etc.) and the
     non-escaping `text/template` are banned outside a short allowlist, enforced by
     `internal/policy`.
   - Frontend: widget JS builds the DOM with `textContent` / `createElement`. `innerHTML`,
     `outerHTML`, `insertAdjacentHTML` and `document.write` are banned, enforced by the same
     test, which also bans other string-to-HTML parsers and Trusted Types policies that create
     HTML or script. The CSP requires Trusted Types (`require-trusted-types-for 'script'`)
     where the browser supports it, with one allowed policy, `dradis`, which only creates the
     service worker's URL (`assets/static/app.js`).
   - URLs from users or clients must be `http` or `https`, checked on save.
   - Read-later items store plain text only, never fetched HTML.
   - No inline `style="..."` attributes (blocked by the CSP); widgets use stylesheets or
     CSSOM from JS.
3. **Client-supplied data is untrusted**, whether it comes from your own Shortcut or a leaked
   token: plain text with length limits, validated URLs, re-encoded images, rate limits.
4. **Private data is never logged.** See [Logging](#logging). Enforced by a test.
5. **Every user-data lookup is scoped to its owner.** Store functions for user data take a
   `UserID` parameter, so an unscoped query does not compile. Cross-user access tests for every
   user-data route.
6. **IDs in URLs are unguessable.** See [IDs](#ids).

## Approach

One Go binary containing the server, templates and static assets. All state lives in one
SQLite file.

```
cmd/dradis/            main: `serve`, `enroll`, `invite`, `backup` subcommands
internal/config/       env config, startup safety checks
internal/id/           prefixed random IDs
internal/logging/      slog setup, redacting types, request logging
internal/store/        SQLite access + embedded migrations
internal/auth/         mode switch, sessions, passkeys, API tokens
internal/audit/        audit trail
internal/widget/       widget contract + registry
internal/widgets/      clock/, bookmarks/, readlater/ (built-ins)
internal/web/          page handlers, middleware, client IP
internal/policy/       repo-wide tests enforcing the hard rules (no runtime code)
internal/api/          /api/v1
internal/fetch/        hardened outbound HTTP client (fallback fetching)
internal/images/       image validation, re-encoding, SVG rasterising
assets/                embedded templates/, static/ (app.js, CSS, icons, widget JS) and
                       sw.js (served from the base path, which sets its scope)
tools/                 one Go module per dev tool (golangci-lint, govulncheck, actionlint)
```

`assets/` sits at the repo root because `//go:embed` cannot reach parent directories. It isn't
called `web/` so its package name doesn't clash with `internal/web`.

### Dependencies (approved)

Standard library first (`net/http` routing, `html/template`, `embed`, `log/slog`,
`crypto/rand`). Approved third-party modules:

- `github.com/go-webauthn/webauthn` for passkeys.
- `modernc.org/sqlite`, a pure-Go SQLite driver (no cgo, easy cross-compiling).
- `github.com/tetratelabs/wazero`, a pure-Go WebAssembly runtime, to run `resvg` (a mature
  Rust SVG renderer) compiled to WebAssembly, for SVG-to-PNG favicons.

`oksvg`/`rasterx` were approved earlier and then dropped: they appear unmaintained, and Go
cannot interrupt a runaway conversion in-process, whereas wazero can cancel execution.

Dev tools, each pinned in its own module (`tools/<name>/go.mod`) so they never enter
DRADIS's module graph or binary, or each other's:

- `github.com/golangci/golangci-lint/v2`, the linter runner (it includes `staticcheck`),
  configured in `.golangci.yml` to enforce the rules in `AGENTS.md`, "Go conventions".
- `golang.org/x/vuln/cmd/govulncheck`, the Go team's vulnerability scanner.
- `github.com/rhysd/actionlint`, a checker for the GitHub Actions workflows.

JavaScript tests run on Node's built-in test runner (`node --test`), with no npm packages; the
Node major version is pinned in `.node-version`, and CI installs it with `actions/setup-node`.

Any other dependency needs explicit approval.

### Page load

1. The service worker shows the cached copy of the user's last page immediately and requests a
   fresh copy in the background.
2. The server identifies the user: the single owner in `network` mode, the session cookie in
   `passkey` mode.
3. The server loads the user's widget layout, renders each widget to HTML, and returns the page.
   The service worker stores it for next time.
4. Each widget's JS module refreshes its own data from `/w/{id}/data` on its own schedule,
   updating only its part of the page.

Static files have content-hashed names, so a deploy never leaves a stale mix of old and new.
The service worker keeps the assets referenced by the cached page until a newer page is cached.

**What the server tells the worker.** A page the worker may cache is sent with these headers
(`pageCacheHeaders` in `internal/web/server.go`), and nothing else carries them, errors
included:

- `Cache-Control: no-store`: the worker's cache is the only stored copy of the page, so its
  owner checks and wipes reach all of it. (Cache Storage ignores `no-store`.)
- `Dradis-Cache-Owner`: an opaque tag for whose page it is. The worker only compares it.
- `Dradis-Assets`: every content-hashed static URL, comma-separated. The worker stores these
  before the page, so a cached page always has its assets, offline and after a deploy.

Static files are served under hashed names with a one-year `immutable` lifetime, and under
their plain names with `no-cache` and an ETag (`internal/web/static.go`).

**What the worker does** (`assets/sw.js`; its scope is the base path):

- It stores the page when it installs, so the second visit is already served from the cache.
- A navigation to the base path (no query string) gets the saved page at once, exactly as
  stored, and a refresh in the background. Assets under `static/` come from the cache, falling
  back to the network. Nothing else is intercepted.
- A refresh is stored only if it is a plain same-origin 200 HTML page for that URL with both
  headers. 401 or a redirect means "not signed in": the stored copy is wiped. 404 or 410
  means DRADIS has moved: the cache is wiped and the worker unregisters itself. Anything else
  (5xx, 421, offline) leaves the saved page alone. So a hostname DRADIS no longer answers to,
  but which still reaches it (421), keeps showing its last saved page until the browser's
  site data is cleared.
- A cache that can't be read (storage errors) counts as empty: the request goes to the
  network.
- Stores run one at a time, in an order that leaves a usable cache if interrupted: wipe on an
  owner change, add missing assets (all or nothing), put the page, prune unlisted assets.
- The cache is named after the version and the scope, so DRADIS instances on one host, and
  other apps, never share or delete each other's caches.

**Cache ownership.** The cached page is tagged with an owner value derived from the user who
rendered it (a fixed `owner` until chunk 3 brings users; then a per-user tag that doesn't
reveal the user ID, because response headers can end up in proxy logs). The owner comparison
runs only after the cached page is on screen, so it is a backstop, not the protection:

- **Sign-in and sign-out** (chunk 3) wipe the cache, so the next user never sees the previous
  one's page. Planned: `Clear-Site-Data: "storage"` on those responses, with a message to the
  worker as the fallback if Safari doesn't honour it.
- **A refresh that says "not signed in"** (401, or a redirect from the home URL) wipes the
  stored copy. The page already on screen stays, with a "signed out, sign in to refresh"
  notice (chunk 3), rather than silently showing stale data as current.
- **A refresh for a different owner** wipes the cache before the new page is stored.

Cached data is readable by anyone holding the unlocked device; that is an accepted trade-off
for offline use.

### HTTPS

Service workers (offline) and passkeys both require a secure context: HTTPS, or `localhost`
for development. So **HTTPS is required in both modes** for anything but local development.
Supported routes: `tailscale serve` (certificates for your MagicDNS name) or a real domain
behind Caddy. Startup warns if `DRADIS_BASE_URL` is plain `http` on a non-localhost host.

### Request checks (both modes)

- **Host check:** requests whose `Host` header doesn't match `DRADIS_BASE_URL` are rejected
  with 421 Misdirected Request (case-insensitive; an explicit default port is accepted).
  This blocks DNS rebinding, where a hostile site points its domain at your tailnet IP or
  `127.0.0.1` and reads the page.
- **Origin check:** state-changing requests must carry an `Origin` matching
  `DRADIS_BASE_URL`. In `network` mode there are no cookies, so `SameSite` gives no protection
  and this is the only defence against cross-site form posts.

### Base URL and sub-paths

DRADIS can be served on its own host (`https://dradis.example.com`, recommended) or under a
sub-path (`https://example.com/dradis`). `DRADIS_BASE_URL` holds either; it is normalised
(lowercase scheme and host, default port dropped, no trailing slash) so its host compares
exactly with browsers' `Host` headers, and its path becomes `BasePath`.

- **The reverse proxy passes the path through unchanged**; it does not strip `/dradis`. DRADIS
  handles the full path itself.
- Routes are registered with the base path in each pattern rather than with
  `http.StripPrefix`, so middleware can still read the matched route pattern for logging.
- Every link is built with the base path (a template helper); nothing hard-codes `/static/…`.
- The service worker's scope (chunk 2) and cookie `Path` (chunk 3) are the base path.
- Base path segments are limited to URL-safe characters (letters, digits, `. _ ~ -`), so the
  path never needs escaping.
- Tests for routing, links and logging run both at the root and under a base path.

**Security caveat (documented for self-hosters):** the browser's security boundary is the
origin (scheme + host), not the path. Under a sub-path, any script from another app on the
same host can:

- make requests to DRADIS with the user's cookies;
- read DRADIS's offline cache, and write to it, planting a page the service worker then
  shows before anything comes from the network;
- register its own service worker over DRADIS's path (a worker at `/sw.js` may claim
  `/dradis/`), replacing DRADIS's. A worker that never loads DRADIS's page keeps control even
  after the other app is fixed.

Only use a sub-path if you trust every other app on that host; a dedicated subdomain is the
recommended setup.

### Client IP and proxies

Behind Caddy or `tailscale serve`, every request arrives from the proxy. `X-Forwarded-For` is
honoured only when the direct peer is in `DRADIS_TRUSTED_PROXIES` (CIDR list, default empty);
otherwise the peer address is the client IP. Trusting the header from anyone would let
attackers choose their own IP. Rate limiting and audit IPs both use this one resolved value.
When the peer is trusted, the header is read right to left, skipping trusted proxies; the first
untrusted entry is the client, because everything to its left was written by the client. A
malformed entry makes the whole header untrusted and the peer is used instead
(`internal/web/clientip.go`).

### Abuse protection

No CAPTCHA (Turnstile etc.): it loads third-party script, which breaks hard rule 1, and the
attacks it stops don't apply here (no passwords, no public signup, unguessable links and
tokens). Public deployments can add edge filtering (Cloudflare, Caddy) without app changes.

**Server limits (chunk 1):** `ReadHeaderTimeout`, read/write/idle timeouts, maximum header
size, and a 1 MiB default body cap that routes needing more (image upload) raise explicitly
(`internal/web/limits.go`).

**Rate limits (chunk 3 onwards):** in-memory token buckets, written in-house (no dependency),
reset on restart. Throttle, never lock accounts, because lockouts let an attacker lock the
owner out.

| Where | Keyed by |
|---|---|
| Starting a passkey sign-in (each creates server-side challenge state) | IP |
| Redeeming setup, invite and recovery links | IP |
| API requests with an invalid token | IP |
| API requests with a valid token | token |
| Server-side fallback fetching | user |

Repeated failed-sign-in audit events from one IP are combined within a time window, so floods
can't grow the database without bound.

### Auth modes

`AUTH_MODE=network|passkey`, checked in one middleware; nothing else in the app knows which
mode is active.

- **network**: trusts whoever can reach the server. Single-user only: refuses to start if more
  than one user exists. It also refuses to bind a public interface without an explicit
  override, but that check is a convenience, not a guarantee: inside Docker the app always
  binds all interfaces and the host's port mapping decides exposure. The Host and Origin checks
  are the dependable controls. The single owner user is created implicitly.
- **passkey**: WebAuthn only, no passwords. The first user enrolls via a one-time setup link
  printed at first start (or `dradis enroll`) and becomes admin. The setup link expires after
  first use or 1 hour, because it lands in logs that Docker may ship elsewhere. Admins issue
  single-use activation links (expire after about 72 hours, stored hashed, revocable). Several
  passkeys per user. Sessions are long-lived (about 90 days, sliding) because home-screen apps
  on iPhone keep their own cookies.
- **Recovery:** an admin can send an existing user a link to register a new passkey (lost
  phone). The admin recovers their own account with `dradis enroll` on the server.
- **Switching `network` → `passkey`:** the owner account has no passkey yet; run
  `dradis enroll` to add one.
- **API tokens** are required for the write API in both modes, are per user, revocable, stored
  hashed, and **scoped**. The default scope is `readlater:write`, so a token leaked from a
  Shortcut cannot read anything.

### IDs

Every record has a random ID with a short type prefix, e.g. `usr_…`, `bm_…`, `rl_…`: 128 bits
from `crypto/rand`, base32-encoded. Each kind of ID has its own Go type, and parsing rejects
the wrong prefix. Rejected: auto-increment integers (guessable), UUIDv7 (embeds creation time),
integer keys plus a separate public ID (two IDs per record for no gain at this scale).

Unguessable IDs are a second layer only; hard rule 5 (owner scoping) is the access control.

### Widget contract

Every widget provides: ID, name, config schema with a version number, a function to upgrade
older saved config, server-side render, optional data endpoint, optional JS/CSS, refresh
interval. Built-in widgets are Go packages registered at compile time. Community drop-in
packages (chunk 9) plug into the same contract: a folder with a manifest, an `html/template`,
optional JS and a config schema, installed by an admin. Outside data goes through a server
proxy limited to domains the manifest declares. The contract is unstable until chunk 9 ships,
then versioned.

Open for chunk 9: trust model for community widget JS (admin-installed with a warning, like
browser extensions, versus sandboxed iframes).

### Data model

Every table except `users` carries a `user_id`. Primary keys are the prefixed random IDs.

```
users (… timezone NULL = follow device), passkeys, sessions, invites, api_tokens,
widget_instances (user_id, type, position, config JSON, config_version),
bookmarks, read_later_items, audit_events
```

### Audit trail (`internal/audit`, chunk 3)

`audit_events`: actor user ID, action, target type and ID, outcome (success/failure), UTC time.
**IDs only, never content**: "bookmark `bm_…` deleted", not its title or URL.

- **Recorded:** sign-ins (success and failure), passkeys added/removed, sessions revoked, API
  tokens created/revoked/used, invites issued/redeemed, admin actions on users, auth mode and
  config at startup, creating and deleting user data.
- **IP addresses** are stored for sign-in events only, and deleted after 30 days regardless of
  the retention setting.
- **Retention** is configurable: `DRADIS_AUDIT_RETENTION=30d|1y|forever` (default `1y`). Old
  entries are pruned by a background job.
- **Append-only in the app:** no code path edits or deletes entries except retention pruning.
  Not tamper-proof against someone with shell access to the server, and not meant to be.
- **Visibility:** each user sees their own entries. Admins see security events (sign-ins,
  invites, tokens) for all users, but not other users' data actions.

### Logging

Private data: bookmark and read-later URLs, titles and excerpts; tokens, session IDs, invite
links; passkey data; usernames and display names. Read-later URLs are effectively browsing
history.

- **Request logs:** method, route pattern (`/w/{id}/data`, not the actual path), status,
  duration. Never query strings (the bookmarklet save page carries URL and title there),
  headers, bodies or client IPs. Non-standard methods are logged as `OTHER`, since the method
  is client-controlled text.
- **Redacting types** (`internal/logging`):
  - `Secret` for tokens, session IDs and invite/setup links: redacted in slog, every `fmt`
    verb, JSON, and even when nested in a struct printed with `fmt`. The value is only
    available through an explicit `Reveal()`.
  - `UserURL` for saved URLs: redacted in slog. It stays a plain string so it can be rendered
    back to its owner, so `fmt` prints it in full; it must never go into an error message.
- **Errors:** Go's `*url.Error` and network errors include the URL; `internal/fetch` strips it
  before an error can reach a log.
- **Server internals:** `net/http`'s own error log (which quotes client addresses and panic
  values) is replaced by one fixed message. Handler panics are recovered by middleware and
  logged with the route and the stack's function names and lines: never the panic value or
  argument values. Template render failures log
  only the template name, because execution errors can quote page data.
- **Format:** JSON lines on stderr, timestamps in UTC.
- **Canary test:** every request flow runs with distinctive canary values; the build fails if
  any appears in log output or the audit table.

### Read-later capture

Best source first:

1. **Client-sent:** the Shortcut / bookmarklet / extension sends URL, title, excerpt, preview
   image and favicon. The browser has already got past bot checks, logins and paywalls.
2. **Server fallback fetch** through `internal/fetch` for anything missing.
3. **Generated fallback:** letter icon, no preview image.

Clients:

- **iOS Shortcut:** share-sheet "Run JavaScript on Web Page" reads `og:` tags and the favicon
  URL. First version sends text plus image URLs; downloading images on the phone comes later.
- **Bookmarklet:** opens a small DRADIS window with the data in the URL; the user confirms the
  save there. It uses the session cookie, so it never contains an API token. (Calling DRADIS
  directly from the page fails on many sites' CSP.)
- **Browser extension:** later, optional companion project.

### Outbound fetching (`internal/fetch`)

All server-side fetches go through one hardened client:

- Destination addresses are checked **at connection time** (`net.Dialer.Control`), so DNS
  answers can't change between check and connect. Blocked: private, loopback, link-local,
  Tailscale CGNAT (`100.64.0.0/10`), IPv6 unique-local (`fc00::/7`), link-local (`fe80::/10`),
  IPv4-mapped IPv6 forms of all of these, and the unspecified addresses.
- Proxy environment variables (`HTTP_PROXY` etc.) are ignored.
- Limited redirects (each re-checked), timeouts, maximum response size, expected content types.
- Errors are stripped of URLs before returning (see Logging).

### Images (`internal/images`)

- Accept PNG, JPEG, GIF. Check dimensions before decoding (decompression bombs). Decode and
  re-encode every image to strip metadata and defeat disguised files. Animated GIFs keep only
  the first frame.
- **SVG favicons are rasterised to PNG** (64 px and 128 px) by `resvg` compiled to WebAssembly,
  running under wazero with memory and time limits that actually cancel execution. The `.wasm`
  file is built in CI from a pinned `resvg` release and its checksum committed; contributors
  don't need Rust. The original SVG is never stored or served. Failure falls back to the letter
  icon.
- Serve stored images with `X-Content-Type-Options: nosniff` and a sandboxing CSP.

### Security defaults

- Session cookies: `HttpOnly`, `Secure`, `SameSite=Lax`, `Path` = base path.
- Host and Origin checks (above).
- Strict CSP, no inline scripts, Trusted Types required; `Cross-Origin-Opener-Policy: same-origin`,
  `Permissions-Policy` denying unused features, `Referrer-Policy: no-referrer`.
- Tokens, invite links and session IDs stored only as hashes.
- Data directory created `0700`, database file `0600`; startup warns if an existing data
  directory is open to other accounts.
- Listen on `127.0.0.1` unless configured otherwise.

### Time

- **Storage:** all instants (`created_at` etc.) are stored as UTC.
- **Governing timezone:** the user's saved IANA timezone if set in settings; otherwise the
  device's timezone. The browser reports it (`Intl.DateTimeFormat().resolvedOptions().timeZone`)
  in a `tz` cookie so server-side logic can use it. With neither available (first visit), the
  server falls back to UTC and the browser corrects the display.
- **Display:** dates and times are converted to the governing timezone for display. Relative
  times ("2 hours ago") and the clock render in the browser, because server-rendered text
  would be frozen in the cached page.
- **Date-range queries:** local day boundaries are computed in the governing timezone with
  `time.Date(…, loc)` and converted to UTC instants, never by adding 24 hours, because days
  around DST changes are 23 or 25 hours long. Tested at DST transitions.
- **Travel:** with a saved preference, the dashboard keeps your home timezone while you travel;
  without one, it follows the device.

## Deployment (chunk 8)

Two supported installs, built from the same code, both documented and tested:

| Install | Good for | Notes |
|---|---|---|
| **Docker Compose** (recommended) | Isolation, one-command upgrades, the usual self-host route | Image is the bare static binary plus CA certificates. Runs as non-root with a read-only filesystem; only the data volume is writable. Example Compose file pairs it with a Tailscale or Caddy container for HTTPS. |
| **Single binary + systemd** | No Docker, small servers, Raspberry Pis | One file plus a sample service file. |

Health checks: the `Host` check has no exemptions, so container health checks use a
`dradis healthcheck` subcommand that requests `/healthz` with the configured host (the image
has no `curl` anyway).

Database connections: one SQLite file in WAL mode, opened as two pools. Writes go through a
single connection, so they queue in Go rather than fight over SQLite's lock; reads use a few
read-only connections that run alongside the writer. `synchronous=NORMAL`: never corrupts,
but a power cut or OS crash can lose the last few commits (an app crash loses nothing).
Details in `internal/store`.

Backups: `dradis backup` uses SQLite's online backup (or `VACUUM INTO`). Copying the database
file while the server runs is not safe in WAL mode.

## Alternatives rejected

| Alternative | Why it lost |
|---|---|
| Frontend framework rendering in the browser (React/Vue/Svelte) | JS bundle must load and run before anything appears; pages are mostly static HTML with small updates. |
| Preact SSR with hydration (TypeScript stack) | Ships framework JS; less mature runtime. |
| Rust (Axum) | Faster in raw terms but unmeasurable here; slower to build, fewer contributors. |
| PostgreSQL | Extra service to run and back up; SQLite handles a handful of users, and `dradis backup` produces a single-file backup. |
| Separate frontend and API services | Two deployments plus CORS; one binary is simpler to host and contribute to. |
| htmx live rendering | Needs the server for every interaction, works against offline. |
| Password login | Hashing, resets, brute-force defence; passkeys plus admin/CLI recovery are enough. |
| Network-first loading | Every load waits on the network, slowest exactly on flaky mobile connections. |
| Sanitising SVG instead of rasterising | Too many script vectors; no mature Go allowlist sanitiser for SVG. |
| oksvg for SVG rasterising | Appears unmaintained; no way to cancel a runaway conversion in-process. |
| Go `plugin` package for community widgets | Brittle, requires matching Go versions, no Windows. |
| Sequential or time-ordered IDs | Guessable, or leak creation time. |
| CAPTCHA (Turnstile) | Third-party script breaks hard rule 1; no passwords or public signup to protect. |
| Account lockout after failed sign-ins | Lets an attacker lock the owner out; throttling by IP instead. |

## Risks

| Risk | Mitigation |
|---|---|
| iOS clears offline data for home-screen apps unused for weeks, and Safari tabs clear a site's storage (worker and cache) after about 7 days of browsing without a visit | Page still loads from the server and the cache rebuilds. Tested on an iPhone in chunk 2. |
| Passkeys in iPhone home-screen apps (separate cookies, quirks) | Test on a real device in chunk 3 before building on top. |
| Cached page shows stale widgets after editing on another device | The background refresh saves the new page for the next visit; widget refresh (chunk 4) updates the page on screen within seconds. |
| A reverse proxy answers 404 while DRADIS restarts (Traefik with Docker does) | The worker reads that as "DRADIS has moved": it deletes the offline copy and unregisters. The next online visit registers it and saves the page again. Accepted; noted for chunk 8's deployment docs. |
| Cached page shown to the wrong user on a shared device | The cache is wiped on sign-in and sign-out (chunk 3) and when a refresh says "not signed in". The owner tag is only a backstop: it is compared after the saved page is already on screen. See "Cache ownership". |
| Widget contract fixed before plugins prove it wrong | Unstable until chunk 9, versioned after. |
| Self-hosters misconfigure (network mode exposed, no HTTPS) | Host/Origin checks, startup warnings, documented safe setups. |
| Private data leaks into logs as code grows | Redacting types plus the canary test in CI. |
| resvg WASM supply chain or startup cost | Built in CI from a pinned release with a committed checksum; compiled lazily on first SVG. |
| Scope creep from widget ideas | Each new widget is its own chunk behind the contract. |

## Build chunks

Each chunk ships something usable and gets its own plan when it starts. Progress and
carried-over items: [`plans/README.md`](plans/README.md).

1. **Skeleton:** Go server, SQLite, migrations runner, config, IDs, logging rules, Host check,
   security headers, server timeouts and size limits, trusted-proxy client IP,
   server-rendered page, CI, licence (AGPL-3.0).
2. **Offline shell:** service worker, cache ownership, cached last page, iPhone home-screen app.
3. **Users and passkey login:** setup link, sessions, `network` vs `passkey` modes, Origin
   check, audit trail, rate limiter.
4. **Widget contract and layout:** registry, per-user config, background refresh, clock widget,
   timezone handling.
5. **Bookmarks widget:** create/edit/delete, ordering, favicons (`internal/images`, SVG).
6. **Read-later:** scoped API tokens, endpoint, `internal/fetch`, widget, iOS Shortcut,
   bookmarklet.
7. **Admin and invites:** activation links, passkey recovery links, user management.
8. **Deployment:** Docker image and Compose examples, systemd, Caddy/Tailscale guides,
   `dradis backup`.
9. **Drop-in widget packages:** the plugin system.
