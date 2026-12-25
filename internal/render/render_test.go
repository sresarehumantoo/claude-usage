package render

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/sresarehumantoo/claude-usage/internal/usage"
)

var now = time.Date(2026, 12, 8, 18, 0, 0, 0, time.UTC)

func parse(t *testing.T, body string) *usage.Usage {
	t.Helper()
	u, err := usage.Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	return u
}

const sample = `{"limits":[
	{"kind":"session","percent":28,"percent_precise":27.4,"resets_at":"2026-12-08T22:10:00Z"},
	{"kind":"weekly_all","percent":4,"percent_precise":3.6,"resets_at":"2026-12-15T17:00:00Z"},
	{"kind":"weekly_scoped","percent":90,"resets_at":"2026-12-15T17:00:00Z","scope":{"model":{"display_name":"Fable"}}}
],"extra_usage":{"is_enabled":true,"utilization":12}}`

func TestRemaining(t *testing.T) {
	tests := []struct {
		d    time.Duration
		want string
	}{
		{-time.Minute, "now"},
		{0, "now"},
		{29 * time.Second, "now"},
		{30 * time.Second, "1m"},
		{90 * time.Second, "2m"},
		{59 * time.Minute, "59m"},
		{4*time.Hour + 5*time.Minute, "4h05m"},
		{6*24*time.Hour + 23*time.Hour, "6d23h"},
	}
	for _, tt := range tests {
		if got := Remaining(tt.d); got != tt.want {
			t.Errorf("Remaining(%v) = %q, want %q", tt.d, got, tt.want)
		}
	}
}

func TestLevel(t *testing.T) {
	th := Thresholds{Warn: 50, Crit: 80}
	for p, want := range map[float64]int{0: 0, 49.9: 0, 50: 1, 79.9: 1, 80: 2, 120: 2} {
		if got := th.Level(p); got != want {
			t.Errorf("Level(%v) = %d, want %d", p, got, want)
		}
	}
}

