package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// buildBinary must run before a test changes HOME, where go keeps its cache.
func buildBinary(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "claude-usage")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// startAndAwaitRefresh runs bin with nothing cached and waits until the
// refresh it starts removes its marker, the last thing a refresh does. It
// returns the cache directory.
func startAndAwaitRefresh(t *testing.T, bin string, args ...string) string {
	t.Helper()
	if out, err := exec.Command(bin, args...).CombinedOutput(); err != nil || len(out) != 0 {
		t.Fatalf("first run: %v, output %q, want nothing yet", err, out)
	}
	userCache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(userCache, "claude-usage")
	deadline := time.Now().Add(20 * time.Second)
	for {
		markers, err := filepath.Glob(filepath.Join(dir, "*.refreshing"))
		if err != nil {
			t.Fatal(err)
		}
		if len(markers) == 0 {
			return dir
		}
		if time.Now().After(deadline) {
			t.Fatalf("the refresh did not finish: %q", markers)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestLineRefreshRunsInCacheDir(t *testing.T) {
	bin := buildBinary(t)
	dir := sourceEnv(t)
	t.Setenv("NO_COLOR", "1")
	body := filepath.Join(dir, "usage.json")
	if err := os.WriteFile(body, []byte(os.Getenv("CU_TEST_BODY")), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"--line", "--source-command", "cat '" + body + `' && pwd -P >"$CU_TEST_DIR/pwd"`}
	cacheDir := startAndAwaitRefresh(t, bin, args...)
	if out, err := exec.Command(bin, args...).CombinedOutput(); err != nil || string(out) != "5h 27% · wk 3%\n" {
		t.Errorf("after the refresh: %v, output %q", err, out)
	}
	want, err := filepath.EvalSymlinks(cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "pwd")); err != nil || strings.TrimSpace(string(got)) != want {
		t.Errorf("the source command ran in %q, %v, want %q", got, err, want)
	}
}

func TestLineRefreshKeepsRelativeConfigDir(t *testing.T) {
	bin := buildBinary(t)
	sum := sha256.Sum256([]byte(testToken))
	tokenID := hex.EncodeToString(sum[:8])
	for _, tt := range []struct {
		name, env string
		args      []string
	}{
		{"--config-dir", "", []string{"--line", "--config-dir", "work"}},
		{"CLAUDE_CONFIG_DIR", "work", []string{"--line"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home, dir := t.TempDir(), t.TempDir()
			t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
			t.Setenv("CLAUDE_CONFIG_DIR", tt.env)
			t.Setenv("HOME", home)
			t.Setenv("XDG_CACHE_HOME", home)
			t.Setenv("LocalAppData", home)
			t.Chdir(dir)
			if err := os.Mkdir("work", 0o700); err != nil {
				t.Fatal(err)
			}
			creds := `{"claudeAiOauth":{"accessToken":"` + testToken + `"}}`
			if err := os.WriteFile(filepath.Join("work", ".credentials.json"), []byte(creds), 0o600); err != nil {
				t.Fatal(err)
			}
			startAndAwaitRefresh(t, bin, tt.args...)
			// The refresh fails at the dead proxy, and records with which token.
			b, err := os.ReadFile(newFetcher("work").CacheFile + ".failed")
			if err != nil || !strings.Contains(string(b), tokenID) {
				t.Errorf("failure %q, %v, want one with the token from the relative directory", b, err)
			}
		})
	}
}

func TestRunLineReleasesRefreshThatDidNotStart(t *testing.T) {
	marker := writeCache(t, lineCache, 10*time.Minute) + ".refreshing"
	old := startRefresh
	t.Cleanup(func() { startRefresh = old })
	calls := 0
	startRefresh = func(string, []string) error {
		calls++
		if _, err := os.Stat(marker); err != nil {
			t.Errorf("no marker while starting: %v", err)
		}
		return errors.New("cannot start")
	}
	for range 2 {
		var out, errOut bytes.Buffer
		if code := run([]string{"--line"}, &out, &errOut); code != 0 {
			t.Errorf("exit %d", code)
		}
		if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the marker was left behind: %v", err)
		}
	}
	if calls != 2 {
		t.Errorf("%d attempts to start a refresh, want 2", calls)
	}
}
