# DRADIS

A self-hosted, private start page for desktop and phone: bookmarks, a read-later list and
small widgets, served by one Go binary with one SQLite file, and working offline.

**Status: pre-alpha.** It serves a placeholder page; users, bookmarks, read-later and widgets
are being built in chunks (see the end of [`docs/design.md`](docs/design.md)). Not ready to
use yet.

## Principles

- **Nothing loads from outside DRADIS** in the browser: no CDNs, fonts or third-party
  scripts. Third-party data is fetched by the server and sent on as data.
- **HTML is never rendered from data**, on the server or in the browser.
- **Private data is never logged**, and every user's data is visible only to them.
- **IDs in URLs are random**, not sequential.

The full rules and the reasons for them are in [`docs/design.md`](docs/design.md).

## Run it

Needs [Go](https://go.dev/dl/) (the version in `go.mod`).

```sh
go run ./cmd/dradis serve
```

Then open <http://127.0.0.1:8080/>. Logs are JSON lines on stderr; stop with Ctrl-C.

Or build a binary with `make build` and run `./dradis serve`.

### Configuration

Environment variables, all optional:

| Variable | Default | Meaning |
|---|---|---|
| `DRADIS_LISTEN` | `127.0.0.1:8080` | Address to listen on. |
| `DRADIS_DATA_DIR` | `./data` | Where the database lives. Created with mode `0700`; startup warns if an existing one is open to other accounts. |
| `DRADIS_BASE_URL` | `http://127.0.0.1:8080` | The URL people use to reach DRADIS. Requests for any other host get 421. |
| `DRADIS_TRUSTED_PROXIES` | none | Comma-separated IPs or CIDRs of reverse proxies whose `X-Forwarded-For` is believed. |

DRADIS can run at the root of its own (sub)domain or under a path on a shared one:

```sh
DRADIS_BASE_URL=http://127.0.0.1:8080/dradis go run ./cmd/dradis serve
# then open http://127.0.0.1:8080/dradis/
```

Behind a reverse proxy, pass the path through unchanged (don't strip `/dradis`). A sub-path
shares its origin with everything else on that host; see "Base URL and sub-paths" in the
design doc before choosing it.

### Offline and the home screen

DRADIS keeps a copy of its home page in the browser (a service worker), so it opens instantly
and still opens with no connection. Each visit shows the saved copy and fetches a fresh one
for next time.

- **HTTPS is needed** away from localhost: browsers only run service workers (and, later,
  passkeys) on `https://` or on `localhost`/`127.0.0.1`. Over plain `http://` to another
  address DRADIS still works, just not offline.
- **On an iPhone or iPad:** open DRADIS in Safari, then Share > Add to Home Screen. It opens
  full-screen and works offline once it has loaded online. iOS may clear the saved copy of an
  app or site that hasn't been used for a while; it rebuilds on the next online visit.
- **Removing it from a browser** (after trying DRADIS at a test address, say): delete the
  site's data. Chrome: DevTools > Application > Storage > Clear site data. Safari: Settings >
  Privacy > Manage Website Data. Firefox: Settings > Privacy & Security > Cookies and Site
  Data > Manage Data. If an address starts returning 404 or 410 (DRADIS moved to another
  path or host), the saved copy deletes itself on the next visit there. An old hostname that
  still reaches DRADIS gets a 421 instead, which keeps the saved copy: clear it by hand.

## Develop

`make check` runs `gofmt`, `go vet`, `golangci-lint`, `actionlint`, a `go.mod` tidiness check,
the Go tests with the race detector and the JavaScript tests, the same as CI. You need:

- Go, of the version in `go.mod`.
- A C compiler for the race detector (Xcode Command Line Tools on macOS, `gcc` on Linux).
- Node, of the major version in `.node-version`, for the service worker's tests. No npm
  packages are installed.

The first run downloads the pinned dev tools.

```sh
make check
make vuln    # scan dependencies for known vulnerabilities (needs the network)
make fmt     # format everything
```

Read [`AGENTS.md`](AGENTS.md) before contributing: it has the working rules for people and
coding agents alike. Work is planned in [`docs/plans/`](docs/plans/).

## Licence

[AGPL-3.0](LICENSE).
