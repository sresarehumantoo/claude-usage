package main

import (
	"bytes"
	"strings"
	"testing"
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
