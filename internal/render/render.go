// Package render formats usage for a terminal or a tmux status line.
package render

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/sresarehumantoo/claude-usage/internal/usage"
)

type Thresholds struct{ Warn, Crit float64 }

// Level is 0 below Warn, 1 from Warn, 2 from Crit.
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

// Remaining formats a duration as 3d4h, 2h05m or 12m.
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

// Tmux renders the session and weekly limits with tmux #[fg=] styles, e.g.
// "5h 27% 4h10m · wk 4%". It returns "" when neither limit is present.
func Tmux(u *usage.Usage, th Thresholds, c TmuxColors, stale bool, now time.Time) string {
	var parts []string
	for _, l := range u.AllLimits() {
		var s string
		switch l.Kind {
		case usage.KindSession:
			s = "5h"
		case usage.KindWeeklyAll:
			s = "wk"
		default:
			continue
		}
		p := l.Value()
		s = fmt.Sprintf("#[fg=%s]%s #[fg=%s]%.0f%%", c.Dim, s, c.Levels[th.Level(p)], p)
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
	return line
}

// Terminal prints every limit as a bar, plus the extra usage state.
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
		line := fmt.Sprintf("%-*s  %s %s", width, Label(l), bar, paint(code, fmt.Sprintf("%5.1f%%", p)))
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
