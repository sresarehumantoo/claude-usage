package render

import (
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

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

// Scoped selects which per-model weekly limits Tmux and Line show.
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
	d = d.Round(time.Minute)
	if d <= 0 {
		return "now"
	}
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

type part struct {
	label   string
	value   float64
	expired bool
	live    bool
	reset   string
}

// parts returns the limits Tmux and Line show: the session, the weekly limit,
// and the per-model limits scoped asks for. The session always has its reset
// time, the others once they are critical.
func parts(u *usage.Usage, th Thresholds, scoped Scoped, now time.Time) []part {
	var out []part
	for _, l := range u.AllLimits() {
		p := part{value: l.Value(), expired: l.Expired(now), live: l.Live}
		switch l.Kind {
		case usage.KindSession:
			p.label = "5h"
		case usage.KindWeeklyAll:
			p.label = "wk"
		case usage.KindWeeklyScoped:
			if scoped != ScopedAlways && (scoped != ScopedWarn || p.expired || th.Level(p.value) == 0) {
				continue
			}
			p.label = scopeLabel(l.ScopeName())
			if p.label == "" {
				p.label = "scoped"
			}
		default:
			continue
		}
		if l.ResetsAt != nil && !p.expired && (l.Kind == usage.KindSession || th.Level(p.value) == 2) {
			p.reset = Remaining(l.ResetsAt.Sub(now))
		}
		out = append(out, p)
	}
	return out
}

// percent rounds down, which keeps the shown number below a threshold until
// the color says it has been reached.
func (p part) percent() string {
	return fmt.Sprintf("%.0f%%", math.Floor(p.value))
}

// join builds the line Tmux and Line share. paint styles a piece of it with
// one of levels or with dim. stale marks the line only while it shows a limit
// that is not live.
func join(ps []part, th Thresholds, stale bool, levels [3]string, dim string, paint func(style, s string) string) string {
	if len(ps) == 0 {
		return ""
	}
	segs := make([]string, len(ps))
	for i, p := range ps {
		if p.expired {
			segs[i] = paint(dim, p.label+" ?")
			continue
		}
		segs[i] = paint(dim, p.label) + " " + paint(levels[th.Level(p.value)], p.percent())
		if p.reset != "" {
			segs[i] += " " + paint(dim, p.reset)
		}
	}
	line := strings.Join(segs, " "+paint(dim, "·")+" ")
	if stale && slices.ContainsFunc(ps, func(p part) bool { return !p.live }) {
		line += " " + paint(dim, "?")
	}
	return line
}

func Tmux(u *usage.Usage, th Thresholds, c TmuxColors, scoped Scoped, stale bool, now time.Time) string {
	line := join(parts(u, th, scoped, now), th, stale, c.Levels, c.Dim, func(color, s string) string {
		return "#[fg=" + color + "]" + s
	})
	if line == "" {
		return ""
	}
	// Not push-default/pop-default: pop-default resets the default to
	// status-style, so a later #[default] would lose status-right-style.
	return line + "#[fg=default]"
}

var levelCodes = [3]string{"32", "33", "31"}

func paint(color bool, code, s string) string {
	if !color {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

// Line is Tmux as plain text, or with ANSI colors. With cols > 0 it leaves
// out the reset times, then limits from the end, until the line fits.
func Line(u *usage.Usage, th Thresholds, scoped Scoped, stale, color bool, cols int, now time.Time) string {
	ps := parts(u, th, scoped, now)
	format := func(color bool) string {
		return join(ps, th, stale, levelCodes, "2", func(code, s string) string { return paint(color, code, s) })
	}
	fits := func() bool { return cols <= 0 || utf8.RuneCountInString(format(false)) <= cols }
	if !fits() {
		for i := range ps {
			ps[i].reset = ""
		}
	}
	for len(ps) > 0 && !fits() {
		ps = ps[:len(ps)-1]
	}
	return format(color)
}

var windows = map[string]time.Duration{
	usage.KindSession:      5 * time.Hour,
	usage.KindWeeklyAll:    7 * 24 * time.Hour,
	usage.KindWeeklyScoped: 7 * 24 * time.Hour,
}

// tickCell returns the cell, in a bar of width cells, that marks how much of
// the limit's window has elapsed, or -1 when that is not known.
func tickCell(l usage.Limit, width int, now time.Time) int {
	if l.ResetsAt == nil || l.Expired(now) {
		return -1
	}
	window, left := windows[l.Kind], l.ResetsAt.Sub(now)
	if left > window {
		return -1
	}
	return int(time.Duration(width) * (window - left) / window)
}

func drawBar(width, filled, tick int, color bool, code string) string {
	full := func(n int) string { return paint(color, code, strings.Repeat("█", n)) }
	empty := func(n int) string { return paint(color, "2", strings.Repeat("░", n)) }
	switch {
	case tick < 0:
		return full(filled) + empty(width-filled)
	case tick < filled:
		// Reverse video keeps the cell filled behind the tick.
		return full(tick) + paint(color, code+";7", "│") + full(filled-tick-1) + empty(width-filled)
	}
	return full(filled) + empty(tick-filled) + "│" + empty(width-tick-1)
}

// Terminal fits lines into cols columns by shortening the bars, then leaving
// out the reset dates, then the bars; cols <= 0 means no limit.
func Terminal(w io.Writer, u *usage.Usage, th Thresholds, color bool, cols int, now time.Time) {
	limits := u.AllLimits()
	if len(limits) == 0 {
		fmt.Fprintln(w, "No plan limits reported")
	}
	width := len("Extra usage")
	for _, l := range limits {
		width = max(width, len(Label(l)))
	}

	resets := make([]string, len(limits))
	dates := make([]string, len(limits))
	longest, longestUndated := 0, 0
	for i, l := range limits {
		if l.ResetsAt == nil {
			continue
		}
		local := l.ResetsAt.In(now.Location()).Round(time.Minute)
		when := local.Format("15:04")
		if l.ResetsAt.Sub(now) > 24*time.Hour {
			when = local.Format("Mon 2 Jan 15:04")
		}
		in := Remaining(l.ResetsAt.Sub(now))
		if in != "now" {
			in = "in " + in
		}
		resets[i] = "  resets " + in
		dates[i] = " (" + when + ")"
		longestUndated = max(longestUndated, len(resets[i]))
		longest = max(longest, len(resets[i])+len(dates[i]))
	}

	const maxBar, minBar = 30, 10
	bar := maxBar
	if cols > 0 {
		fixed := width + len("  ") + len(" 100.0%")
		bar = min(maxBar, cols-fixed-longest)
		if bar < minBar {
			clear(dates)
			bar = min(maxBar, cols-fixed-longestUndated)
		}
		if bar < minBar {
			bar = 0
		}
	}

	for i, l := range limits {
		p := l.Value()
		code := levelCodes[th.Level(p)]
		percent := fmt.Sprintf("%5.1f%%", math.Floor(p*10)/10)
		if l.Expired(now) {
			p, code, percent = 0, "2", fmt.Sprintf("%6s", "?")
		}
		line := fmt.Sprintf("%-*s  ", width, Label(l))
		if bar > 0 {
			filled := int(min(max(p, 0), 100)/100*float64(bar) + 0.5)
			line += drawBar(bar, filled, tickCell(l, bar, now), color, code) + " "
		}
		line += paint(color, code, percent)
		if resets[i] != "" {
			line += paint(color, "2", resets[i]+dates[i])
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
