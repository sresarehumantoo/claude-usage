// Command claude-usage shows Claude subscription usage: the 5-hour session
// limit and the weekly limits, in a terminal or a tmux status line.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/sresarehumantoo/claude-usage/internal/render"
	"github.com/sresarehumantoo/claude-usage/internal/usage"
	"golang.org/x/term"
)

// version is set at build time with -ldflags "-X main.version=...".
var version string

func buildVersion() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return "dev"
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

const helpText = `
Credentials, in order:
  1. CLAUDE_CODE_OAUTH_TOKEN, if set and --config-dir is not
  2. .credentials.json in --config-dir, else $CLAUDE_CONFIG_DIR, else ~/.claude
  3. on macOS, the Claude Code Keychain item for that directory
The token is never refreshed here; if it has expired, start claude once.

Environment:
  CLAUDE_CODE_OAUTH_TOKEN  access token to use instead of Claude Code's login
  CLAUDE_CONFIG_DIR        Claude Code's config directory (default ~/.claude)
  NO_COLOR                 turn off color in the terminal, --line and --statusline
  COLUMNS                  width to fit when output is not a terminal, and
                           with --statusline

Exit status:
  0  usage shown, possibly from the cache after a failed fetch (the error
     goes to stderr); with --tmux, --line or --statusline, also when there
     is nothing to show
  1  nothing to show: no login, the fetch failed with nothing cached or
     with --no-stale, or the response could not be read
  2  invalid flags
`