func TestTmux(t *testing.T) {
	c := TmuxColors{Levels: [3]string{"g", "y", "r"}, Dim: "d"}
	got := Tmux(parse(t, sample), Thresholds{50, 80}, c, ScopedOff, false, now)
	want := "#[fg=d]5h #[fg=g]27% #[fg=d]4h10m #[fg=d]· #[fg=d]wk #[fg=g]3%#[fg=default]"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestTmuxStaleAndColors(t *testing.T) {
	c := TmuxColors{Levels: [3]string{"g", "y", "r"}, Dim: "d"}
	u := parse(t, `{"limits":[{"kind":"session","percent":85},{"kind":"weekly_all","percent":60}]}`)
	got := Tmux(u, Thresholds{50, 80}, c, ScopedOff, true, now)
	want := "#[fg=d]5h #[fg=r]85% #[fg=d]· #[fg=d]wk #[fg=y]60% #[fg=d]?#[fg=default]"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestTmuxRoundsDown(t *testing.T) {
	c := TmuxColors{Levels: [3]string{"g", "y", "r"}, Dim: "d"}
	for p, want := range map[string]string{
		"49.9":  "#[fg=g]49%",
		"50":    "#[fg=y]50%",
		"79.6":  "#[fg=y]79%",
		"79.99": "#[fg=y]79%",
		"80":    "#[fg=r]80%",
		"99.7":  "#[fg=r]99%",
		"100":   "#[fg=r]100%",
	} {
		u := parse(t, `{"limits":[{"kind":"weekly_all","percent":0,"percent_precise":`+p+`}]}`)
		got := Tmux(u, Thresholds{50, 80}, c, ScopedOff, false, now)
		if want := "#[fg=d]wk " + want + "#[fg=default]"; got != want {
			t.Errorf("%s: got %q, want %q", p, got, want)
		}
	}
}

func TestTmuxEmpty(t *testing.T) {
	u := parse(t, `{"limits":[{"kind":"weekly_scoped","percent":10}]}`)
	if got := Tmux(u, Thresholds{50, 80}, TmuxColors{}, ScopedOff, false, now); got != "" {
		t.Errorf("got %q, want empty", got)
	}
}

func TestTmuxScoped(t *testing.T) {
	const (
		wk    = `{"kind":"weekly_all","percent":4}`
		reset = `,"resets_at":"2026-12-15T17:00:00Z"`
	)
	scopedLimit := func(name, percent, extra string) string {
		return `{"kind":"weekly_scoped","percent":` + percent + extra + `,"scope":{"model":{"display_name":"` + name + `"}}}`
	}
	body := func(limits ...string) string {
		return `{"limits":[` + strings.Join(limits, ",") + `]}`
	}
	tests := []struct {
		name   string
		body   string
		scoped Scoped
		want   string
	}{
		{"off hides critical", body(wk, scopedLimit("Fable", "90", reset)), ScopedOff, "#[fg=d]wk #[fg=g]4%"},
		{"always shows low without a reset time", body(wk, scopedLimit("Fable", "12", reset)), ScopedAlways,
			"#[fg=d]wk #[fg=g]4% #[fg=d]· #[fg=d]fable #[fg=g]12%"},
		{"warn hides below threshold", body(wk, scopedLimit("Fable", "49", `,"percent_precise":49.9`+reset)), ScopedWarn,
			"#[fg=d]wk #[fg=g]4%"},
		{"warn shows at threshold", body(wk, scopedLimit("Fable", "50", reset)), ScopedWarn,
			"#[fg=d]wk #[fg=g]4% #[fg=d]· #[fg=d]fable #[fg=y]50%"},
		{"warn shows critical", body(wk, scopedLimit("Opus", "85", reset)), ScopedWarn,
			"#[fg=d]wk #[fg=g]4% #[fg=d]· #[fg=d]opus #[fg=r]85% #[fg=d]6d23h"},
		{"always without scoped limits", body(wk), ScopedAlways, "#[fg=d]wk #[fg=g]4%"},
		{"warn without scoped limits", body(wk), ScopedWarn, "#[fg=d]wk #[fg=g]4%"},
		{"always multiple", body(wk, scopedLimit("Opus", "30", reset), scopedLimit("Fable", "85", reset)), ScopedAlways,
			"#[fg=d]wk #[fg=g]4% #[fg=d]· #[fg=d]opus #[fg=g]30% #[fg=d]· #[fg=d]fable #[fg=r]85% #[fg=d]6d23h"},
		{"warn multiple", body(wk, scopedLimit("Opus", "30", reset), scopedLimit("Fable", "85", reset)), ScopedWarn,
			"#[fg=d]wk #[fg=g]4% #[fg=d]· #[fg=d]fable #[fg=r]85% #[fg=d]6d23h"},
		{"no reset time or name", body(wk, `{"kind":"weekly_scoped","percent":7}`), ScopedAlways,
			"#[fg=d]wk #[fg=g]4% #[fg=d]· #[fg=d]scoped #[fg=g]7%"},
		{"scoped only", body(scopedLimit("Fable", "60", "")), ScopedWarn, "#[fg=d]fable #[fg=y]60%"},
		{"tmux syntax in name", body(scopedLimit("#(touch /tmp/x)#[fg=red]Opus", "12", "")), ScopedAlways,
			"#[fg=d]scoped #[fg=g]12%"},
		{"name with nothing safe", body(scopedLimit("#[]#()", "12", "")), ScopedAlways, "#[fg=d]scoped #[fg=g]12%"},
		{"claude and version dropped", body(scopedLimit("Claude Opus 4.5", "12", "")), ScopedAlways, "#[fg=d]opus #[fg=g]12%"},
		{"multi-word name", body(scopedLimit("Claude Opus Max 4", "12", "")), ScopedAlways, "#[fg=d]opus-max #[fg=g]12%"},
		{"punctuation between words", body(scopedLimit("Opus - Max", "12", "")), ScopedAlways, "#[fg=d]opus-max #[fg=g]12%"},
		{"parenthetical dropped", body(scopedLimit("Claude Sonnet 4.5 (1M context)", "12", "")), ScopedAlways, "#[fg=d]sonnet #[fg=g]12%"},
		{"tmux syntax after a name", body(scopedLimit("Opus#[fg=red]", "12", "")), ScopedAlways, "#[fg=d]opus-fg-red #[fg=g]12%"},
		{"name that is only claude", body(scopedLimit("Claude", "12", "")), ScopedAlways, "#[fg=d]claude #[fg=g]12%"},
		{"name that is only a version", body(scopedLimit("4.5", "12", "")), ScopedAlways, "#[fg=d]4-5 #[fg=g]12%"},
	}
	c := TmuxColors{Levels: [3]string{"g", "y", "r"}, Dim: "d"}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Tmux(parse(t, tt.body), Thresholds{50, 80}, c, tt.scoped, false, now)
			if want := tt.want + "#[fg=default]"; got != want {
				t.Errorf("got  %q\nwant %q", got, want)
			}
		})
	}
}

