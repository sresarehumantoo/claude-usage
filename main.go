package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"
)

type thresholds struct{ warn, crit float64 }

func (t thresholds) level(p float64) int {
	switch {
	case p >= t.crit:
		return 2
	case p >= t.warn:
		return 1
	}
	return 0
}

func main() {
	asJSON := flag.Bool("json", false, "print the raw API response")
	tmux := flag.Bool("tmux", false, "print a compact line with tmux styles for status-right")
	maxAge := flag.Duration("max-age", -1, "reuse a cached response younger than this (default 0, or 60s with --tmux)")
	warnAt := flag.Float64("warn", 50, "percent at which a limit shows as warning")
	critAt := flag.Float64("crit", 80, "percent at which a limit shows as critical")
	okColor := flag.String("ok-color", "green", "tmux color below --warn")
	warnColor := flag.String("warn-color", "yellow", "tmux color from --warn")
	critColor := flag.String("crit-color", "red", "tmux color from --crit")
	dimColor := flag.String("dim-color", "colour244", "tmux color for labels and reset times")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: claude-usage [flags]\n\nShow Claude subscription usage: the 5h session and weekly limits.\n\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	if *maxAge < 0 {
		*maxAge = 0
		if *tmux {
			*maxAge = 60 * time.Second
		}
	}
	th := thresholds{*warnAt, *critAt}

	body, fetchedAt, stale, err := getUsage(*maxAge)
	if err != nil && body == nil {
		if *tmux {
			fmt.Printf("#[fg=%s]claude usage n/a", *dimColor)
			return
		}
		fmt.Fprintln(os.Stderr, "claude-usage:", err)
		os.Exit(1)
	}

	if *asJSON {
		os.Stdout.Write(body)
		if !strings.HasSuffix(string(body), "\n") {
			fmt.Println()
		}
		return
	}

	var u usage
	if err := json.Unmarshal(body, &u); err != nil {
		fmt.Fprintln(os.Stderr, "claude-usage: parsing response:", err)
		os.Exit(1)
	}

	if *tmux {
		fmt.Print(tmuxLine(&u, th, [3]string{*okColor, *warnColor, *critColor}, *dimColor, stale))
		return
	}
	printTerminal(&u, th, fetchedAt, stale, err)
}

func label(l limit) string {
	switch l.Kind {
	case "session":
		return "Session (5h)"
	case "weekly_all":
		return "Weekly"
	case "weekly_scoped":
		if n := l.scopeName(); n != "" {
			return "Weekly " + n
		}
		return "Weekly (scoped)"
	}
	return l.Kind
}

func shortLabel(l limit) string {
	switch l.Kind {
	case "session":
		return "5h"
	case "weekly_all":
		return "wk"
	case "weekly_scoped":
		if n := l.scopeName(); n != "" {
			return "wk " + n
		}
	}
	return l.Kind
}

func until(t *time.Time) string {
	if t == nil {
		return ""
	}
	d := time.Until(*t)
	if d <= 0 {
		return "now"
	}
	d = d.Round(time.Minute)
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	mins := int(d.Minutes()) % 60
	switch {
	case days > 0:
		return fmt.Sprintf("%dd%dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("%dh%02dm", hours, mins)
	}
	return fmt.Sprintf("%dm", mins)
}

func tmuxLine(u *usage, th thresholds, colors [3]string, dim string, stale bool) string {
	var parts []string
	for _, l := range u.normalizedLimits() {
		p := l.percent()
		// Per-model weekly limits only matter once something counts against them.
		if l.Kind == "weekly_scoped" && p == 0 {
			continue
		}
		s := fmt.Sprintf("#[fg=%s]%s #[fg=%s]%.0f%%", dim, shortLabel(l), colors[th.level(p)], p)
		if l.Kind == "session" && l.ResetsAt != nil {
			s += fmt.Sprintf(" #[fg=%s]%s", dim, until(l.ResetsAt))
		}
		parts = append(parts, s)
	}
	if len(parts) == 0 {
		return ""
	}
	line := strings.Join(parts, fmt.Sprintf(" #[fg=%s]· ", dim))
	if stale {
		line += fmt.Sprintf(" #[fg=%s]?", dim)
	}
	return line
}

func printTerminal(u *usage, th thresholds, fetchedAt time.Time, stale bool, fetchErr error) {
	color := isTerminal() && os.Getenv("NO_COLOR") == ""
	paint := func(code, s string) string {
		if !color {
			return s
		}
		return "\x1b[" + code + "m" + s + "\x1b[0m"
	}
	levelCodes := [3]string{"32", "33", "31"}

	limits := u.normalizedLimits()
	width := 0
	for _, l := range limits {
		width = max(width, len(label(l)))
	}

	const barWidth = 30
	for _, l := range limits {
		p := l.percent()
		filled := int(min(max(p, 0), 100)/100*barWidth + 0.5)
		bar := paint(levelCodes[th.level(p)], strings.Repeat("█", filled)) + paint("2", strings.Repeat("░", barWidth-filled))
		line := fmt.Sprintf("%-*s  %s %s", width, label(l), bar, paint(levelCodes[th.level(p)], fmt.Sprintf("%5.1f%%", p)))
		if l.ResetsAt != nil {
			local := l.ResetsAt.Local()
			when := local.Format("15:04")
			if time.Until(local) > 24*time.Hour {
				when = local.Format("Mon 2 Jan 15:04")
			}
			line += paint("2", fmt.Sprintf("  resets in %s (%s)", until(l.ResetsAt), when))
		}
		fmt.Println(line)
	}

	if u.ExtraUsage != nil {
		state := "off"
		if u.ExtraUsage.IsEnabled {
			state = "on"
			if u.ExtraUsage.Utilization != nil {
				state += fmt.Sprintf(", %.0f%% of monthly limit used", *u.ExtraUsage.Utilization)
			}
		}
		fmt.Printf("%-*s  %s\n", width, "Extra usage", state)
	}

	if stale {
		fmt.Println(paint("33", fmt.Sprintf("\nShowing cached data from %s: %v", fetchedAt.Local().Format("15:04"), fetchErr)))
	}
}

func isTerminal() bool {
	st, err := os.Stdout.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}
