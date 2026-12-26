package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sresarehumantoo/claude-usage/internal/usage"
)

// sourceEnv gives run an empty cache and no login, so only a source command
// can produce usage. It returns a directory for the command's files.
func sourceEnv(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("source commands run with sh")
	}
	dir := t.TempDir()
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, "no-login"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
	t.Setenv("HOME", dir)
	t.Setenv("CU_TEST_DIR", dir)
	t.Setenv("CU_TEST_BODY", `{"limits":[{"kind":"session","percent":27},{"kind":"weekly_all","percent":3}]}`)
	return dir
}

// recordingSource prints CU_TEST_BODY and appends its arguments to args.
const recordingSource = `printf '[%s]' "$@" >>"$CU_TEST_DIR/args"; echo >>"$CU_TEST_DIR/args"; printf %s "$CU_TEST_BODY"`

func sourceArgs(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "args"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

func TestRunSourceCommand(t *testing.T) {
	dir := sourceEnv(t)
	var out, errOut bytes.Buffer
	if code := run([]string{"--json", "--source-command", recordingSource}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if got, want := out.String(), os.Getenv("CU_TEST_BODY")+"\n"; got != want {
		t.Errorf("stdout %q, want %q", got, want)
	}
	if got := sourceArgs(t, dir); got != "[]\n" {
		t.Errorf("command arguments %q, want none", got)
	}
}

func TestRunSourceCommandChildKeepsOutputOpen(t *testing.T) {
	sourceEnv(t)
	var out, errOut bytes.Buffer
	if code := run([]string{"--json", "--source-command", `sleep 5 & printf %s "$CU_TEST_BODY"`}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if got, want := out.String(), os.Getenv("CU_TEST_BODY")+"\n"; got != want {
		t.Errorf("stdout %q, want %q", got, want)
	}
}

func TestRunSourceCommandFailure(t *testing.T) {
	sourceEnv(t)
	var out, errOut bytes.Buffer
	code := run([]string{"--source-command", "echo first >&2; echo 'ssh: connect to host x: Connection refused' >&2; exit 255"}, &out, &errOut)
	if want := "source command failed: exit status 255: ssh: connect to host x: Connection refused"; code != 1 || !strings.Contains(errOut.String(), want) {
		t.Errorf("exit %d, stderr %q, want 1 and %q", code, errOut.String(), want)
	}
}

func TestRunSourceCommandTooMuchOutput(t *testing.T) {
	dir := sourceEnv(t)
	var out, errOut bytes.Buffer
	code := run([]string{"--source-command", `head -c 3000000 /dev/zero; sleep 3; touch "$CU_TEST_DIR/finished"`}, &out, &errOut)
	if want := "source command printed more than 1048576 bytes"; code != 1 || !strings.Contains(errOut.String(), want) {
		t.Errorf("exit %d, stderr %q, want 1 and %q", code, errOut.String(), want)
	}
	if _, err := os.Stat(filepath.Join(dir, "finished")); err == nil {
		t.Error("the command was left to finish")
	}
}

func TestTailWriter(t *testing.T) {
	var w tailWriter
	for range 1000 {
		fmt.Fprintf(&w, "%s\n", strings.Repeat("x", 99))
	}
	fmt.Fprintln(&w, "last")
	if got := lastLine(w); len(w) != 4096 || got != "last" {
		t.Errorf("kept %d bytes ending in %q, want 4096 and last", len(w), got)
	}
}

func TestRunPaneNeedsTmuxAndSourceCommand(t *testing.T) {
	for _, args := range [][]string{
		{"--pane", "%1"},
		{"--tmux", "--pane", "%1"},
		{"--source-command", "true", "--pane", "%1"},
	} {
		var out, errOut bytes.Buffer
		if code := run(args, &out, &errOut); code != 2 {
			t.Errorf("%q: exit %d, want 2", args, code)
		}
	}
}

// fakeTmux puts a tmux on PATH that prints value.
func fakeTmux(t *testing.T, dir, value string) {
	t.Helper()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "option"), []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >>\"$CU_TEST_DIR/tmux\"\ncat \"$CU_TEST_DIR/option\"\n"
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestRunTmuxPane(t *testing.T) {
	tests := []struct {
		name, option, want, args string
	}{
		{"unset", "", "", ""},
		{"set", "host/max\n", "27%", "[host/max]\n"},
		{"rejected", "x;touch y\n", "", ""},
		{"too long", strings.Repeat("a", 129) + "\n", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := sourceEnv(t)
			fakeTmux(t, dir, tt.option)
			var out, errOut bytes.Buffer
			if code := run([]string{"--tmux", "--source-command", recordingSource, "--pane", "%3"}, &out, &errOut); code != 0 {
				t.Fatalf("exit %d: %s", code, errOut.String())
			}
			if !strings.Contains(out.String(), tt.want) || tt.want == "" && out.Len() != 0 {
				t.Errorf("stdout %q, want %q", out.String(), tt.want)
			}
			if got := sourceArgs(t, dir); got != tt.args {
				t.Errorf("command arguments %q, want %q", got, tt.args)
			}
			b, _ := os.ReadFile(filepath.Join(dir, "tmux"))
			if got, want := string(b), "display-message -p -t %3 #{@claude-usage-source}\n"; got != want {
				t.Errorf("tmux called with %q, want %q", got, want)
			}
		})
	}
}

// The segment's condition on @claude-usage-source in claude-usage.tmux sees
// inherited values, so paneSource has to as well.
func TestPaneSourceInherits(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed")
	}
	// Socket paths are too short for t.TempDir on macOS.
	dir, err := os.MkdirTemp("/tmp", "claude-usage-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("TMUX_TMPDIR", dir)
	t.Setenv("TMUX", "")
	tmux := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("tmux", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %q: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	tmux("-f", "/dev/null", "new-session", "-d", "exec sleep 60")
	t.Cleanup(func() { exec.Command("tmux", "kill-server").Run() })
	pane := tmux("display-message", "-p", "#{pane_id}")
	expect := func(want string) {
		t.Helper()
		if got, err := paneSource(pane); got != want || err != nil {
			t.Errorf("got %q, %v, want %q", got, err, want)
		}
	}
	expect("")
	for _, scope := range []string{"-g", "-w", "-p"} {
		tmux("set-option", scope, "@claude-usage-source", "from"+scope)
		expect("from" + scope)
	}
	for _, v := range []string{"#{pane_id}", "#(echo x)", "#S", "%H"} {
		tmux("set-option", "-p", "@claude-usage-source", v)
		if got, err := paneSource(pane); err == nil {
			t.Errorf("%s: got %q, want it refused unexpanded", v, got)
		}
	}
}

func TestRunTmuxPaneCachePerSource(t *testing.T) {
	dir := sourceEnv(t)
	for _, key := range []string{"a", "b", "a"} {
		fakeTmux(t, dir, key)
		var out, errOut bytes.Buffer
		if code := run([]string{"--tmux", "--source-command", recordingSource, "--pane", "%3"}, &out, &errOut); code != 0 || out.Len() == 0 {
			t.Fatalf("%s: exit %d, stdout %q, stderr %q", key, code, out.String(), errOut.String())
		}
	}
	if got, want := sourceArgs(t, dir), "[a]\n[b]\n"; got != want {
		t.Errorf("command runs %q, want %q: one per source, then the cache", got, want)
	}
}

func TestRunSourceCommandRemoteFetchFails(t *testing.T) {
	dir := sourceEnv(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CU_TEST_EXE", exe)
	body := filepath.Join(dir, "body")
	if err := os.WriteFile(body, []byte(os.Getenv("CU_TEST_BODY")), 0o600); err != nil {
		t.Fatal(err)
	}
	const remote = `CU_TEST_MAIN=1 HOME="$CU_TEST_DIR/remote" XDG_CACHE_HOME="$CU_TEST_DIR/remote" "$CU_TEST_EXE" --json --no-stale --source-command 'cat "$CU_TEST_DIR/body"'`
	show := func() string {
		t.Helper()
		var out, errOut bytes.Buffer
		if code := run([]string{"--tmux", "--source-command", remote}, &out, &errOut); code != 0 {
			t.Fatalf("exit %d: %s", code, errOut.String())
		}
		return out.String()
	}
	if got := show(); !strings.Contains(got, "27%") || strings.Contains(got, "?") {
		t.Fatalf("got %q, want fresh data", got)
	}
	os.Remove(body)
	at := time.Now().Add(-time.Hour)
	if err := os.Chtimes(usage.CacheFile("source:"+remote+"\x00"), at, at); err != nil {
		t.Fatal(err)
	}
	if got := show(); !strings.Contains(got, "27%") || !strings.Contains(got, "?") {
		t.Errorf("after the remote's fetch failed: got %q, want the cached data marked stale", got)
	}
}

func TestRunLineRefreshKeepsSourceCommand(t *testing.T) {
	sourceEnv(t)
	calls := stubRefresh(t)
	var out, errOut bytes.Buffer
	run([]string{"--line", "--source-command", "ssh h claude-usage --json"}, &out, &errOut)
	if want := [][]string{{"--refresh", "--max-age", "5m0s", "--source-command", "ssh h claude-usage --json"}}; fmt.Sprint(*calls) != fmt.Sprint(want) {
		t.Errorf("refreshes %q, want %q", *calls, want)
	}
}
