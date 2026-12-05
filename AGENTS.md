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
`text/template`, JS HTML sinks, non-relative CSS URLs). If it fails, fix the code; exceptions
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
- **Conventions:** handle every error explicitly (no empty error branches); name repeated or
  meaningful literals as constants, with a comment saying where the value came from; early
  returns over nesting; comment *why*, not *what*; lines up to 100 characters.
- **Time:** store instants as UTC; see the Time section of `docs/design.md` before writing
  anything date-related.

## Commands

```sh
make check        # gofmt, go vet, staticcheck, go.mod tidiness, go test -race: before every
                  # commit; CI runs the same
make vuln         # govulncheck (needs the network); CI runs it
make build-nocgo  # proves the binary builds without a C compiler; CI runs it
make fmt          # gofmt -w .
make build        # ./dradis
```

`-race` needs a C compiler (Xcode Command Line Tools on macOS). Dev tools (`staticcheck`,
`govulncheck`) are pinned in `tools/go.mod`, a separate module, so their dependencies never
change DRADIS's own; `make` runs them with `go tool -modfile=tools/go.mod`. Update them with
`cd tools && go get -tool <module>@latest && go mod tidy`.

## Git

- One branch per chunk (`chunk-N-<slug>`), merged to `main` when the chunk is done.
- One commit per plan task, after its checks pass. Plan checkbox updates go in the same commit.
- [Conventional Commits](https://www.conventionalcommits.org/): `feat(store): …`, `fix(web): …`,
  `docs: …`, `chore: …`.
