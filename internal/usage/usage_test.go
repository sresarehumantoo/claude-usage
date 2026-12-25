package usage

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func loadFixture(t *testing.T) *Usage {
	t.Helper()
	body, err := os.ReadFile("testdata/usage.json")
	if err != nil {
		t.Fatal(err)
	}
	u, err := Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestAllLimitsPrefersLimitsList(t *testing.T) {
	limits := loadFixture(t).AllLimits()
	if len(limits) != 3 {
		t.Fatalf("got %d limits, want 3", len(limits))
	}
	want := []struct {
		kind  string
		value float64
		scope string
	}{
		{KindSession, 27.1, ""},
		{KindWeeklyAll, 3.6, ""},
		{KindWeeklyScoped, 0, "Fable"},
	}
	for i, w := range want {
		l := limits[i]
		if l.Kind != w.kind || l.Value() != w.value || l.ScopeName() != w.scope {
			t.Errorf("limit %d = {%s %v %q}, want {%s %v %q}", i, l.Kind, l.Value(), l.ScopeName(), w.kind, w.value, w.scope)
		}
	}
}

func TestAllLimitsFallsBackToWindows(t *testing.T) {
	u, err := Parse([]byte(`{"five_hour":{"utilization":12,"resets_at":"2026-12-08T22:10:00Z"},"seven_day":{"utilization":3}}`))
	if err != nil {
		t.Fatal(err)
	}
	limits := u.AllLimits()
	if len(limits) != 2 {
		t.Fatalf("got %d limits, want 2", len(limits))
	}
	if limits[0].Kind != KindSession || limits[0].Value() != 12 || limits[0].ResetsAt == nil {
		t.Errorf("session = %+v", limits[0])
	}
	if limits[1].Kind != KindWeeklyAll || limits[1].Value() != 3 || limits[1].ResetsAt != nil {
		t.Errorf("weekly = %+v", limits[1])
	}
}

func TestAllLimitsEmpty(t *testing.T) {
	u, err := Parse([]byte(`{"limits":[],"five_hour":null}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := u.AllLimits(); len(got) != 0 {
		t.Errorf("got %v, want none", got)
	}
}

func TestParseRejects(t *testing.T) {
	for _, body := range []string{`not json`, `{"limits":[`, `[]`, `null`, `"x"`, `{}`, `{"error":{"type":"rate_limit_error"}}`} {
		if _, err := Parse([]byte(body)); err == nil {
			t.Errorf("%s: want an error", body)
		}
	}
}

func TestParseFixtureMatchesPlainDecode(t *testing.T) {
	body, err := os.ReadFile("testdata/usage.json")
	if err != nil {
		t.Fatal(err)
	}
	var want Usage
	if err := json.Unmarshal(body, &want); err != nil {
		t.Fatal(err)
	}
	if got := loadFixture(t); !reflect.DeepEqual(got, &want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestParseToleratesBadFields(t *testing.T) {
	const good = `{"kind":"weekly_all","percent":4}`
	type lim struct {
		kind   string
		value  float64
		resets bool
		scope  string
	}
	tests := []struct {
		name string
		body string
		want []lim
	}{
		{"empty resets_at", `{"limits":[{"kind":"session","percent":5,"resets_at":""},` + good + `]}`,
			[]lim{{"session", 5, false, ""}, {"weekly_all", 4, false, ""}}},
		{"numeric resets_at", `{"limits":[{"kind":"session","percent":5,"resets_at":1765000000},` + good + `]}`,
			[]lim{{"session", 5, false, ""}, {"weekly_all", 4, false, ""}}},
		{"null resets_at", `{"limits":[{"kind":"session","percent":5,"resets_at":null},` + good + `]}`,
			[]lim{{"session", 5, false, ""}, {"weekly_all", 4, false, ""}}},
		{"garbage resets_at", `{"limits":[{"kind":"session","percent":5,"resets_at":"soon"},` + good + `]}`,
			[]lim{{"session", 5, false, ""}, {"weekly_all", 4, false, ""}}},
		{"valid resets_at", `{"limits":[{"kind":"session","percent":5,"resets_at":"2026-12-08T22:10:00Z"}]}`,
			[]lim{{"session", 5, true, ""}}},
		{"numeric string percent", `{"limits":[{"kind":"session","percent":"5"},` + good + `]}`,
			[]lim{{"session", 5, false, ""}, {"weekly_all", 4, false, ""}}},
		{"non-numeric string percent", `{"limits":[{"kind":"session","percent":"five"},` + good + `]}`,
			[]lim{{"weekly_all", 4, false, ""}}},
		{"NaN string percent", `{"limits":[{"kind":"session","percent":"NaN"},` + good + `]}`,
			[]lim{{"weekly_all", 4, false, ""}}},
		{"percent above 100", `{"limits":[{"kind":"session","percent":250},` + good + `]}`,
			[]lim{{"session", 250, false, ""}, {"weekly_all", 4, false, ""}}},
		{"huge percent", `{"limits":[{"kind":"session","percent":1e308},{"kind":"session","percent":"1000"},` + good + `]}`,
			[]lim{{"weekly_all", 4, false, ""}}},
		{"infinite percent", `{"limits":[{"kind":"session","percent":"Inf"},` + good + `]}`,
			[]lim{{"weekly_all", 4, false, ""}}},
		{"negative percent", `{"limits":[{"kind":"session","percent":-5},` + good + `]}`,
			[]lim{{"weekly_all", 4, false, ""}}},
		{"huge percent_precise", `{"limits":[{"kind":"session","percent":5,"percent_precise":1e308},` + good + `]}`,
			[]lim{{"session", 5, false, ""}, {"weekly_all", 4, false, ""}}},
		{"huge window utilization", `{"five_hour":{"utilization":1e308},"seven_day":{"utilization":4}}`,
			[]lim{{"weekly_all", 4, false, ""}}},
		{"bool percent", `{"limits":[{"kind":"session","percent":true},` + good + `]}`,
			[]lim{{"weekly_all", 4, false, ""}}},
		{"missing percent", `{"limits":[{"kind":"session"},` + good + `]}`,
			[]lim{{"session", 0, false, ""}, {"weekly_all", 4, false, ""}}},
		{"null percent", `{"limits":[{"kind":"session","percent":null},` + good + `]}`,
			[]lim{{"session", 0, false, ""}, {"weekly_all", 4, false, ""}}},
		{"only percent_precise", `{"limits":[{"kind":"session","percent":null,"percent_precise":5.5},` + good + `]}`,
			[]lim{{"session", 5.5, false, ""}, {"weekly_all", 4, false, ""}}},
		{"bad percent_precise", `{"limits":[{"kind":"session","percent":5,"percent_precise":"x"},` + good + `]}`,
			[]lim{{"session", 5, false, ""}, {"weekly_all", 4, false, ""}}},
		{"numeric kind", `{"limits":[{"kind":3,"percent":5},` + good + `]}`,
			[]lim{{"weekly_all", 4, false, ""}}},
		{"missing kind", `{"limits":[{"percent":5},` + good + `]}`,
			[]lim{{"weekly_all", 4, false, ""}}},
		{"non-object entries", `{"limits":[null,"x",7,[],` + good + `]}`,
			[]lim{{"weekly_all", 4, false, ""}}},
		{"string is_active", `{"limits":[{"kind":"session","percent":5,"is_active":"yes"},` + good + `]}`,
			[]lim{{"session", 5, false, ""}, {"weekly_all", 4, false, ""}}},
		{"string scope", `{"limits":[{"kind":"weekly_scoped","percent":5,"scope":"x"},` + good + `]}`,
			[]lim{{"weekly_scoped", 5, false, ""}, {"weekly_all", 4, false, ""}}},
		{"numeric display_name", `{"limits":[{"kind":"weekly_scoped","percent":5,"scope":{"model":{"display_name":5}}},` + good + `]}`,
			[]lim{{"weekly_scoped", 5, false, ""}, {"weekly_all", 4, false, ""}}},
		{"limits object falls back to windows", `{"limits":{},"five_hour":{"utilization":28,"utilization_precise":27.1},"seven_day":{"utilization":4}}`,
			[]lim{{"session", 27.1, false, ""}, {"weekly_all", 4, false, ""}}},
		{"limits string falls back to windows", `{"limits":"x","seven_day":{"utilization":4}}`,
			[]lim{{"weekly_all", 4, false, ""}}},
		{"all entries bad falls back to windows", `{"limits":[{"kind":"session","percent":"x"}],"seven_day":{"utilization":4}}`,
			[]lim{{"weekly_all", 4, false, ""}}},
		{"bad window", `{"five_hour":"x","seven_day":{"utilization":4}}`,
			[]lim{{"weekly_all", 4, false, ""}}},
		{"window without utilization", `{"five_hour":{"resets_at":"2026-12-08T22:10:00Z"},"seven_day":{"utilization":4}}`,
			[]lim{{"session", 0, true, ""}, {"weekly_all", 4, false, ""}}},
		{"window with null utilization", `{"five_hour":{"utilization":null},"seven_day":{"utilization":4}}`,
			[]lim{{"session", 0, false, ""}, {"weekly_all", 4, false, ""}}},
		{"window with bad resets_at", `{"five_hour":{"utilization":5,"resets_at":1765000000},"seven_day":{"utilization":4}}`,
			[]lim{{"session", 5, false, ""}, {"weekly_all", 4, false, ""}}},
		{"window with only utilization_precise", `{"five_hour":{"utilization":"x","utilization_precise":5.5}}`,
			[]lim{{"session", 5.5, false, ""}}},
		{"bad extra_usage", `{"extra_usage":"x","limits":[` + good + `]}`,
			[]lim{{"weekly_all", 4, false, ""}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u, err := Parse([]byte(tt.body))
			if err != nil {
				t.Fatal(err)
			}
			var got []lim
			for _, l := range u.AllLimits() {
				got = append(got, lim{l.Kind, l.Value(), l.ResetsAt != nil, l.ScopeName()})
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %v\nwant %v", got, tt.want)
			}
		})
	}
}

func TestParseCapsTheNumberOfLimits(t *testing.T) {
	entries := `{"kind":"session","percent":"x"},{"kind":"session","percent":5}` + strings.Repeat(`,{"kind":"weekly_scoped","percent":5}`, 29000)
	u, err := Parse([]byte(`{"limits":[` + entries + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := u.AllLimits(); len(got) != maxLimits || got[0].Kind != KindSession {
		t.Errorf("got %d limits, want the first %d usable ones", len(got), maxLimits)
	}
}

func TestParseExtraUsage(t *testing.T) {
	tests := []struct {
		body string
		want *ExtraUsage
	}{
		{`{"extra_usage":null}`, nil},
		{`{"extra_usage":"x"}`, nil},
		{`{"extra_usage":{"is_enabled":"yes","utilization":"x"}}`, &ExtraUsage{}},
		{`{"extra_usage":{"is_enabled":true,"utilization":1e308}}`, &ExtraUsage{IsEnabled: true}},
		{`{"extra_usage":{"is_enabled":true,"utilization":12}}`, &ExtraUsage{IsEnabled: true, Utilization: ptr(12.0)}},
	}
	for _, tt := range tests {
		u, err := Parse([]byte(tt.body))
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(u.ExtraUsage, tt.want) {
			t.Errorf("%s: got %+v, want %+v", tt.body, u.ExtraUsage, tt.want)
		}
	}
}

func ptr[T any](v T) *T { return &v }

func TestParseStripsControlCharacters(t *testing.T) {
	tests := []struct {
		name      string
		kind      string
		display   string
		wantKind  string
		wantScope string
	}{
		{"OSC 52 in display_name", `weekly_scoped`, `\u001b]52;c;aGk=\u0007Fable`, "weekly_scoped", "]52;c;aGk=Fable"},
		{"C1 CSI, OSC, ST and DEL", `odd\u009b31m\u007f`, `\u009d0;title\u009cFable`, "odd31m", "0;titleFable"},
		{"newlines and NUL", `a\nb\u0000c`, `Fa\r\tble`, "abc", "Fable"},
		{"long strings are capped", strings.Repeat("k", 100), strings.Repeat("é", 100), strings.Repeat("k", 64), strings.Repeat("é", 64)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := `{"limits":[{"kind":"` + tt.kind + `","percent":5,"scope":{"model":{"display_name":"` + tt.display + `"}}}]}`
			u, err := Parse([]byte(body))
			if err != nil {
				t.Fatal(err)
			}
			l := u.AllLimits()[0]
			if l.Kind != tt.wantKind || l.ScopeName() != tt.wantScope {
				t.Errorf("got {%q %q}, want {%q %q}", l.Kind, l.ScopeName(), tt.wantKind, tt.wantScope)
			}
		})
	}
}

func TestParseSkipsKindThatIsOnlyControlCharacters(t *testing.T) {
	u, err := Parse([]byte(`{"limits":[{"kind":"\u001b\u009b","percent":5},{"kind":"session","percent":1}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := u.AllLimits(); len(got) != 1 || got[0].Kind != KindSession {
		t.Errorf("got %+v, want only the session limit", got)
	}
}

func TestWindowPrefersUtilizationPrecise(t *testing.T) {
	tests := []struct {
		window string
		want   float64
	}{
		{`{"utilization":28.0,"utilization_precise":27.1}`, 27.1},
		{`{"utilization":28.0,"utilization_precise":null}`, 28},
		{`{"utilization":28.0}`, 28},
	}
	for _, tt := range tests {
		u, err := Parse([]byte(`{"five_hour":` + tt.window + `}`))
		if err != nil {
			t.Fatal(err)
		}
		if got := u.AllLimits()[0].Value(); got != tt.want {
			t.Errorf("%s: got %v, want %v", tt.window, got, tt.want)
		}
	}
}

func TestLimitExpired(t *testing.T) {
	now := time.Date(2026, 12, 8, 18, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		resetsAt *time.Time
		want     bool
	}{
		{nil, false},
		{new(now.Add(-time.Minute)), true},
		{new(now), true},
		{new(now.Add(time.Minute)), false},
	} {
		if got := (Limit{ResetsAt: c.resetsAt}).Expired(now); got != c.want {
			t.Errorf("resets at %v: Expired = %v, want %v", c.resetsAt, got, c.want)
		}
	}
}
