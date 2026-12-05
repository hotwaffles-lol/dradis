# Chunk 1c: Go conventions and enforcement

A second hardening chunk before chunk 2, agreed with the maintainer on 2026-12-05.

## Goal

DRADIS has written rules for how Go code is structured and which language features to avoid,
in `AGENTS.md`, and every rule a tool can check is enforced by `make check` and CI:
`golangci-lint` (which replaces standalone `staticcheck`) with a curated config, and
`actionlint` for the workflow file. Parsers that handle untrusted input have fuzz tests.

## Non-goals

- No behaviour changes. Code changes are limited to what the new linters flag; if fixing a
  finding would change behaviour, stop and ask.
- No `gofumpt`/`goimports`, pre-commit hooks or coverage gates (discussed and rejected:
  marginal over `gofmt`, CI covers hooks, gates reward tests written for a number).
- No fuzzing of code that doesn't exist yet (read-later capture is chunk 6).

## Approach

- **Rules live in a "Go conventions" section of `AGENTS.md`**, because agents load that file
  every session and it is the home for project-wide working rules. Each rule that a linter
  enforces names the linter, so a failing check points back to the reason. Sections:
  structure (packages, files, dependency direction, interfaces), how we write Go (errors,
  context, concurrency, tests, SQL, HTTP), and features to avoid. Generics: allowed only
  for code that is genuinely identical across types, never speculatively.
- **`golangci-lint` v2**, pinned in `tools/golangci-lint/go.mod` (one module per tool; see
  task 2), config in `.golangci.yml`. It runs
  `staticcheck` itself, so the standalone tool is removed. Enabled beyond the defaults:
  `errorlint`, `lll` (100), `depguard` (the approved modules in `docs/design.md`),
  `forbidigo` (the banned identifiers below), `gosec`, `rowserrcheck`, `sqlclosecheck`,
  `bodyclose`, `noctx`, `revive` (exported doc comments, naked returns, dot imports),
  `misspell`, `gochecknoinits`, `gochecknoglobals` (with the existing compiled-regex and
  sentinel-error globals allowed by pattern). Exceptions in code use `//nolint:<linter> //
  reason`, and the config requires both the linter name and the reason.
