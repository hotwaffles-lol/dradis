# Developer commands. `make check` is what CI runs; run it before every commit.

.PHONY: check fmt-check vet lint tidy-check test vuln build-nocgo fmt build

# Dev tools are pinned in their own module so their dependencies never affect DRADIS's own
# module graph (see tools/go.mod).
TOOL = go tool -modfile=tools/go.mod

check: fmt-check vet lint tidy-check test

# gofmt -l always exits 0, so fail if it lists any file.
fmt-check:
	@unformatted="$$(gofmt -l .)"; \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt needed (run make fmt):"; echo "$$unformatted"; exit 1; \
	fi

vet:
	go vet ./...

lint:
	$(TOOL) staticcheck ./...

# Fails if go.mod or go.sum (either module) don't match what the code needs.
tidy-check:
	go mod tidy -diff
	cd tools && go mod tidy -diff

# -race needs cgo and a C compiler (Xcode Command Line Tools on macOS).
test:
	go test -race ./...

# Not part of check: it downloads the Go vulnerability database, and check works offline.
vuln:
	$(TOOL) govulncheck ./...

# The release binary needs no C compiler (modernc.org/sqlite is pure Go). Since `test` uses
# cgo for -race, this is what proves it.
build-nocgo:
	CGO_ENABLED=0 go build -o /dev/null ./cmd/dradis

fmt:
	gofmt -w .

build:
	go build -o dradis ./cmd/dradis