func run(args []string, stdout, stderr io.Writer) int {
	// --refresh is internal: --line and --statusline start claude-usage with
	// it to update the cache in the background.
	refresh := len(args) > 0 && args[0] == "--refresh"
	if refresh {
		args = args[1:]
	}
	fs := flag.NewFlagSet("claude-usage", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print the raw API response")
	tmux := fs.Bool("tmux", false, "print a compact line with tmux styles for status-right")
	line := fs.Bool("line", false, "print a compact line for prompts and status bars, without waiting for the API")
	statusline := fs.Bool("statusline", false, "like --line, for Claude Code's statusLine: reads its JSON on stdin")
	maxAge := fs.Duration("max-age", 0, "reuse a cached response younger than this (default 0, or 5m with --tmux, --line or --statusline, which use at least 1m)")
	warnAt := fs.Float64("warn", 50, "percent at which a limit shows as warning")
	critAt := fs.Float64("crit", 80, "percent at which a limit shows as critical")
	okColor := fs.String("ok-color", "green", "tmux color below --warn")
	warnColor := fs.String("warn-color", "yellow", "tmux color from --warn")
	critColor := fs.String("crit-color", "red", "tmux color from --crit")
	dimColor := fs.String("dim-color", "colour244", "tmux color for labels and reset times")
	scoped := render.ScopedOff
	fs.Func("scoped", "`mode` for per-model weekly limits in --tmux, --line and --statusline: off, warn (from --warn) or always (default off)", func(s string) error {
		switch m := render.Scoped(s); m {
		case render.ScopedOff, render.ScopedWarn, render.ScopedAlways:
			scoped = m
			return nil
		}
		return fmt.Errorf("want off, warn or always")
	})
	configDir := fs.String("config-dir", "", "Claude Code config directory of the account to show (default $CLAUDE_CONFIG_DIR or ~/.claude)")
	sourceCmd := fs.String("source-command", "", "shell `command` that prints the usage JSON, as from --json, to use instead of the API; runs with sh, which Windows usually lacks")
	pane := fs.String("pane", "", "with --tmux and --source-command: use the command only while tmux pane `id` has @claude-usage-source set, with its value as $1")
	noStale := fs.Bool("no-stale", false, "fail instead of showing cached data when a fetch fails; not with --tmux, --line or --statusline")
	showVersion := fs.Bool("version", false, "print the version and exit")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: claude-usage [flags]\n\nShow Claude subscription usage: the 5h session and weekly limits.\n\nFlags:\n")
		fs.PrintDefaults()
		fmt.Fprint(stderr, helpText)
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if *maxAge < 0 {
		fmt.Fprintf(stderr, "invalid value %q for flag -max-age: must not be negative\n", fs.Lookup("max-age").Value)
		fs.Usage()
		return 2
	}
	if *pane != "" && (!*tmux || *sourceCmd == "") {
		fmt.Fprintln(stderr, "--pane needs --tmux and --source-command")
		fs.Usage()
		return 2
	}
	if *noStale && (*tmux || *line || *statusline) {
		fmt.Fprintln(stderr, "--no-stale does not go with --tmux, --line or --statusline")
		fs.Usage()
		return 2
	}
	if *showVersion {
		fmt.Fprintln(stdout, "claude-usage", buildVersion())
		return 0
	}
	maxAgeSet := false
	fs.Visit(func(fl *flag.Flag) { maxAgeSet = maxAgeSet || fl.Name == "max-age" })
	if (*tmux || *line || *statusline) && !maxAgeSet {
		*maxAge = 5 * time.Minute
	}
	// Every tmux client, prompt or status line runs this on every redraw, so
	// without a floor they would call the API several times a minute.
	if *tmux || *line || *statusline {
		*maxAge = max(*maxAge, time.Minute)
	}
	th := render.Thresholds{Warn: *warnAt, Crit: *critAt}

	f := newFetcher(*configDir)
	if *sourceCmd != "" {
		key := ""
		if *pane != "" {
			var err error
			if key, err = paneSource(*pane); err != nil {
				fmt.Fprintln(stderr, "claude-usage:", err)
				return 0
			}
		}
		if *pane == "" || key != "" {
			f = newSourceFetcher(*sourceCmd, key)
		}
	}
	if refresh {
		defer f.ReleaseRefresh()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = f.Get(ctx, *maxAge)
		return 0
	}
	if *line || *statusline {
		var account []string
		if *configDir != "" {
			account = append(account, "--config-dir", *configDir)
		}
		if *sourceCmd != "" {
			account = append(account, "--source-command", *sourceCmd)
		}
		printLine(stdout, f, *statusline, *maxAge, account, th, scoped)
		return 0
	}
	// On macOS, loading the token can wait for the user to answer a Keychain
	// prompt, which a terminal run allows time for; the request itself keeps
	// the client's timeout.
	timeout := 2 * time.Minute
	if *tmux {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	snap, err := f.Get(ctx, *maxAge)
	if snap.CacheErr != nil && !*tmux && !errors.Is(err, snap.CacheErr) {
		fmt.Fprintln(stderr, "claude-usage: not using the cache:", snap.CacheErr)
	}
	if snap.Body == nil || snap.Stale && *noStale {
		// An empty segment keeps the status line clean for API-key logins;
		// running claude-usage in a terminal shows why.
		if *tmux {
			return 0
		}
		fmt.Fprintln(stderr, "claude-usage:", err)
		return 1
	}

	if *asJSON {
		if !json.Valid(snap.Body) {
			fmt.Fprintf(stderr, "claude-usage: the cached response in %s is not valid JSON\n", f.CacheFile)
			if err != nil {
				fmt.Fprintln(stderr, "claude-usage:", err)
			}
			return 1
		}
		stdout.Write(snap.Body)
		if snap.Body[len(snap.Body)-1] != '\n' {
			fmt.Fprintln(stdout)
		}
		if snap.Stale {
			fmt.Fprintf(stderr, "claude-usage: showing %s\n", staleNote(snap, err, time.Now()))
		}
		return 0
	}

	u, perr := usage.Parse(snap.Body)
	if perr != nil {
		fmt.Fprintln(stderr, "claude-usage: parsing response:", perr)
		if err != nil {
			fmt.Fprintln(stderr, "claude-usage:", err)
		}
		return 1
	}
	now := time.Now()

	if *tmux {
		colors := render.TmuxColors{Levels: [3]string{*okColor, *warnColor, *critColor}, Dim: *dimColor}
		fmt.Fprint(stdout, render.Tmux(u, th, colors, scoped, snap.Stale, now))
		return 0
	}
	render.Terminal(stdout, u, th, colorEnabled(stdout), termWidth(stdout), now)
	if snap.Stale {
		fmt.Fprintf(stderr, "\nShowing %s\n", staleNote(snap, err, now))
	}
	return 0
}

// printLine never waits for the API: it shows what the cache has and leaves
// refreshing it to a background process. With statusline, the session and
// weekly limits Claude Code passes on stdin replace the cached ones, and the
// cache is only read for what they lack.
func printLine(stdout io.Writer, f *usage.Fetcher, statusline bool, maxAge time.Duration, account []string, th render.Thresholds, scoped render.Scoped) {
	var live []usage.Limit
	cols := 0
	if statusline {
		live = statusLineLimits(stdin)
		// Claude Code cuts off lines that come within four columns of the edge.
		if c, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && c > 0 {
			if cols = c - 4; cols <= 0 {
				return
			}
		}
	}
	var cached *usage.Usage
	stale := false
	if !statusline || len(live) < 2 || scoped != render.ScopedOff {
		snap, err := f.Cached(maxAge)
		if err != nil || snap.Stale {
			refreshInBackground(f, maxAge, account)
		}
		if err == nil {
			if u, perr := usage.Parse(snap.Body); perr == nil {
				cached, stale = u, snap.Stale
			}
		}
	}
	u := cached
	if statusline {
		u = mergeLimits(live, cached, time.Now())
	}
	if u == nil {
		return
	}
	if s := render.Line(u, th, scoped, stale, os.Getenv("NO_COLOR") == "", cols, time.Now()); s != "" {
		fmt.Fprintln(stdout, s)
	}
}

func staleNote(snap usage.Snapshot, err error, now time.Time) string {
	s := "cached data from " + usage.ShortTime(snap.FetchedAt, now)
	if age := now.Sub(snap.FetchedAt); age >= time.Minute {
		s += " (" + render.Remaining(age) + " ago)"
	}
	return fmt.Sprintf("%s: %v", s, err)
}

func newFetcher(configDir string) *usage.Fetcher {
	f := &usage.Fetcher{URL: usage.DefaultURL, Client: &http.Client{Timeout: 10 * time.Second}}
	if tok := os.Getenv("CLAUDE_CODE_OAUTH_TOKEN"); tok != "" && configDir == "" {
		f.CacheFile = usage.CacheFile("token:" + tok)
		f.Token = func(context.Context) (string, error) { return tok, nil }
		f.EnvToken = true
		return f
	}
	dir := usage.ConfigDir(configDir)
	f.CacheFile = usage.CacheFile(usage.CredentialsDir(dir))
	f.Token = func(ctx context.Context) (string, error) {
		c, err := usage.LoadCredentials(ctx, dir, time.Now())
		return c.AccessToken, err
	}
	return f
}

// sourceKey limits what a pane can pass to the source command, which may
// hand it on to a remote shell, as ssh does.
var sourceKey = regexp.MustCompile(`^[A-Za-z0-9._@:/+=-]{1,128}$`)

// paneSource returns the pane's @claude-usage-source, which it can inherit from
// its window, its session or the global options, or "" when it is unset.
func paneSource(pane string) (string, error) {
	out, err := exec.Command("tmux", "display-message", "-p", "-t", pane, "#{@claude-usage-source}").Output()
	if err != nil {
		return "", fmt.Errorf("reading @claude-usage-source of pane %s: %w", pane, err)
	}
	key := strings.TrimSuffix(string(out), "\n")
	if key != "" && !sourceKey.MatchString(key) {
		return "", fmt.Errorf("@claude-usage-source of pane %s must be at most 128 letters, digits and ._@:/+=-", pane)
	}
	return key, nil
}

func newSourceFetcher(command, key string) *usage.Fetcher {
	return &usage.Fetcher{
		CacheFile: usage.CacheFile("source:" + command + "\x00" + key),
		Source: func(ctx context.Context) ([]byte, error) {
			return runSource(ctx, command, key)
		},
	}
}

// runSource runs command with sh, with key as $1 when set. Its stdin is
// empty, so an ssh asking for a password fails instead of waiting.
func runSource(ctx context.Context, command, key string) ([]byte, error) {
	args := []string{"-c", command, "claude-usage"}
	if key != "" {
		args = append(args, key)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	out := limitWriter{stop: cancel}
	var errOut tailWriter
	cmd := exec.CommandContext(ctx, "sh", args...)
	cmd.Stdout, cmd.Stderr = &out, &errOut
	// An ssh ControlPersist master started by the command keeps stdout open.
	// ErrWaitDelay then means that the command itself succeeded.
	cmd.WaitDelay = time.Second
	err := runCommand(cmd)
	if len(out.buf) > usage.MaxSource {
		return out.buf, nil // which the Fetcher refuses
	}
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		if msg := lastLine(errOut); msg != "" {
			return nil, fmt.Errorf("source command failed: %w: %s", err, msg)
		}
		return nil, fmt.Errorf("source command failed: %w", err)
	}
	return out.buf, nil
}

// limitWriter collects output and calls stop once there is more than
// usage.MaxSource of it.
type limitWriter struct {
	buf  []byte
	stop func()
}

func (w *limitWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	if len(w.buf) > usage.MaxSource {
		w.stop()
		return 0, io.ErrShortWrite
	}
	return len(p), nil
}

// tailWriter keeps the last 4096 bytes written to it.
type tailWriter []byte

func (w *tailWriter) Write(p []byte) (int, error) {
	*w = append(*w, p...)
	*w = (*w)[max(0, len(*w)-4096):]
	return len(p), nil
}

func lastLine(b []byte) string {
	s := strings.TrimSpace(string(b))
	return s[strings.LastIndexByte(s, '\n')+1:]
}

// termWidth returns 0, meaning no limit, when the width is unknown.
func termWidth(w io.Writer) int {
	if f, ok := w.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		if cols, _, err := term.GetSize(int(f.Fd())); err == nil {
			return cols
		}
	}
	cols, _ := strconv.Atoi(os.Getenv("COLUMNS"))
	return cols
}

func colorEnabled(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	file, ok := w.(*os.File)
	if !ok {
		return false
	}
	st, err := file.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}