- **`forbidigo` bans:** `http.DefaultClient`, `http.DefaultServeMux`, `http.Handle`,
  `http.HandleFunc`, `http.ListenAndServe`, `http.Get`/`Post`/`Head`, `log.Fatal*`,
  `log.Print*` (outside `internal/web/limits.go`, which builds the server's error log),
  `os.Exit` outside `cmd/`, `fmt.Print*`, `math/rand` imports (via `depguard`), `ioutil`,
  `reflect` and `unsafe` (via `depguard`).
- **`actionlint`**, pinned in `tools/actionlint/go.mod`, runs in `make check` against
  `.github/workflows/`.
- **Fuzz tests** with Go's built-in fuzzing (standard library, no dependency). Seed corpora
  run as ordinary tests in `make check`; `make fuzz` runs each target for `FUZZTIME`
  (default 30 s) on demand. Targets and properties:
  - `config.Load` base URL and listen address: never panics; an accepted base URL
    re-parses to itself (normalisation is stable).
  - `config.CanonicalHost`: idempotent.
  - `ClientIPResolver.ClientIP` with arbitrary `X-Forwarded-For`: never panics; the result
    is the peer or an address that appears in the header.
  - `id.Parse`: never panics; anything accepted has the prefix and length; every `id.New`
    output parses.

## Tasks

- [x] 1. Write the "Go conventions" section — `AGENTS.md`  (standard)
      Verify: every rule is either tagged with the linter that enforces it (task 2) or
      marked "review" (checked by people); nothing contradicts `docs/design.md` or the
      directory `AGENTS.md` files; lines ≤ 100.
      Decided during the task: the existing "Conventions" bullet now links to the new
      section. The "Features to avoid" table's rows run past 100 characters (Markdown table
      rows can't wrap; `docs/design.md` already has such rows). `log.New` (used for the
      server's error log) isn't banned, only `log.Print*`/`Fatal*`/`Panic*`, so
      `internal/web/limits.go` needs no exception.
- [x] 2. `golangci-lint` replaces `staticcheck`: `tools/go.mod`, `.golangci.yml`, `Makefile`
      `lint`, fix findings — `tools/`, `.golangci.yml`, `Makefile`, `docs/design.md`
      (approved dev tools), `README.md`, `AGENTS.md` (commands)  (standard)
      Verify: `make check` passes; `staticcheck` is gone from `tools/go.mod`; one deliberate
      violation per enabled custom rule (an unchecked error, `http.DefaultClient`, an
      `init()`, a 101-character line, an unapproved import, `math/rand`) each fails `make
      lint`, one at a time. If the linters report more than ~20 findings, stop and report
      before fixing.
      Decided during the task:
      - **One module per tool** (`tools/<name>/go.mod`), the plan's fallback: actionlint
        wouldn't build in the shared module, because golangci-lint pulls in a newer,
        incompatible version of a YAML library. `make` runs tools with
        `$(call tool,<name>)`; `tidy-check`, CI caching and Dependabot cover `tools/*`.
      - **Findings:** 15 in app code, all fixed without behaviour changes. `store.Open` takes a
        `ctx`; `net.ListenConfig.Listen` takes `run`'s ctx; the `defaultPorts` and
        `standardMethods` maps became switch functions; `assets.Templates`/`Static` became
        functions; doc comments on `Secret`/`UserURL` methods; `%w` for the rollback error;
        `errors.Is` for `http.ErrAbortHandler`. One `//nolint:gosec` in `store.Open` (file
        path from operator config, not request data): **needs the maintainer's approval**.
      - **Tests** (maintainer's choice, "same rules, narrow carve-outs"): 42 context-less calls
        now pass `t.Context()` (the first count of 15 was golangci-lint hiding repeats; the
        config now reports everything), `errors.Is` for abort panics, a test HTTP client with
        a timeout. Carve-outs in `.golangci.yml`: errcheck for `Close`/`Rollback` in tests,
        and gosec in tests.
      - Breaks, one at a time: unchecked error, `http.DefaultClient`, `init()`, a
        101-character line, an unapproved module, `math/rand`, a mutable global; each caught
        by the expected linter. `math/rand/v2` passes depguard but gosec flags it as weak
        randomness; the rule in `AGENTS.md` now asks for a `//nolint:gosec` with a reason.
- [x] 3. `actionlint` in `make check` — `tools/go.mod`, `Makefile`  (simple)
      Verify: passes on `ci.yml`; a misspelled key in a scratch copy of the workflow fails.
      Decided during the task: passes on `ci.yml` (and `dependabot.yml` isn't a workflow, so
      it isn't checked). A copy with `runs-on` misspelled failed with "\"runs-on\" section
      is missing". The first push to GitHub is still the only test that the pinned action
      SHAs exist.
- [x] 4. Fuzz tests and `make fuzz` — `internal/config/`, `internal/web/clientip_test.go`,
      `internal/id/id_test.go`, `Makefile`, `AGENTS.md`  (standard)
      Verify: `make check` runs the seeds; `make fuzz FUZZTIME=10s` runs every target
      without failures; for each target, a deliberate break (e.g. `CanonicalHost` not
      lowercasing an IPv6 zone) is found by the fuzzer or a seed.
      Decided during the task: `make fuzz` lists one `go test -fuzz` line per target (go
      test fuzzes one target per run). `FuzzParse` also checks accepted IDs use only the
      base32 alphabet; without that, a break that dropped the regex passed. 10 s per target
      found nothing. Breaks, each caught within 20 s: `CanonicalHost` not lowercasing,
      normalised base URL gaining a trailing `:`, `ClientIP` returning an invented address
      for a malformed entry, `Parse` checking length but not characters.

## Risks

- **Tool dependency conflicts in `tools/go.mod`.** `golangci-lint` and `govulncheck` both
  depend on `golang.org/x/tools`; one version must suit both. Warning sign: a tool fails to
  build or misbehaves. Fallback: one modfile per tool (`tools/golangci-lint/go.mod`).
  `golangci-lint`'s docs prefer a binary install over `go tool`; the separate module is
  what makes `go tool` safe here.
- **Linter noise.** Some linters (`gosec`, `gochecknoglobals`) flag idiomatic code. Each
  exclusion goes in `.golangci.yml` with a comment saying why, not as blanket disables.
- **Rules that drift from code.** Mitigated by tagging each rule with its enforcing linter.

## Decisions

Agreed with the maintainer on 2026-12-05:

- `golangci-lint` v2 replaces standalone `staticcheck`; `actionlint` added. Both approved as
  dev tools.
- Generics allowed when justified, never speculatively.
- Separate chunk 1c on branch `chunk-1c-conventions`, merged before chunk 2.
- Fuzz tests for the untrusted-input parsers now.
- Run all four tasks straight through and report once (one commit per task still).

## Open questions

None.

## Outcome (2026-12-05)

Done: all four tasks checked; goal met. `make check`, `make fuzz FUZZTIME=10s` and
`make vuln` pass locally. CI still hasn't run (the repo isn't on GitHub yet).

- **Differed from the plan:** one module per tool instead of a shared `tools/go.mod`
  (actionlint and golangci-lint conflict); the linters' first count (56) hid repeats, and
  the real total was 83, mostly mechanical `t.Context()` changes in tests; tests follow the
  same rules with two carve-outs the maintainer chose.
- **Code review** found one blocking issue, fixed: `AGENTS.md` allowed package-level lookup
  tables, which `gochecknoglobals` rejects. Also fixed:
  - Rules tagged with a linter that doesn't enforce them as configured (`_ =` discards,
    blank imports outside `internal/store`, hard rule 4 in logs, SQL only in
    `internal/store`) are now tagged "review"; `%w` is credited to errorlint.
  - The `doc.go` rule contradicted `internal/web` and `internal/store`; it now says the
    package doc goes in the main file, or `doc.go` when there's no obvious one.
  - Two lint fixes had changed behaviour slightly, against this chunk's non-goals; both
    restored with a justified `//nolint:errorlint`: `Recover` matches
    `http.ErrAbortHandler` with `==`, like net/http, and the rollback error is `%v` so
    `errors.Is` sees only the migration's own error.
  - `uniq-by-line: false`, so golangci-lint reports every finding; `.editorconfig` now sets
    the tab width `lll` assumes; `TOOL_DIRS` ignores stray files under `tools/`; config
    comments corrected.
- **Needs the maintainer's approval** (`AGENTS.md`: every `//nolint` does):
  `internal/store/store.go` (`gosec`, file path from operator config),
  `internal/web/middleware.go` and `internal/store/migrate.go` (`errorlint`, above).
- **Left as is:** `FuzzLoad` and `TestLoadDefaults` depend on `internal/config/data` not
  existing as a file; `testServer` keeps a `*testing.T` rather than taking one per call.