func TestTerminal(t *testing.T) {
	var buf bytes.Buffer
	Terminal(&buf, parse(t, sample), Thresholds{50, 80}, false, 0, now)
	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("got %d lines:\n%s", len(lines), buf.String())
	}
	for i, prefix := range []string{"Session (5h)", "Weekly ", "Weekly Fable", "Extra usage"} {
		if !strings.HasPrefix(lines[i], prefix) {
			t.Errorf("line %d = %q, want prefix %q", i, lines[i], prefix)
		}
	}
	for _, s := range []string{"27.4%", "resets in 4h10m (22:10)", "resets in 6d23h (Tue 15 Dec 17:00)", "on, 12% of monthly limit used"} {
		if !strings.Contains(buf.String(), s) {
			t.Errorf("output lacks %q:\n%s", s, buf.String())
		}
	}
	if strings.Contains(buf.String(), "\x1b[") {
		t.Error("escape codes with color off")
	}
	if want := "  █████│██" + strings.Repeat("░", 22) + "  27.4%"; !strings.Contains(lines[0], want) {
		t.Errorf("session line %q lacks %q, 8 filled cells with a tick", lines[0], want)
	}
}

func TestTerminalTick(t *testing.T) {
	full, empty := func(n int) string { return strings.Repeat("█", n) }, func(n int) string { return strings.Repeat("░", n) }
	limit := func(kind, percent, resetsAt string) string {
		return `{"kind":"` + kind + `","percent":` + percent + `,"resets_at":"` + resetsAt + `"}`
	}
	for _, tt := range []struct{ name, limit, want string }{
		{"in the filled part", limit("weekly_all", "60", "2026-12-14T07:00:00Z"), full(6) + "│" + full(11) + empty(12)},
		{"in the empty part", limit("weekly_all", "10", "2026-12-12T06:00:00Z"), full(3) + empty(12) + "│" + empty(14)},
		{"in the last filled cell", limit("session", "50", "2026-12-08T20:35:00Z"), full(14) + "│" + empty(15)},
		{"in the first empty cell", limit("session", "50", "2026-12-08T20:30:00Z"), full(15) + "│" + empty(14)},
		{"per-model limit", limit("weekly_scoped", "0", "2026-12-12T06:00:00Z"), empty(15) + "│" + empty(14)},
		{"full bar", limit("session", "130", "2026-12-08T20:30:00Z"), full(15) + "│" + full(14)},
		{"window just started", limit("session", "0", "2026-12-08T23:00:00Z"), "│" + empty(29)},
		{"window about to end", limit("weekly_all", "100", "2026-12-08T18:00:00.000000001Z"), full(29) + "│"},
		{"before the window", limit("session", "50", "2026-12-08T23:00:01Z"), full(15) + empty(15)},
		{"expired", limit("session", "50", "2026-12-08T18:00:00Z"), empty(30)},
		{"no reset time", `{"kind":"session","percent":50}`, full(15) + empty(15)},
		{"unknown kind", limit("monthly", "50", "2026-12-08T20:30:00Z"), full(15) + empty(15)},
	} {
		u := parse(t, `{"limits":[`+tt.limit+`]}`)
		for _, color := range []bool{false, true} {
			var buf bytes.Buffer
			Terminal(&buf, u, Thresholds{50, 80}, color, 0, now)
			if !slices.Contains(strings.Fields(stripANSI(buf.String())), tt.want) {
				t.Errorf("%s, color %v: got %q, want %q", tt.name, color, buf.String(), tt.want)
			}
		}
	}
}

