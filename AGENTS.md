# Working on DRADIS

Guidance for AI agents and human contributors. DRADIS is a self-hosted, offline-first personal
start page: one Go binary, one SQLite file, server-rendered HTML.

- **Architecture and decisions:** [`docs/design.md`](docs/design.md). Read it before changing
  anything structural.
- **Where things stand:** [`docs/plans/README.md`](docs/plans/README.md): status of every
  chunk, how to start the next one, and open items carried over. Start there.

## Documentation lives with the code, and stays current

Every change updates the documentation it affects **in the same commit**. A stale comment is
worse than none, because people trust it.

Where documentation goes (one place per fact; link instead of repeating):

| What | Where |
|---|---|
| What a package does, its guarantees, how to call it | Go package doc comment (`// Package x …`) and doc comments on exported identifiers |
| Rules for changing code in one directory that don't fit in package docs | `AGENTS.md` in that directory (with a `CLAUDE.md` containing only `@AGENTS.md`) |
| Project-wide working rules | This file |
| Architecture, cross-cutting decisions, rejected alternatives | `docs/design.md` |
| What DRADIS is, how to install and run it | `README.md` |
| Plan for a chunk of work, and how it actually went | `docs/plans/` |
| Chunk status, carried-over items | `docs/plans/README.md` |

When you change behaviour, check each layer above for anything now wrong: doc comments on the
code *and its callers*, the nearest `AGENTS.md`, `docs/design.md`, `README.md`. Delete text that
describes behaviour that no longer exists rather than making it vaguer. If you find a reference
you can't verify, flag it instead of guessing.

Add a directory `AGENTS.md` only when there are real rules for that area. Don't create empty
or boilerplate ones.

## Hard rules

