// Command claude-usage shows Claude subscription usage: the 5-hour session
// limit and the weekly limits, in a terminal or a tmux status line.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/sresarehumantoo/claude-usage/internal/render"
	"github.com/sresarehumantoo/claude-usage/internal/usage"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("claude-usage", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print the raw API response")
	tmux := fs.Bool("tmux", false, "print a compact line with tmux styles for status-right")
	maxAge := fs.Duration("max-age", -1, "reuse a cached response younger than this (default 0, or 5m with --tmux)")
	warnAt := fs.Float64("warn", 50, "percent at which a limit shows as warning")
	critAt := fs.Float64("crit", 80, "percent at which a limit shows as critical")
	okColor := fs.String("ok-color", "green", "tmux color below --warn")
	warnColor := fs.String("warn-color", "yellow", "tmux color from --warn")
	critColor := fs.String("crit-color", "red", "tmux color from --crit")
	dimColor := fs.String("dim-color", "colour244", "tmux color for labels and reset times")
	scoped := render.ScopedOff
	fs.Func("scoped", "`mode` for per-model weekly limits in --tmux: off, warn (from --warn) or always (default off)", func(s string) error {
		switch m := render.Scoped(s); m {
		case render.ScopedOff, render.ScopedWarn, render.ScopedAlways:
			scoped = m
			return nil
		}
		return fmt.Errorf("want off, warn or always")
	})
	configDir := fs.String("config-dir", "", "Claude Code config directory of the account to show (default $CLAUDE_CONFIG_DIR or ~/.claude)")
	showVersion := fs.Bool("version", false, "print the version and exit")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: claude-usage [flags]\n\nShow Claude subscription usage: the 5h session and weekly limits.\n\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if *showVersion {
		fmt.Fprintln(stdout, "claude-usage", version)
		return 0
	}
	if *maxAge < 0 {
		*maxAge = 0
		if *tmux {
			*maxAge = 5 * time.Minute
		}
	}

	f := newFetcher(*configDir)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	snap, err := f.Get(ctx, *maxAge)
	if snap.Body == nil {
		// An empty segment keeps the status line clean for API-key logins;
		// running claude-usage in a terminal shows why.
		if *tmux {
			return 0
		}
		fmt.Fprintln(stderr, "claude-usage:", err)
		return 1
	}

	if *asJSON {
		stdout.Write(snap.Body)
		if snap.Body[len(snap.Body)-1] != '\n' {
			fmt.Fprintln(stdout)
		}
		return 0
	}

	u, perr := usage.Parse(snap.Body)
	if perr != nil {
		fmt.Fprintln(stderr, "claude-usage: parsing response:", perr)
		return 1
	}
	th := render.Thresholds{Warn: *warnAt, Crit: *critAt}
	now := time.Now()

	if *tmux {
		colors := render.TmuxColors{Levels: [3]string{*okColor, *warnColor, *critColor}, Dim: *dimColor}
		fmt.Fprint(stdout, render.Tmux(u, th, colors, scoped, snap.Stale, now))
		return 0
	}
	render.Terminal(stdout, u, th, colorEnabled(stdout), now)
	if snap.Stale {
		fmt.Fprintf(stderr, "\nShowing cached data from %s: %v\n", snap.FetchedAt.Local().Format("15:04"), err)
	}
	return 0
}

func newFetcher(configDir string) *usage.Fetcher {
	f := &usage.Fetcher{URL: usage.DefaultURL, Client: http.DefaultClient}
	if tok := os.Getenv("CLAUDE_CODE_OAUTH_TOKEN"); tok != "" && configDir == "" {
		f.CacheFile = usage.CacheFile("token:" + tok)
		f.Token = func() (string, error) { return tok, nil }
		return f
	}
	dir := usage.ConfigDir(configDir)
	f.CacheFile = usage.CacheFile(usage.CredentialsDir(dir))
	f.Token = func() (string, error) {
		c, err := usage.LoadCredentials(dir, time.Now())
		return c.AccessToken, err
	}
	return f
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
