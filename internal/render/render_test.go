package render

import (
	"bytes"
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
	got := Tmux(parse(t, sample), Thresholds{50, 80}, c, false, now)
	want := "#[fg=d]5h #[fg=g]27% #[fg=d]4h10m #[fg=d]· #[fg=d]wk #[fg=g]4%"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestTmuxStaleAndColors(t *testing.T) {
	c := TmuxColors{Levels: [3]string{"g", "y", "r"}, Dim: "d"}
	u := parse(t, `{"limits":[{"kind":"session","percent":85},{"kind":"weekly_all","percent":60}]}`)
	got := Tmux(u, Thresholds{50, 80}, c, true, now)
	want := "#[fg=d]5h #[fg=r]85% #[fg=d]· #[fg=d]wk #[fg=y]60% #[fg=d]?"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestTmuxEmpty(t *testing.T) {
	u := parse(t, `{"limits":[{"kind":"weekly_scoped","percent":10}]}`)
	if got := Tmux(u, Thresholds{50, 80}, TmuxColors{}, false, now); got != "" {
		t.Errorf("got %q, want empty", got)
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
	if n := strings.Count(lines[0], "█"); n != 8 {
		t.Errorf("session bar has %d filled cells, want 8", n)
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
			if n := strings.Count(line, "█") + strings.Count(line, "░"); n != c.bar {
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
	if !strings.HasSuffix(buf.String(), "  resets now (17:00)\n") {
		t.Errorf("got %q", buf.String())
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
