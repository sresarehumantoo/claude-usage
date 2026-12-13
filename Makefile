PREFIX ?= $(HOME)/.local
BINDIR ?= $(PREFIX)/bin
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
PLUGIN_BASH ?= bash

.PHONY: build install uninstall test test-plugin fmt fmt-check vet lint ci clean

build:
	go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/claude-usage .

install: build
	mkdir -p $(BINDIR)
	install -m 755 bin/claude-usage $(BINDIR)/claude-usage

uninstall:
	rm -f $(BINDIR)/claude-usage

test:
	go test -race ./...

test-plugin:
	$(PLUGIN_BASH) scripts/test-plugin.sh

fmt:
	gofmt -s -w .

fmt-check:
	@out=$$(gofmt -s -l .); [ -z "$$out" ] || { echo "$$out"; exit 1; }

vet:
	go vet ./...

lint:
	golangci-lint run ./...
	shellcheck claude-usage.tmux scripts/test-plugin.sh

ci: fmt-check vet lint test $(if $(shell command -v tmux 2>/dev/null),test-plugin)

clean:
	rm -rf bin dist
