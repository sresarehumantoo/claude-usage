package usage

import (
	"os"
	"testing"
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
	u, err := Parse([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := u.AllLimits(); len(got) != 0 {
		t.Errorf("got %v, want none", got)
	}
}

func TestParseRejectsInvalidJSON(t *testing.T) {
	if _, err := Parse([]byte(`not json`)); err == nil {
		t.Error("want an error")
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
