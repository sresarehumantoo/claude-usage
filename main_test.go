package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sresarehumantoo/claude-usage/internal/usage"
)

// TestMain points every request at a dead proxy before the first one, because
// net/http reads the proxy environment only once per process.
func TestMain(m *testing.M) {
	os.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	os.Unsetenv("NO_PROXY")
	os.Unsetenv("no_proxy")
	if os.Getenv("CU_TEST_MAIN") != "" {
		main()
	}
	startRefresh = func(string, []string) error { return errors.New("tests must stub startRefresh") }
	os.Exit(m.Run())
}

func TestRunVersion(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"--version"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if !strings.HasPrefix(out.String(), "claude-usage ") {
		t.Errorf("got %q", out.String())
	}
}

func TestBuildVersion(t *testing.T) {
	old := version
	t.Cleanup(func() { version = old })
	version = "1.2.3"
	if got := buildVersion(); got != "1.2.3" {
		t.Errorf("with ldflags: got %q, want 1.2.3", got)
	}
	version = ""
	if got := buildVersion(); got != "dev" {
		t.Errorf("without ldflags: got %q, want dev, as test binaries report (devel)", got)
	}
}

func TestRunBadFlag(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"--nope"}, &out, &errOut); code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
}

func TestRunNegativeMaxAge(t *testing.T) {
	for _, args := range [][]string{{"--max-age", "-1m"}, {"--tmux", "--max-age=-1s"}} {
		var out, errOut bytes.Buffer
		if code := run(args, &out, &errOut); code != 2 || out.Len() != 0 || !strings.Contains(errOut.String(), "must not be negative") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q; want 2 and an error", args, code, out.String(), errOut.String())
		}
	}
}

func TestRunHelp(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"--help"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d", code)
	}
	help := errOut.String()
	if strings.Contains(help, "-1ns") {
		t.Errorf("help shows the internal --max-age default:\n%s", help)
	}
	for _, s := range []string{"(default 0, or 5m with --tmux, --line or --statusline, which use at least 1m)", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CONFIG_DIR", "NO_COLOR", "COLUMNS", "Keychain", "Exit status"} {
		if !strings.Contains(help, s) {
			t.Errorf("help lacks %q:\n%s", s, help)
		}
	}
}

func TestRunTmuxMaxAgeDefault(t *testing.T) {
	path := writeCache(t, `{"limits":[{"kind":"session","percent":5}]}`, 2*time.Minute)
	writeFailure(t, path, "usage API returned 500 Internal Server Error")
	var out, errOut bytes.Buffer
	if code := run([]string{"--tmux"}, &out, &errOut); code != 0 || strings.HasSuffix(strings.TrimSuffix(out.String(), "#[fg=default]"), "?") {
		t.Errorf("exit %d, stdout %q, want the 2m old cache as fresh", code, out.String())
	}
	out.Reset()
	if code := run([]string{"--tmux", "--max-age", "1m"}, &out, &errOut); code != 0 || !strings.HasSuffix(strings.TrimSuffix(out.String(), "#[fg=default]"), "?") {
		t.Errorf("--max-age 1m: exit %d, stdout %q, want the cache as stale", code, out.String())
	}
}

func TestRunTmuxMaxAgeFloor(t *testing.T) {
	for _, maxAge := range []string{"0", "30s"} {
		path := writeCache(t, `{"limits":[{"kind":"session","percent":5}]}`, 40*time.Second)
		writeFailure(t, path, "usage API returned 500 Internal Server Error")
		var out, errOut bytes.Buffer
		if code := run([]string{"--tmux", "--max-age", maxAge}, &out, &errOut); code != 0 || strings.HasSuffix(strings.TrimSuffix(out.String(), "#[fg=default]"), "?") {
			t.Errorf("--max-age %s: exit %d, stdout %q, want the 40s old cache as fresh", maxAge, code, out.String())
		}
	}
}

