package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// writeCache seeds the response cache so run never calls the API: pass a
// --max-age longer than age to use it as fresh.
func writeCache(t *testing.T, body string, age time.Duration) string {
	t.Helper()
	const token = "sk-ant-oat01-test"
	dir := t.TempDir()
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", token)
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("HOME", dir)
	t.Setenv("LocalAppData", dir)
	path := usage.CacheFile("token:" + token)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-age)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunNoLimits(t *testing.T) {
	writeCache(t, `{"limits":[]}`, 0)
	var out, errOut bytes.Buffer
	if code := run([]string{"--max-age", "1h"}, &out, &errOut); code != 0 || out.String() != "No plan limits reported\n" {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
	out.Reset()
	if code := run([]string{"--tmux", "--max-age", "1h"}, &out, &errOut); code != 0 || out.Len() != 0 {
		t.Errorf("tmux: exit %d, stdout %q", code, out.String())
	}
}

func TestStaleNote(t *testing.T) {
	now := time.Date(2026, 12, 8, 18, 0, 0, 0, time.UTC)
	err := errors.New("boom")
	for at, want := range map[time.Time]string{
		now.Add(-20 * time.Second):              "cached data from 17:59: boom",
		now.Add(-30 * time.Minute):              "cached data from 17:30 (30m ago): boom",
		now.Add(-18 * time.Hour):                "cached data from 00:00 (18h00m ago): boom",
		now.Add(-18*time.Hour - 10*time.Minute): "cached data from Mon 7 Dec 23:50 (18h10m ago): boom",
		now.Add(-50 * time.Hour):                "cached data from Sun 6 Dec 16:00 (2d2h ago): boom",
	} {
		if got := staleNote(usage.Snapshot{FetchedAt: at, Stale: true}, err, now); got != want {
			t.Errorf("got  %q\nwant %q", got, want)
		}
	}
}

func TestRunJSONRejectsInvalidCache(t *testing.T) {
	for _, body := range []string{"", "\x1b]0;title\x07{}", `{"limits":`} {
		writeCache(t, body, 0)
		var out, errOut bytes.Buffer
		if code := run([]string{"--json", "--max-age", "1h"}, &out, &errOut); code != 1 || out.Len() != 0 {
			t.Errorf("%q: exit %d, stdout %q, want 1 and nothing", body, code, out.String())
		}
	}
}

func TestRunJSONWarnsWhenStale(t *testing.T) {
	const body = `{"limits":[{"kind":"session","percent":5}]}`
	path := writeCache(t, body, 2*time.Hour)
	failed := fmt.Sprintf(`{"until":%q,"error":"usage API returned 429 Too Many Requests","count":1}`, time.Now().Add(time.Hour).Format(time.RFC3339))
	if err := os.WriteFile(path+".failed", []byte(failed), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := run([]string{"--json", "--max-age", "1m"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	if out.String() != body+"\n" {
		t.Errorf("stdout %q, want the cached body", out.String())
	}
	for _, s := range []string{"cached data from", "(2h00m ago)", "429 Too Many Requests"} {
		if !strings.Contains(errOut.String(), s) {
			t.Errorf("stderr %q lacks %q", errOut.String(), s)
		}
	}
}
