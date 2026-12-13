package render

import (
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	"github.com/sresarehumantoo/claude-usage/internal/usage"
)

type Thresholds struct{ Warn, Crit float64 }

func (t Thresholds) Level(percent float64) int {
	switch {
	case percent >= t.Crit:
		return 2
	case percent >= t.Warn:
		return 1
	}
	return 0
}

type TmuxColors struct {
	Levels [3]string
	Dim    string
}

// Scoped selects which per-model weekly limits Tmux shows.
type Scoped string

const (
	ScopedOff    Scoped = "off"
	ScopedWarn   Scoped = "warn"
	ScopedAlways Scoped = "always"
)

func Label(l usage.Limit) string {
	switch l.Kind {
	case usage.KindSession:
		return "Session (5h)"
	case usage.KindWeeklyAll:
		return "Weekly"
	case usage.KindWeeklyScoped:
		if n := l.ScopeName(); n != "" {
			return "Weekly " + n
		}
		return "Weekly (scoped)"
	}
	return l.Kind
}

func Remaining(d time.Duration) string {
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

// scopeLabel keeps only [a-z0-9-] because tmux interprets #[...] and #(...)
// in the segment, and the name comes from an undocumented API. It drops
// "claude", version numbers and parentheticals, so "Claude Opus 4.5" becomes
// "opus".
func scopeLabel(name string) string {
	if i := strings.IndexByte(name, '('); i >= 0 {
		name = name[:i]
	}
	words := strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	})
	var kept []string
	for _, w := range words {
		if w != "claude" && !strings.ContainsAny(w, "0123456789") {
			kept = append(kept, w)
		}
	}
	if len(kept) == 0 {
		kept = words
	}
	return strings.Join(kept, "-")
}

func Tmux(u *usage.Usage, th Thresholds, c TmuxColors, scoped Scoped, stale bool, now time.Time) string {
	var parts []string
	for _, l := range u.AllLimits() {
		p := l.Value()
		var s string
		switch l.Kind {
		case usage.KindSession:
			s = "5h"
		case usage.KindWeeklyAll:
			s = "wk"
		case usage.KindWeeklyScoped:
			if scoped != ScopedAlways && (scoped != ScopedWarn || th.Level(p) == 0) {
				continue
			}
			s = scopeLabel(l.ScopeName())
			if s == "" {
				s = "scoped"
			}
		default:
			continue
		}
		// Rounding down keeps the shown number below a threshold until the
		// color says it has been reached.
		s = fmt.Sprintf("#[fg=%s]%s #[fg=%s]%.0f%%", c.Dim, s, c.Levels[th.Level(p)], math.Floor(p))
		if l.Kind == usage.KindSession && l.ResetsAt != nil {
			s += fmt.Sprintf(" #[fg=%s]%s", c.Dim, Remaining(l.ResetsAt.Sub(now)))
		}
		parts = append(parts, s)
	}
	if len(parts) == 0 {
		return ""
	}
	line := strings.Join(parts, fmt.Sprintf(" #[fg=%s]· ", c.Dim))
	if stale {
		line += fmt.Sprintf(" #[fg=%s]?", c.Dim)
	}
	// push-default makes the style the segment was inserted into the default,
	// so fg=default returns to it rather than to status-right-style.
	return "#[push-default]" + line + "#[fg=default]#[pop-default]"
}

func Terminal(w io.Writer, u *usage.Usage, th Thresholds, color bool, now time.Time) {
	paint := func(code, s string) string {
		if !color {
			return s
		}
		return "\x1b[" + code + "m" + s + "\x1b[0m"
	}
	levelCodes := [3]string{"32", "33", "31"}

	limits := u.AllLimits()
	width := len("Extra usage")
	for _, l := range limits {
		width = max(width, len(Label(l)))
	}

	const barWidth = 30
	for _, l := range limits {
		p := l.Value()
		code := levelCodes[th.Level(p)]
		filled := int(min(max(p, 0), 100)/100*barWidth + 0.5)
		bar := paint(code, strings.Repeat("█", filled)) + paint("2", strings.Repeat("░", barWidth-filled))
		line := fmt.Sprintf("%-*s  %s %s", width, Label(l), bar, paint(code, fmt.Sprintf("%5.1f%%", math.Floor(p*10)/10)))
		if l.ResetsAt != nil {
			local := l.ResetsAt.In(now.Location())
			when := local.Format("15:04")
			if local.Sub(now) > 24*time.Hour {
				when = local.Format("Mon 2 Jan 15:04")
			}
			line += paint("2", fmt.Sprintf("  resets in %s (%s)", Remaining(l.ResetsAt.Sub(now)), when))
		}
		fmt.Fprintln(w, line)
	}

	if u.ExtraUsage != nil {
		state := "off"
		if u.ExtraUsage.IsEnabled {
			state = "on"
			if u.ExtraUsage.Utilization != nil {
				state += fmt.Sprintf(", %.0f%% of monthly limit used", *u.ExtraUsage.Utilization)
			}
		}
		fmt.Fprintf(w, "%-*s  %s\n", width, "Extra usage", state)
	}
}