// TestRunPluginFlags takes the flags from claude-usage.tmux, so renaming one
// there or in run fails here instead of blanking the status bar.
func TestRunPluginFlags(t *testing.T) {
	dir := sourceEnv(t)
	fakeTmux(t, dir, "")
	reset := time.Now().Add(4*time.Hour + 10*time.Minute + 10*time.Second).UTC().Format(time.RFC3339)
	path := writeCache(t, `{"limits":[
		{"kind":"session","percent":95,"resets_at":"`+reset+`"},
		{"kind":"weekly_all","percent":85},
		{"kind":"weekly_scoped","percent":55,"scope":{"model":{"display_name":"Fable"}}}
	]}`, 10*time.Minute)
	if err := os.Rename(path, usage.CacheFile(dir)); err != nil {
		t.Fatal(err)
	}
	values := map[string][]string{
		"--tmux":           nil,
		"--max-age":        {"1h"},
		"--warn":           {"60"},
		"--crit":           {"90"},
		"--ok-color":       {"colour1"},
		"--warn-color":     {"colour2"},
		"--crit-color":     {"colour3"},
		"--dim-color":      {"colour4"},
		"--scoped":         {"always"},
		"--config-dir":     {dir},
		"--source-command": {"exit 1"},
		"--pane":           {"%3"},
	}
	plugin, err := os.ReadFile("claude-usage.tmux")
	if err != nil {
		t.Fatal(err)
	}
	var args []string
	for _, line := range regexp.MustCompile(`(cmd\+?|pane)=.*`).FindAllString(string(plugin), -1) {
		for _, flag := range regexp.MustCompile(`--[a-z-]+`).FindAllString(line, -1) {
			v, ok := values[flag]
			if !ok {
				t.Fatalf("no value to test %s with", flag)
			}
			args = append(append(args, flag), v...)
			delete(values, flag)
		}
	}
	if len(values) != 0 {
		t.Errorf("claude-usage.tmux does not pass %v", values)
	}
	var out, errOut bytes.Buffer
	code := run(args, &out, &errOut)
	want := "#[fg=colour4]5h #[fg=colour3]95% #[fg=colour4]4h10m #[fg=colour4]· #[fg=colour4]wk #[fg=colour2]85% #[fg=colour4]· #[fg=colour4]fable #[fg=colour1]55%#[fg=default]"
	if code != 0 || out.String() != want {
		t.Errorf("%q: exit %d, stderr %q\ngot  %q\nwant %q", args, code, errOut.String(), out.String(), want)
	}
}

func TestRunWithoutCacheDirDoesNotFetchWithMaxAge(t *testing.T) {
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", testToken)
	for _, v := range []string{"XDG_CACHE_HOME", "HOME", "LocalAppData"} {
		t.Setenv(v, "")
	}
	var out, errOut bytes.Buffer
	if code := run([]string{"--tmux"}, &out, &errOut); code != 0 || out.Len() != 0 {
		t.Errorf("--tmux: exit %d, stdout %q", code, out.String())
	}
	out.Reset()
	errOut.Reset()
	code := run([]string{"--max-age", "1m"}, &out, &errOut)
	if msg := errOut.String(); code != 1 || strings.Count(msg, "claude-usage:") != 1 || !strings.Contains(msg, "set HOME or XDG_CACHE_HOME") || !strings.Contains(msg, "run without --max-age") || strings.Contains(msg, "proxyconnect") {
		t.Errorf("--max-age 1m: exit %d, stderr %q; want 1, one error and no request", code, msg)
	}
}

