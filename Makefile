# Developer commands. `make check` is what CI runs; run it before every commit.

.PHONY: check fmt-check vet lint actionlint tidy-check test test-js vuln fuzz build-nocgo fmt build

# Each dev tool is pinned in its own module, tools/<name>/go.mod, so its dependencies never
# affect DRADIS's module graph or another tool's (golangci-lint and actionlint need
# incompatible versions of a YAML library). Run one with $(call tool,<name>).
tool = go tool -modfile=tools/$(1)/go.mod $(1)
# Only directories holding a go.mod, so a stray file under tools/ can't break tidy-check.
TOOL_DIRS = $(patsubst %/go.mod,%,$(wildcard tools/*/go.mod))

check: fmt-check vet lint actionlint tidy-check test test-js

# gofmt -l always exits 0, so fail if it lists any file.
fmt-check:
	@unformatted="$$(gofmt -l .)"; \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt needed (run make fmt):"; echo "$$unformatted"; exit 1; \
	fi

vet:
	go vet ./...

# golangci-lint, configured in .golangci.yml; it includes staticcheck.
lint:
	$(call tool,golangci-lint) run ./...

# Checks the GitHub Actions workflows (syntax, expressions, action inputs).
actionlint:
	$(call tool,actionlint)

# Fails if go.mod or go.sum (DRADIS's or any tool's) don't match what the code needs.
tidy-check:
	go mod tidy -diff
	@for dir in $(TOOL_DIRS); do (cd $$dir && go mod tidy -diff) || exit 1; done

# -race needs cgo and a C compiler (Xcode Command Line Tools on macOS).
test:
	go test -race ./...

# The service worker's tests (assets/*_test.mjs), with Node's built-in test runner and no npm
# packages. The Node version CI uses is in .node-version.
test-js:
	@command -v node >/dev/null 2>&1 || { \
		echo "node not found: install Node (major version in .node-version) to run the"; \
		echo "JavaScript tests"; exit 1; }
	node --test 'assets/*_test.mjs'

# Not part of check: it downloads the Go vulnerability database, and check works offline.
vuln:
	$(call tool,govulncheck) ./...

# Runs each fuzz target for FUZZTIME (`make fuzz FUZZTIME=5m`); `make test` already runs their
# seed inputs. go test fuzzes one target per run, so each is listed. A failure saves the input
# under testdata/fuzz/: commit it, so it becomes a permanent seed, and fix the bug.
FUZZTIME ?= 30s
FUZZ = go test -run '^$$' -fuzztime $(FUZZTIME) -fuzz
fuzz:
	$(FUZZ) '^FuzzLoad$$' ./internal/config
	$(FUZZ) '^FuzzCanonicalHost$$' ./internal/config
	$(FUZZ) '^FuzzClientIP$$' ./internal/web
	$(FUZZ) '^FuzzParse$$' ./internal/id

# The release binary needs no C compiler (modernc.org/sqlite is pure Go). Since `test` uses
# cgo for -race, this is what proves it.
build-nocgo:
	CGO_ENABLED=0 go build -o /dev/null ./cmd/dradis

fmt:
	gofmt -w .

build:
	go build -o dradis ./cmd/dradis
