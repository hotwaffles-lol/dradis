# Developer commands. `make check` is what CI runs; run it before every commit.

.PHONY: check fmt-check vet test fmt build

check: fmt-check vet test

# gofmt -l always exits 0, so fail if it lists any file.
fmt-check:
	@unformatted="$$(gofmt -l .)"; \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt needed (run make fmt):"; echo "$$unformatted"; exit 1; \
	fi

vet:
	go vet ./...

# -race needs cgo and a C compiler (Xcode Command Line Tools on macOS).
test:
	go test -race ./...

fmt:
	gofmt -w .

build:
	go build -o dradis ./cmd/dradis
