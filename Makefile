PREFIX ?= $(HOME)/.local
BINDIR ?= $(PREFIX)/bin
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

.PHONY: build install uninstall test fmt fmt-check vet lint ci clean

build:
	go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/claude-usage .

install: build
	mkdir -p $(BINDIR)
	install -m 755 bin/claude-usage $(BINDIR)/claude-usage

uninstall:
	rm -f $(BINDIR)/claude-usage

test:
	go test -race ./...

fmt:
	gofmt -s -w .

fmt-check:
	@out=$$(gofmt -s -l .); [ -z "$$out" ] || { echo "$$out"; exit 1; }

vet:
	go vet ./...

lint:
	golangci-lint run ./...
	shellcheck claude-usage.tmux

ci: fmt-check vet lint test

clean:
	rm -rf bin dist
