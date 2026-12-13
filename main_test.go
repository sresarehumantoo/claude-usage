package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/sresarehumantoo/claude-usage/internal/usage"
)

func TestRunVersion(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"--version"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if !strings.HasPrefix(out.String(), "claude-usage ") {
		t.Errorf("got %q", out.String())
	}
}

func TestRunBadFlag(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"--nope"}, &out, &errOut); code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
}

func TestRunScopedFlag(t *testing.T) {
	for _, v := range []string{"off", "warn", "always"} {
		var out, errOut bytes.Buffer
		if code := run([]string{"--scoped", v, "--version"}, &out, &errOut); code != 0 {
			t.Errorf("--scoped %s: exit %d: %s", v, code, errOut.String())
		}
	}
	var out, errOut bytes.Buffer
	if code := run([]string{"--scoped", "sometimes", "--version"}, &out, &errOut); code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), `invalid value "sometimes" for flag -scoped: want off, warn or always`) {
		t.Errorf("stderr %q", errOut.String())
	}
}

func TestRunTmuxWithoutLoginPrintsNothing(t *testing.T) {
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	var out, errOut bytes.Buffer
	if code := run([]string{"--tmux"}, &out, &errOut); code != 0 || out.Len() != 0 {
		t.Errorf("exit %d, stdout %q", code, out.String())
	}
}

func TestNewFetcherCachePerConfigDir(t *testing.T) {
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", "/home/alice")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	def := newFetcher("").CacheFile
	if got := newFetcher("~/.claude").CacheFile; got != def {
		t.Errorf("~/.claude and the default use different caches: %q, %q", got, def)
	}
	work := newFetcher("/home/alice/.claude-work").CacheFile
	if work == def {
		t.Error("work and default accounts share a cache")
	}
	if got := newFetcher("~/.claude-work").CacheFile; got != work {
		t.Errorf("~ not expanded: %q, want %q", got, work)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "/home/alice/.claude-work")
	if got := newFetcher("").CacheFile; got != work {
		t.Errorf("CLAUDE_CONFIG_DIR ignored: %q, want %q", got, work)
	}
	if got := newFetcher("/home/alice/.claude").CacheFile; got != def {
		t.Errorf("--config-dir does not override CLAUDE_CONFIG_DIR: %q, want %q", got, def)
	}
}

func TestNewFetcherConfigDirBeatsToken(t *testing.T) {
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "tok")
	if got, want := newFetcher("/some/dir").CacheFile, usage.CacheFile("/some/dir"); got != want {
		t.Errorf("CacheFile = %q, want %q", got, want)
	}
	if got, want := newFetcher("").CacheFile, usage.CacheFile("token:tok"); got != want {
		t.Errorf("CacheFile = %q, want %q", got, want)
	}
}
