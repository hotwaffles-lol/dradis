# Developer commands. `make check` is what CI runs; run it before every commit.

.PHONY: check fmt-check vet lint actionlint tidy-check test vuln build-nocgo fmt build

# Each dev tool is pinned in its own module, tools/<name>/go.mod, so its dependencies never
# affect DRADIS's module graph or another tool's (golangci-lint and actionlint need
# incompatible versions of a YAML library). Run one with $(call tool,<name>).
tool = go tool -modfile=tools/$(1)/go.mod $(1)
TOOL_DIRS = $(wildcard tools/*)

check: fmt-check vet lint actionlint tidy-check test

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

# Fails if go.mod or go.sum (either module) don't match what the code needs.
tidy-check:
	go mod tidy -diff
	@for dir in $(TOOL_DIRS); do (cd $$dir && go mod tidy -diff) || exit 1; done

# -race needs cgo and a C compiler (Xcode Command Line Tools on macOS).
test:
	go test -race ./...

# Not part of check: it downloads the Go vulnerability database, and check works offline.
vuln:
	$(call tool,govulncheck) ./...

# The release binary needs no C compiler (modernc.org/sqlite is pure Go). Since `test` uses
# cgo for -race, this is what proves it.
build-nocgo:
	CGO_ENABLED=0 go build -o /dev/null ./cmd/dradis

fmt:
	gofmt -w .

build:
	go build -o dradis ./cmd/dradis