func TestTerminalTickColors(t *testing.T) {
	for percent, want := range map[string]string{
		"60": "\x1b[33m" + strings.Repeat("█", 15) + "\x1b[0m\x1b[33;7m│\x1b[0m\x1b[33m██\x1b[0m",
		"10": "\x1b[2m" + strings.Repeat("░", 12) + "\x1b[0m│\x1b[2m" + strings.Repeat("░", 14) + "\x1b[0m",
	} {
		var buf bytes.Buffer
		Terminal(&buf, parse(t, `{"limits":[{"kind":"session","percent":`+percent+`,"resets_at":"2026-12-08T20:30:00Z"}]}`), Thresholds{50, 80}, true, 0, now)
		if !strings.Contains(buf.String(), want) {
			t.Errorf("%s%%: %q lacks %q", percent, buf.String(), want)
		}
	}
}

func TestTerminalWidth(t *testing.T) {
	var natural bytes.Buffer
	Terminal(&natural, parse(t, sample), Thresholds{50, 80}, false, 0, now)
	for _, c := range []struct {
		cols, bar int
		dates     bool
	}{
		{120, 30, true},
		{87, 30, true},
		{80, 23, true},
		{60, 22, false},
		{50, 12, false},
		{40, 0, false},
	} {
		var buf bytes.Buffer
		Terminal(&buf, parse(t, sample), Thresholds{50, 80}, false, c.cols, now)
		if c.cols >= 87 && buf.String() != natural.String() {
			t.Errorf("%d columns: got\n%s\nwant the natural layout\n%s", c.cols, buf.String(), natural.String())
		}
		lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
		// The first three are the limits; the extra usage line is not shortened.
		for _, line := range lines[:3] {
			if n := utf8.RuneCountInString(line); n > c.cols {
				t.Errorf("%d columns: %d wide: %q", c.cols, n, line)
			}
			if n := strings.Count(line, "█") + strings.Count(line, "░") + strings.Count(line, "│"); n != c.bar {
				t.Errorf("%d columns: bar of %d, want %d: %q", c.cols, n, c.bar, line)
			}
			if _, reset, _ := strings.Cut(line, "resets"); strings.Contains(reset, "(") != c.dates {
				t.Errorf("%d columns: dates shown = %v, want %v: %q", c.cols, !c.dates, c.dates, line)
			}
		}
		if !strings.Contains(lines[0], "27.4%  resets in 4h10m") {
			t.Errorf("%d columns: %q lost the percent or reset time", c.cols, lines[0])
		}
	}
}

func TestTerminalResetInThePast(t *testing.T) {
	var buf bytes.Buffer
	Terminal(&buf, parse(t, `{"limits":[{"kind":"session","percent":100,"resets_at":"2026-12-08T17:00:00Z"}]}`), Thresholds{50, 80}, false, 0, now)
	want := "Session (5h)  " + strings.Repeat("░", 30) + "      ?  resets now (17:00)\n"
	if !strings.HasSuffix(buf.String(), want) {
		t.Errorf("got  %q\nwant %q, without the old percent", buf.String(), want)
	}
}

func TestTerminalRoundsResetClock(t *testing.T) {
	for resetsAt, want := range map[string]string{
		"2026-12-08T22:09:59.94Z": "resets in 4h10m (22:10)",
		"2026-12-08T22:10:00.13Z": "resets in 4h10m (22:10)",
		"2026-12-08T23:59:59.9Z":  "resets in 6h00m (00:00)",
		"2026-12-14T23:59:59.9Z":  "resets in 6d6h (Tue 15 Dec 00:00)",
	} {
		var buf bytes.Buffer
		Terminal(&buf, parse(t, `{"limits":[{"kind":"session","percent":5,"resets_at":"`+resetsAt+`"}]}`), Thresholds{50, 80}, false, 0, now)
		if !strings.Contains(buf.String(), want) {
			t.Errorf("%s: output lacks %q: %q", resetsAt, want, buf.String())
		}
	}
}

