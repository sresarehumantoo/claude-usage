PREFIX ?= $(HOME)/.local
BINDIR ?= $(PREFIX)/bin

.PHONY: build install uninstall clean

build:
	go build -o bin/claude-usage .

install: build
	install -Dm755 bin/claude-usage $(BINDIR)/claude-usage

uninstall:
	rm -f $(BINDIR)/claude-usage

clean:
	rm -rf bin