func TestRunWithoutCacheDirSaysWhy(t *testing.T) {
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", testToken)
	for _, v := range []string{"XDG_CACHE_HOME", "HOME", "LocalAppData"} {
		t.Setenv(v, "")
	}
	var out, errOut bytes.Buffer
	run(nil, &out, &errOut)
	if msg := errOut.String(); !strings.Contains(msg, "not using the cache: no user cache directory") || !strings.Contains(msg, "proxyconnect") {
		t.Errorf("stderr %q, want the reason and a request", msg)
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
	t.Setenv("LocalAppData", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	var out, errOut bytes.Buffer
	if code := run([]string{"--tmux"}, &out, &errOut); code != 0 || out.Len() != 0 {
		t.Errorf("exit %d, stdout %q", code, out.String())
	}
}

func TestRunWithoutLoginIgnoresCache(t *testing.T) {
	for _, creds := range []string{`{}`, ""} {
		if creds == "" && runtime.GOOS == "darwin" {
			continue
		}
		runWithoutLogin(t, creds)
	}
}

// runWithoutLogin checks that an old cache is not shown when the credentials
// file holds creds, or does not exist when creds is empty.
func runWithoutLogin(t *testing.T, creds string) {
	t.Helper()
	dir, cache := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("HOME", cache)
	t.Setenv("LocalAppData", cache)
	if creds != "" {
		if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte(creds), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	path := usage.CacheFile(dir)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"limits":[{"kind":"session","percent":5}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--tmux"}, {}, {"--json"}} {
		var out, errOut bytes.Buffer
		code := run(args, &out, &errOut)
		if out.Len() != 0 || len(args) == 0 && code != 1 {
			t.Errorf("credentials %q, %v: exit %d, stdout %q, want nothing", creds, args, code, out.String())
		}
	}
}

const testToken = "sk-ant-oat01-test"

// writeCache seeds the response cache. To keep run from calling the API, pass
// a --max-age longer than age, or call writeFailure and pass any --max-age.
func writeCache(t *testing.T, body string, age time.Duration) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", testToken)
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("HOME", dir)
	t.Setenv("LocalAppData", dir)
	path := usage.CacheFile("token:" + testToken)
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

func writeFailure(t *testing.T, cache, msg string) {
	t.Helper()
	sum := sha256.Sum256([]byte(testToken))
	b := fmt.Sprintf(`{"until":%q,"error":%q,"count":1,"token":%q}`, time.Now().Add(time.Hour).Format(time.RFC3339), msg, hex.EncodeToString(sum[:8]))
	if err := os.WriteFile(cache+".failed", []byte(b), 0o600); err != nil {
		t.Fatal(err)
	}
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

func TestRunInvalidCacheShowsFetchError(t *testing.T) {
	for _, args := range [][]string{{"--json", "--max-age", "1m"}, {"--max-age", "1m"}} {
		path := writeCache(t, `{"limits":`, 2*time.Hour)
		writeFailure(t, path, "usage API returned 401 Unauthorized: the token is expired")
		var out, errOut bytes.Buffer
		if code := run(args, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "401 Unauthorized: the token is expired") {
			t.Errorf("%v: exit %d, stderr %q, want 1 and the fetch error", args, code, errOut.String())
		}
	}
}

func TestRunJSONWarnsWhenStale(t *testing.T) {
	const body = `{"limits":[{"kind":"session","percent":5}]}`
	path := writeCache(t, body, 2*time.Hour)
	writeFailure(t, path, "usage API returned 429 Too Many Requests")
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

func TestRunNoStale(t *testing.T) {
	const body = `{"limits":[{"kind":"session","percent":5}]}`
	path := writeCache(t, body, 2*time.Hour)
	writeFailure(t, path, "usage API returned 429 Too Many Requests")
	for _, args := range [][]string{{"--no-stale", "--max-age", "1m"}, {"--no-stale", "--json", "--max-age", "1m"}} {
		var out, errOut bytes.Buffer
		if code := run(args, &out, &errOut); code != 1 || out.Len() != 0 || !strings.HasPrefix(errOut.String(), "claude-usage: usage API returned 429 Too Many Requests") || strings.Count(errOut.String(), "\n") != 1 {
			t.Errorf("%v: exit %d, stdout %q, stderr %q, want 1 and only the fetch error", args, code, out.String(), errOut.String())
		}
	}
	var out, errOut bytes.Buffer
	if code := run([]string{"--no-stale", "--json", "--max-age", "3h"}, &out, &errOut); code != 0 || out.String() != body+"\n" {
		t.Errorf("within --max-age: exit %d, stdout %q, want 0 and the cached body", code, out.String())
	}
	for _, mode := range []string{"--tmux", "--line", "--statusline"} {
		var out, errOut bytes.Buffer
		if code := run([]string{"--no-stale", mode}, &out, &errOut); code != 2 || out.Len() != 0 {
			t.Errorf("%s: exit %d, stdout %q, want 2 and nothing", mode, code, out.String())
		}
	}
}

func TestNewFetcherCachePerConfigDir(t *testing.T) {
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	home := filepath.FromSlash("/home/alice")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	def := newFetcher("").CacheFile
	if got := newFetcher("~/.claude").CacheFile; got != def {
		t.Errorf("~/.claude and the default use different caches: %q, %q", got, def)
	}
	work := newFetcher(filepath.Join(home, ".claude-work")).CacheFile
	if work == def {
		t.Error("work and default accounts share a cache")
	}
	if got := newFetcher("~/.claude-work").CacheFile; got != work {
		t.Errorf("~ not expanded: %q, want %q", got, work)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude-work"))
	if got := newFetcher("").CacheFile; got != work {
		t.Errorf("CLAUDE_CONFIG_DIR ignored: %q, want %q", got, work)
	}
	if got := newFetcher(filepath.Join(home, ".claude")).CacheFile; got != def {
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

func stubRefresh(t *testing.T) *[][]string {
	t.Helper()
	var calls [][]string
	old := startRefresh
	t.Cleanup(func() { startRefresh = old })
	startRefresh = func(_ string, args []string) error {
		calls = append(calls, args)
		return nil
	}
	return &calls
}

func setStdin(t *testing.T, s string) {
	t.Helper()
	old := stdin
	t.Cleanup(func() { stdin = old })
	stdin = strings.NewReader(s)
}

const lineCache = `{"limits":[
	{"kind":"session","percent":5},
	{"kind":"weekly_all","percent":2},
	{"kind":"weekly_scoped","percent":62,"scope":{"model":{"display_name":"Fable"}}}
]}`

func TestRunLineMaxAgeDefault(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	for _, mode := range []string{"--line", "--statusline"} {
		writeCache(t, lineCache, 2*time.Minute)
		setStdin(t, "")
		calls := stubRefresh(t)
		var out, errOut bytes.Buffer
		if code := run([]string{mode}, &out, &errOut); code != 0 || out.String() != "5h 5% · wk 2%\n" || len(*calls) != 0 {
			t.Errorf("%s: exit %d, stdout %q, %d refreshes, want the 2m old cache as fresh", mode, code, out.String(), len(*calls))
		}
		out.Reset()
		if code := run([]string{mode, "--max-age", "1m"}, &out, &errOut); code != 0 || out.String() != "5h 5% · wk 2% ?\n" {
			t.Errorf("%s --max-age 1m: exit %d, stdout %q, want the cache as stale", mode, code, out.String())
		}
		if want := [][]string{{"--refresh", "--max-age", "1m0s"}}; fmt.Sprint(*calls) != fmt.Sprint(want) {
			t.Errorf("%s: refreshes %q, want %q", mode, *calls, want)
		}
	}
}

func TestRunLineMaxAgeFloor(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	for _, mode := range []string{"--line", "--statusline"} {
		writeCache(t, lineCache, 30*time.Second)
		setStdin(t, "")
		calls := stubRefresh(t)
		var out, errOut bytes.Buffer
		if code := run([]string{mode, "--max-age", "0"}, &out, &errOut); code != 0 || out.String() != "5h 5% · wk 2%\n" || len(*calls) != 0 {
			t.Errorf("%s --max-age 0: exit %d, stdout %q, %d refreshes, want the 30s old cache as fresh", mode, code, out.String(), len(*calls))
		}
	}
}

func TestRunLineStaleCacheRefreshesOnceInBackground(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	path := writeCache(t, lineCache, 10*time.Minute)
	calls := stubRefresh(t)
	for i := 0; i < 3; i++ {
		var out, errOut bytes.Buffer
		start := time.Now()
		if code := run([]string{"--line"}, &out, &errOut); code != 0 || out.String() != "5h 5% · wk 2% ?\n" {
			t.Errorf("run %d: exit %d, stdout %q, stderr %q", i, code, out.String(), errOut.String())
		}
		if d := time.Since(start); d > time.Second {
			t.Errorf("run %d took %v", i, d)
		}
	}
	if want := [][]string{{"--refresh", "--max-age", "5m0s"}}; fmt.Sprint(*calls) != fmt.Sprint(want) {
		t.Errorf("refreshes %q, want %q", *calls, want)
	}
	// A fetch, even one failing at the dead proxy, would leave a failure marker.
	if _, err := os.Stat(path + ".failed"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("--line fetched in the foreground: %v", err)
	}
}

func TestRunLineMissingCache(t *testing.T) {
	os.Remove(writeCache(t, "", 0))
	calls := stubRefresh(t)
	var out, errOut bytes.Buffer
	if code := run([]string{"--line", "--config-dir", "~/.claude-work"}, &out, &errOut); code != 0 || out.Len() != 0 {
		t.Errorf("exit %d, stdout %q, want 0 and nothing", code, out.String())
	}
	if want := [][]string{{"--refresh", "--max-age", "5m0s", "--config-dir", "~/.claude-work"}}; fmt.Sprint(*calls) != fmt.Sprint(want) {
		t.Errorf("refreshes %q, want %q", *calls, want)
	}
}

func TestRunLineRefreshMarker(t *testing.T) {
	path := writeCache(t, lineCache, 10*time.Minute)
	marker := path + ".refreshing"
	calls := stubRefresh(t)
	var out, errOut bytes.Buffer
	run([]string{"--line"}, &out, &errOut)
	if _, err := os.Stat(marker); err != nil || len(*calls) != 1 {
		t.Fatalf("marker: %v, %d refreshes, want the marker and 1", err, len(*calls))
	}

	writeFailure(t, path, "usage API returned 500 Internal Server Error")
	out.Reset()
	if code := run([]string{"--refresh", "--max-age", "5m0s"}, &out, &errOut); code != 0 || out.Len() != 0 {
		t.Errorf("--refresh: exit %d, stdout %q", code, out.String())
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("--refresh left the marker: %v", err)
	}

	run([]string{"--line"}, &out, &errOut)
	if len(*calls) != 1 {
		t.Errorf("%d refreshes during the backoff, want none", len(*calls)-1)
	}
	if err := os.Remove(path + ".failed"); err != nil {
		t.Fatal(err)
	}
	run([]string{"--line"}, &out, &errOut)
	run([]string{"--line"}, &out, &errOut)
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(marker, old, old); err != nil {
		t.Fatal(err)
	}
	run([]string{"--line"}, &out, &errOut)
	if len(*calls) != 3 {
		t.Errorf("%d refreshes, want 3: after the backoff ended and after the marker expired", len(*calls))
	}
}

func TestRunLineColor(t *testing.T) {
	writeCache(t, lineCache, 0)
	t.Setenv("NO_COLOR", "")
	var out, errOut bytes.Buffer
	run([]string{"--line"}, &out, &errOut)
	if !strings.Contains(out.String(), "\x1b[32m5%\x1b[0m") {
		t.Errorf("stdout %q, want green", out.String())
	}
	out.Reset()
	run([]string{"--line", "--warn", "4", "--crit", "5"}, &out, &errOut)
	if !strings.Contains(out.String(), "\x1b[31m5%\x1b[0m") || !strings.Contains(out.String(), "\x1b[32m2%\x1b[0m") {
		t.Errorf("--warn 4 --crit 5: stdout %q", out.String())
	}
	t.Setenv("NO_COLOR", "1")
	out.Reset()
	run([]string{"--line", "--scoped", "always"}, &out, &errOut)
	if out.String() != "5h 5% · wk 2% · fable 62%\n" {
		t.Errorf("NO_COLOR: stdout %q", out.String())
	}
}

// statusLineJSON is the example from Claude Code's statusLine documentation,
// with reset times relative to now.
func statusLineJSON(rateLimits bool) string {
	rl := ""
	if rateLimits {
		now := time.Now().Unix()
		rl = fmt.Sprintf(`,
  "rate_limits": {
    "five_hour": {"used_percentage": 23.5, "resets_at": %d},
    "seven_day": {"used_percentage": 41.2, "resets_at": %d},
    "spend_limit": {"used_percentage": 62.8, "resets_at": %d, "used_usd": 314.12, "limit_usd": 500, "period": "monthly"}
  }`, now+4*3600+10*60+10, now+6*86400-1800, now+20*86400)
	}
	return `{
  "cwd": "/current/working/directory",
  "session_id": "abc123...",
  "transcript_path": "/path/to/transcript.jsonl",
  "model": {"id": "claude-opus-4-7", "display_name": "Opus"},
  "workspace": {"current_dir": "/current/working/directory", "project_dir": "/original/project/directory"},
  "version": "2.1.90",
  "output_style": {"name": "default"},
  "cost": {"total_cost_usd": 0.01234, "total_duration_ms": 45000, "total_api_duration_ms": 2300, "total_lines_added": 156, "total_lines_removed": 23},
  "context_window": {"total_input_tokens": 15500, "total_output_tokens": 1200, "context_window_size": 200000, "used_percentage": 8, "remaining_percentage": 92},
  "exceeds_200k_tokens": false,
  "vim": {"mode": "NORMAL"}` + rl + `
}`
}

func TestRunStatusLine(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("COLUMNS", "")
	tests := []struct {
		name  string
		stdin string
		cache string
		args  []string
		want  string
	}{
		{"rate limits without a cache", statusLineJSON(true), "", nil, "5h 23% 4h10m · wk 41%\n"},
		{"rate limits replace the cache", statusLineJSON(true), lineCache, nil, "5h 23% 4h10m · wk 41%\n"},
		{"scoped from the cache", statusLineJSON(true), lineCache, []string{"--scoped", "warn"}, "5h 23% 4h10m · wk 41% · fable 62%\n"},
		{"critical weekly limit", statusLineJSON(true), "", []string{"--crit", "41"}, "5h 23% 4h10m · wk 41% 5d23h\n"},
		{"no rate limits", statusLineJSON(false), lineCache, nil, "5h 5% · wk 2%\n"},
		{"only seven_day", `{"rate_limits":{"seven_day":{"used_percentage":41.2}}}`, lineCache, nil, "5h 5% · wk 41%\n"},
		{"null window", `{"rate_limits":{"five_hour":null,"seven_day":{"used_percentage":null}}}`, lineCache, nil, "5h 5% · wk 2%\n"},
		{"empty", "", lineCache, nil, "5h 5% · wk 2%\n"},
		{"truncated", `{"rate_limits":{"five_hour":{"used_perc`, lineCache, nil, "5h 5% · wk 2%\n"},
		{"wrong types", `{"rate_limits":{"five_hour":{"used_percentage":"23.5","resets_at":"soon"}}}`, lineCache, nil, "5h 5% · wk 2%\n"},
		{"not an object", `[1,2]`, lineCache, nil, "5h 5% · wk 2%\n"},
		{"binary", "\x00\xff\x1b[31m", lineCache, nil, "5h 5% · wk 2%\n"},
		{"nothing at all", "null", "", nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeCache(t, tt.cache, 0)
			if tt.cache == "" {
				os.Remove(path)
			}
			setStdin(t, tt.stdin)
			stubRefresh(t)
			var out, errOut bytes.Buffer
			if code := run(append([]string{"--statusline"}, tt.args...), &out, &errOut); code != 0 || out.String() != tt.want {
				t.Errorf("exit %d, stdout %q, want %q; stderr %q", code, out.String(), tt.want, errOut.String())
			}
		})
	}
}

func TestRunLineWithoutUsableCache(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", testToken)
	t.Setenv("HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("LocalAppData", "")
	if f := newFetcher(""); f.CacheFile != "" {
		t.Fatalf("CacheFile = %q, want none", f.CacheFile)
	}
	calls := stubRefresh(t)
	for _, tt := range []struct {
		args  []string
		stdin string
		want  string
	}{
		{[]string{"--line"}, "", ""},
		{[]string{"--statusline"}, "", ""},
		{[]string{"--statusline", "--scoped", "always"}, statusLineJSON(true), "5h 23% 4h10m · wk 41%\n"},
	} {
		setStdin(t, tt.stdin)
		var out, errOut bytes.Buffer
		if code := run(tt.args, &out, &errOut); code != 0 || out.String() != tt.want || errOut.Len() != 0 {
			t.Errorf("%v: exit %d, stdout %q, stderr %q, want %q", tt.args, code, out.String(), errOut.String(), tt.want)
		}
	}
	if len(*calls) != 0 {
		t.Errorf("%d refreshes, want none, since Get would refuse to fetch", len(*calls))
	}
}

func TestRunStatusLineAfterReset(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	past, future := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339), time.Now().Add(48*time.Hour).UTC().Format(time.RFC3339)
	writeCache(t, `{"limits":[
		{"kind":"session","percent":95,"resets_at":"`+past+`"},
		{"kind":"weekly_all","percent":2,"resets_at":"`+future+`"},
		{"kind":"weekly_scoped","percent":62,"resets_at":"`+past+`","scope":{"model":{"display_name":"Fable"}}}
	]}`, 0)
	stubRefresh(t)
	var out, errOut bytes.Buffer
	if run([]string{"--line", "--scoped", "always"}, &out, &errOut); out.String() != "5h ? · wk 2% · fable ?\n" {
		t.Errorf("--line: stdout %q, want the reset limits as unknown", out.String())
	}
	setStdin(t, `{"rate_limits":{"seven_day":{"used_percentage":41.2}}}`)
	out.Reset()
	if run([]string{"--statusline", "--scoped", "always"}, &out, &errOut); out.String() != "wk 41%\n" {
		t.Errorf("--statusline: stdout %q, want only the live weekly limit", out.String())
	}
}

func TestRunStatusLineSkipsCacheWhenStdinHasEverything(t *testing.T) {
	path := writeCache(t, lineCache, time.Hour)
	setStdin(t, statusLineJSON(true))
	calls := stubRefresh(t)
	var out, errOut bytes.Buffer
	if code := run([]string{"--statusline"}, &out, &errOut); code != 0 || strings.Contains(out.String(), "?") || len(*calls) != 0 {
		t.Errorf("exit %d, stdout %q, %d refreshes, want the stdin limits and no refresh", code, out.String(), len(*calls))
	}
	setStdin(t, statusLineJSON(true))
	if run([]string{"--statusline", "--scoped", "always"}, &out, &errOut); len(*calls) != 1 {
		t.Errorf("--scoped always: %d refreshes, want 1 for the stale per-model limits", len(*calls))
	}
	if _, err := os.Stat(path + ".failed"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("--statusline fetched in the foreground: %v", err)
	}
}

func TestRunStatusLineStaleMark(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	resetCache := `{"limits":[{"kind":"weekly_scoped","percent":62,"resets_at":"` + past + `","scope":{"model":{"display_name":"Fable"}}}]}`
	tests := []struct {
		name  string
		stdin string
		cache string
		cols  string
		args  []string
		want  string
	}{
		{"cached limit shown", statusLineJSON(true), lineCache, "", []string{"--scoped", "warn"}, "5h 23% 4h10m · wk 41% · fable 62% ?\n"},
		{"cached session with a live weekly", `{"rate_limits":{"seven_day":{"used_percentage":41.2}}}`, lineCache, "", nil, "5h 5% · wk 41% ?\n"},
		{"below --warn", statusLineJSON(true), lineCache, "", []string{"--scoped", "warn", "--warn", "70"}, "5h 23% 4h10m · wk 41%\n"},
		{"already reset", statusLineJSON(true), resetCache, "", []string{"--scoped", "always"}, "5h 23% 4h10m · wk 41%\n"},
		{"dropped to fit", statusLineJSON(true), lineCache, "30", []string{"--scoped", "always"}, "5h 23% · wk 41%\n"},
		{"not dropped", statusLineJSON(true), lineCache, "33", []string{"--scoped", "always"}, "5h 23% · wk 41% · fable 62% ?\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			writeCache(t, tt.cache, time.Hour)
			t.Setenv("COLUMNS", tt.cols)
			setStdin(t, tt.stdin)
			stubRefresh(t)
			var out, errOut bytes.Buffer
			if code := run(append([]string{"--statusline"}, tt.args...), &out, &errOut); code != 0 || out.String() != tt.want {
				t.Errorf("exit %d, stdout %q, want %q", code, out.String(), tt.want)
			}
		})
	}
}

func TestRunStatusLineFitsColumns(t *testing.T) {
	writeCache(t, lineCache, 0)
	for cols, want := range map[string]string{
		"":    "5h 23% 4h10m · wk 41% · fable 62%",
		"80":  "5h 23% 4h10m · wk 41% · fable 62%",
		"37":  "5h 23% 4h10m · wk 41% · fable 62%",
		"36":  "5h 23% · wk 41% · fable 62%",
		"31":  "5h 23% · wk 41% · fable 62%",
		"30":  "5h 23% · wk 41%",
		"18":  "5h 23%",
		"10":  "5h 23%",
		"9":   "",
		"4":   "",
		"1":   "",
		"0":   "5h 23% 4h10m · wk 41% · fable 62%",
		"abc": "5h 23% 4h10m · wk 41% · fable 62%",
	} {
		t.Setenv("COLUMNS", cols)
		for _, noColor := range []string{"1", ""} {
			t.Setenv("NO_COLOR", noColor)
			setStdin(t, statusLineJSON(true))
			var out, errOut bytes.Buffer
			if code := run([]string{"--statusline", "--scoped", "always"}, &out, &errOut); code != 0 {
				t.Fatalf("exit %d", code)
			}
			switch {
			case want == "" && out.Len() != 0:
				t.Errorf("COLUMNS=%s: got %q, want nothing", cols, out.String())
			case noColor != "" && want != "" && out.String() != want+"\n":
				t.Errorf("COLUMNS=%s: got %q, want %q", cols, out.String(), want)
			case noColor == "" && want != "" && !strings.Contains(out.String(), "\x1b["):
				t.Errorf("COLUMNS=%s: no color in %q", cols, out.String())
			}
		}
	}
}