func TestTerminalExpiresAtTheExactReset(t *testing.T) {
	for resetsAt, expired := range map[string]bool{
		"2026-12-08T17:59:59.9Z": true,
		"2026-12-08T18:00:00.1Z": false,
	} {
		var buf bytes.Buffer
		Terminal(&buf, parse(t, `{"limits":[{"kind":"session","percent":5,"resets_at":"`+resetsAt+`"}]}`), Thresholds{50, 80}, false, 0, now)
		if got := strings.Contains(buf.String(), "?"); got != expired || !strings.Contains(buf.String(), "resets now (18:00)") {
			t.Errorf("%s: expired = %v, want %v: %q", resetsAt, got, expired, buf.String())
		}
	}
}

func TestTmuxResetInThePast(t *testing.T) {
	c := TmuxColors{Levels: [3]string{"g", "y", "r"}, Dim: "d"}
	u := parse(t, `{"limits":[
		{"kind":"session","percent":85,"resets_at":"2026-12-08T17:00:00Z"},
		{"kind":"weekly_all","percent":60,"resets_at":"2026-12-15T17:00:00Z"},
		{"kind":"weekly_scoped","percent":90,"resets_at":"2026-12-08T17:00:00Z","scope":{"model":{"display_name":"Fable"}}}
	]}`)
	for scoped, want := range map[Scoped]string{
		ScopedWarn:   "#[fg=d]5h ? #[fg=d]· #[fg=d]wk #[fg=y]60%#[fg=default]",
		ScopedAlways: "#[fg=d]5h ? #[fg=d]· #[fg=d]wk #[fg=y]60% #[fg=d]· #[fg=d]fable ?#[fg=default]",
	} {
		if got := Tmux(u, Thresholds{50, 80}, c, scoped, false, now); got != want {
			t.Errorf("%s: got  %q\nwant %q", scoped, got, want)
		}
	}
}

func TestTerminalNoLimits(t *testing.T) {
	for body, want := range map[string]string{
		`{"limits":[]}`: "No plan limits reported\n",
		`{"limits":[],"extra_usage":{"is_enabled":false}}`: "No plan limits reported\nExtra usage  off\n",
	} {
		var buf bytes.Buffer
		Terminal(&buf, parse(t, body), Thresholds{50, 80}, false, 0, now)
		if buf.String() != want {
			t.Errorf("%s: got %q, want %q", body, buf.String(), want)
		}
	}
}

func TestTerminalRoundsDown(t *testing.T) {
	for p, want := range map[string]string{
		"79.94": "\x1b[33m 79.9%",
		"79.96": "\x1b[33m 79.9%",
		"80":    "\x1b[31m 80.0%",
		"99.97": "\x1b[31m 99.9%",
	} {
		var buf bytes.Buffer
		Terminal(&buf, parse(t, `{"limits":[{"kind":"weekly_all","percent":0,"percent_precise":`+p+`}]}`), Thresholds{50, 80}, true, 0, now)
		if !strings.Contains(buf.String(), want) {
			t.Errorf("%s: output lacks %q:\n%q", p, want, buf.String())
		}
	}
}