These are summarised from [`docs/design.md#hard-rules`](docs/design.md#hard-rules), which is the
source of truth:

1. Nothing loads from outside DRADIS in the browser. No CDNs or third-party requests.
2. Never render HTML that comes from data. No `template.HTML`-style types, no `text/template`,
   no `innerHTML`.
3. Client-supplied data is untrusted.
4. Private data is never logged.
5. Every user-data lookup is scoped to its owner.
6. IDs in URLs are unguessable (`internal/id`).

Rules 1 and 2 are checked across the repo by `internal/policy` (trusted template types,
`text/template`, JS HTML sinks, CSS `url()` and `@import`). If it fails, fix the code; exceptions
need the maintainer's approval.

## How work is done

- Work happens in **chunks** (listed at the end of `docs/design.md`), each with its own plan.
  One task at a time; tick its checkbox in the plan when its verification passes, and note
  anything that differed from the plan.
- If a task turns out bigger than planned, or the plan is wrong, stop and amend the plan rather
  than diverging silently.
- After each task, report what changed and what was checked, and wait for the maintainer
  before starting the next.
- **Tests first** for anything with logic. After a test passes, break the code on purpose and
  confirm the test fails, so you know it tests what it claims. Do one break at a time, back
  up the file first, restore it after, and confirm the tree is clean (`git diff`) before the
  next break; stacked breaks give misleading results.
- **Dependencies:** standard library first. The approved third-party modules are listed in
  `docs/design.md`; anything else needs the maintainer's approval before it's added.
- **Conventions:** see [Go conventions](#go-conventions) below. In short: handle every error
  explicitly; name repeated or meaningful literals as constants, with a comment saying where
  the value came from; early returns over nesting; comment *why*, not *what*; lines up to
  100 characters.
- **Time:** store instants as UTC; see the Time section of `docs/design.md` before writing
  anything date-related.

## Go conventions

Each rule says how it is checked: **(lint: x)** means `make check` fails via that
`golangci-lint` linter (config in `.golangci.yml`); **(review)** means people check it. A
`//nolint` exception must name the linter and give a reason, and needs the maintainer's
approval.

### Structure

- `cmd/dradis` is wiring only: parse arguments, load config, open the store, start the
  server, handle signals. Logic goes in `internal/`. (review)
- Everything else is under `internal/`. No `pkg/` directory: nothing here is a library for
  other projects. (review)
- Packages are organised by feature (`store`, `web`, later `auth`, `widgets/bookmarks`), not
  by layer. No `util`, `helpers`, `common`, `models` or `types` packages: put code in the
  package that owns the concept. (review)
- Package names are short, lowercase, singular, with no underscores, and don't repeat in
  their contents: `store.Open`, not `store.OpenStore`; `id.New`, not `id.NewID`. (review)
- Dependencies point one way: `cmd/dradis` → `internal/web` → feature packages →
  `internal/store`. `assets`, `internal/config`, `internal/id` and `internal/logging` import
  nothing from DRADIS. No import cycles (the compiler enforces that); if two packages need each
  other, the shared part belongs in a third. (review)
- One concept per file, named after it (`clientip.go`), with its tests beside it
  (`clientip_test.go`). The package doc comment goes in one file: the package's main file,
  or `doc.go` when there's no obvious main file or the doc is long.
  (review)
- Interfaces are small and declared by the code that uses them (`web.Pinger`), not next to
  the implementation. Constructors (`NewX`) return concrete types. Don't add an interface
  until there is a second implementation or a test needs a seam. (review)
- Exported identifiers have doc comments starting with their name. (lint: revive)

### How we write Go

- **Errors.** Handle every error: return it, or handle it and say why. (lint: errcheck)
  Discarding one with `_ =` needs a comment saying why. (review: errcheck allows `_ =`) Add
  context when returning: `fmt.Errorf("open database: %w", err)`: lowercase, no trailing
  punctuation (lint: revive, staticcheck), `%w` so callers can inspect it (lint: errorlint).
  Compare with `errors.Is`/`errors.As`, never `==` or type assertions. (lint: errorlint)
  Handle an error once: log it *or* return it, not both. (review) Sentinel errors are
  package-level `var ErrX = errors.New(...)`. (review)
- **Panics** are for programmer errors at start-up only (`MustPrefix`, `regexp.MustCompile`
  on a constant). Never panic on bad input, I/O or anything a user can cause. (review)
- **Context.** Any function that does I/O takes `ctx context.Context` as its first
  parameter, and passes it on. Handlers use `r.Context()`. Never store a context in a
  struct. (lint: noctx for HTTP requests; review otherwise)
- **Concurrency.** Every goroutine has a clear owner and a way to stop (context
  cancellation or a closed channel). No fire-and-forget goroutines in handlers. Shared
  state is guarded by a mutex in the type that owns it; no package-level mutable state.
  Tests run with `-race`. (lint: gochecknoglobals; review)
- **Logging.** Only through the injected `*slog.Logger`, never the `log` package or
  `fmt.Print*` (lint: forbidigo), and never anything from a request, hard rule 4 (review,
  plus the log canary test in `internal/web`).
- **SQL** lives only in `internal/store` (review). Always `?` placeholders, never string
  building (lint: gosec). Close rows and check `rows.Err()` (lint: rowserrcheck,
  sqlclosecheck). Every query on user data filters by owner, hard rule 5 (review).
- **HTTP.** Routes go on the server's own `http.ServeMux` in `Server.routes()`. Outbound
  requests go through `internal/fetch` (chunk 6), which has timeouts and address checks.
  Close response bodies. (lint: forbidigo, bodyclose)
- **Time.** Store instants as UTC; see the Time section of `docs/design.md`. (review)
- **Tests.** Standard library `testing` only. Table-driven with `t.Run` for several cases;
  `t.TempDir()` and `t.Cleanup` for resources; `httptest` for HTTP. Never `time.Sleep` to
  wait for something: wait on a channel with a timeout. After a test passes, break the code
  on purpose and confirm it fails. Fuzz tests (`FuzzX`) for parsers of untrusted input; add
  each new target to `make fuzz` in the `Makefile`.
  (review; lint: depguard bans test frameworks)
- **JavaScript tests** use Node's built-in `node:test` and `node:assert` only, no npm
  packages and no `package.json`. They live beside the code in `assets/` as `*_test.mjs`,
  outside the embedded `static/` and `templates/` directories, so they're never served.
  `make test-js` runs them, as part of `make check`. (review)
- **Generics** only for code that is genuinely identical across several types. Never add a
  type parameter in case it's needed later. (review)

### Features to avoid

| Avoid | Instead / why | Checked by |
|---|---|---|
| `init()` functions | Explicit setup called from `main` or a constructor; `init` runs hidden, in an order that's hard to see | lint: gochecknoinits |
| Mutable package-level variables | Fields on a type, passed in. Allowed by the linter: compiled regexes, sentinel errors, `//go:embed` variables. Lookup tables become a `switch` in a function (`config.defaultPort`) | lint: gochecknoglobals |
| Dot imports; blank imports | Blank import only to register the SQLite driver in `internal/store` | lint: revive (dot imports, and blank imports need a comment); review (only the driver) |
| `reflect`, `unsafe`, cgo, `//go:linkname` | Plain typed code; cgo would break the no-C-compiler build | lint: depguard; `make build-nocgo` |
| Naked returns; named results | Named results only for the deferred-error pattern (`apply` in `internal/store/migrate.go`) | lint: revive (naked returns); review |
| `any` in a function signature | A concrete type or a small interface. Exception: recovered panic values, which are `any` by nature | review |
| Embedding a struct in an exported type to "inherit" methods | A named field; embedding is fine for wrappers like `statusRecorder` | review |
| `http.DefaultClient`, `http.Get`/`Post`/`Head`, `http.ListenAndServe`, `http.Handle`/`HandleFunc`, `http.DefaultServeMux` | No timeouts, or global state. Use `web.NewHTTPServer`, the server's mux, `internal/fetch` | lint: forbidigo |
| `math/rand` | `crypto/rand` (`internal/id`). `math/rand/v2` only for non-security jitter, marked `//nolint:gosec // <why it's not security-sensitive>` | lint: depguard, gosec |
| `log.Fatal*`, `log.Print*`, `fmt.Print*`, `os.Exit` outside `main` | Return errors up to `main`; log with slog | lint: forbidigo |
| `io/ioutil` | `io` and `os` (deprecated since Go 1.16) | lint: depguard, staticcheck |
| `text/template`, `template.HTML` and other trusted types | Hard rule 2 | `internal/policy` |
| Third-party test, web, ORM or logging libraries | Standard library; dependencies need approval | lint: depguard |

## Commands

```sh
make check        # gofmt, go vet, golangci-lint, actionlint, go.mod tidiness,
                  # go test -race, JS tests: before every commit; CI runs the same
make test-js      # the service worker's tests, with Node's built-in test runner
make vuln         # govulncheck (needs the network); CI runs it
make fuzz         # run every fuzz target for FUZZTIME (default 30s); seeds run in check
make build-nocgo  # proves the binary builds without a C compiler; CI runs it
make fmt          # gofmt -w .
make build        # ./dradis
```

`-race` needs a C compiler (Xcode Command Line Tools on macOS). `make test-js` needs Node, of
the major version in `.node-version`. Each dev tool is pinned in its
own module, `tools/<name>/go.mod`, so its dependencies never change DRADIS's or another
tool's; `make` runs it with `go tool -modfile=tools/<name>/go.mod <name>`. Update one with
`cd tools/<name> && go get -tool <module>@latest && go mod tidy`. To add a tool, create
`tools/<name>/` the same way (the directory name must match the command name).

## Git

- One branch per chunk (`chunk-N-<slug>`), merged to `main` when the chunk is done.
- One commit per plan task, after its checks pass. Plan checkbox updates go in the same commit.
- [Conventional Commits](https://www.conventionalcommits.org/): `feat(store): …`, `fix(web): …`,
  `docs: …`, `chore: …`.