func TestLine(t *testing.T) {
	th := Thresholds{50, 80}
	tests := []struct {
		name   string
		body   string
		scoped Scoped
		stale  bool
		want   string
	}{
		{"off", sample, ScopedOff, false, "5h 27% 4h10m · wk 3%"},
		{"scoped warn", sample, ScopedWarn, false, "5h 27% 4h10m · wk 3% · fable 90% 6d23h"},
		{"stale", sample, ScopedOff, true, "5h 27% 4h10m · wk 3% ?"},
		{"empty", `{"limits":[]}`, ScopedOff, true, ""},
		{"only hidden scoped", `{"limits":[{"kind":"weekly_scoped","percent":10}]}`, ScopedWarn, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Line(parse(t, tt.body), th, tt.scoped, tt.stale, false, 0, now); got != tt.want {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestCriticalLimitsShowTheirResetTime(t *testing.T) {
	const (
		session = `{"kind":"session","percent":27,"resets_at":"2026-12-08T22:11:00Z"}`
		in      = `,"resets_at":"2026-12-11T12:00:00Z"}`
		past    = `,"resets_at":"2026-12-08T17:00:00Z"}`
		fable   = `{"kind":"weekly_scoped","scope":{"model":{"display_name":"Fable"}},"percent":`
		weekly  = `{"kind":"weekly_all","percent":`
	)
	for _, tt := range []struct{ limits, want, tmux string }{
		{session + "," + weekly + "100" + in, "5h 27% 4h11m · wk 100% 2d18h",
			"#[fg=d]5h #[fg=g]27% #[fg=d]4h11m #[fg=d]· #[fg=d]wk #[fg=r]100% #[fg=d]2d18h#[fg=default]"},
		{weekly + "80" + in, "wk 80% 2d18h", "#[fg=d]wk #[fg=r]80% #[fg=d]2d18h#[fg=default]"},
		{weekly + "79.9" + in, "wk 79%", "#[fg=d]wk #[fg=y]79%#[fg=default]"},
		{weekly + "100}", "wk 100%", "#[fg=d]wk #[fg=r]100%#[fg=default]"},
		{weekly + "100" + past, "wk ?", "#[fg=d]wk ?#[fg=default]"},
		{fable + "85" + in, "fable 85% 2d18h", "#[fg=d]fable #[fg=r]85% #[fg=d]2d18h#[fg=default]"},
		{fable + "85" + past, "fable ?", "#[fg=d]fable ?#[fg=default]"},
	} {
		u := parse(t, `{"limits":[`+tt.limits+`]}`)
		if got := Line(u, Thresholds{50, 80}, ScopedAlways, false, false, 0, now); got != tt.want {
			t.Errorf("Line: got %q, want %q", got, tt.want)
		}
		c := TmuxColors{Levels: [3]string{"g", "y", "r"}, Dim: "d"}
		if got := Tmux(u, Thresholds{50, 80}, c, ScopedAlways, false, now); got != tt.tmux {
			t.Errorf("Tmux: got %q, want %q", got, tt.tmux)
		}
	}
}

func TestLineColors(t *testing.T) {
	u := parse(t, `{"limits":[{"kind":"session","percent":85},{"kind":"weekly_all","percent":60,"percent_precise":49.9}]}`)
	got := Line(u, Thresholds{50, 80}, ScopedOff, true, true, 0, now)
	want := "\x1b[2m5h\x1b[0m \x1b[31m85%\x1b[0m \x1b[2m·\x1b[0m \x1b[2mwk\x1b[0m \x1b[32m49%\x1b[0m \x1b[2m?\x1b[0m"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if got := Line(u, Thresholds{40, 90}, ScopedOff, false, true, 0, now); !strings.Contains(got, "\x1b[33m85%") || !strings.Contains(got, "\x1b[33m49%") {
		t.Errorf("--warn 40 --crit 90: %q", got)
	}
}

func TestLineWidth(t *testing.T) {
	u := parse(t, sample)
	for cols, want := range map[int]string{
		0:  "5h 27% 4h10m · wk 3% · fable 90% 6d23h ?",
		40: "5h 27% 4h10m · wk 3% · fable 90% 6d23h ?",
		39: "5h 27% · wk 3% · fable 90% ?",
		28: "5h 27% · wk 3% · fable 90% ?",
		27: "5h 27% · wk 3% ?",
		16: "5h 27% · wk 3% ?",
		15: "5h 27% ?",
		7:  "",
	} {
		if got := Line(u, Thresholds{50, 80}, ScopedAlways, true, false, cols, now); got != want {
			t.Errorf("%d columns: got %q, want %q", cols, got, want)
		}
		if got := Line(u, Thresholds{50, 80}, ScopedAlways, true, true, cols, now); stripANSI(got) != want {
			t.Errorf("%d columns with color: got %q, want %q", cols, got, want)
		}
	}
}

func stripANSI(s string) string {
	var b strings.Builder
	for {
		i := strings.Index(s, "\x1b[")
		if i < 0 {
			return b.String() + s
		}
		b.WriteString(s[:i])
		s = s[i+strings.IndexByte(s[i:], 'm')+1:]
	}
}
