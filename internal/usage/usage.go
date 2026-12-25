// Package usage reads Claude Code's subscription login and fetches plan usage
// from the endpoint behind Claude Code's /usage command.
package usage

import (
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	KindSession      = "session"
	KindWeeklyAll    = "weekly_all"
	KindWeeklyScoped = "weekly_scoped"
)

type Window struct {
	Utilization        float64    `json:"utilization"`
	UtilizationPrecise *float64   `json:"utilization_precise"`
	ResetsAt           *time.Time `json:"resets_at"`
}

type Limit struct {
	Kind           string     `json:"kind"`
	Percent        float64    `json:"percent"`
	PercentPrecise *float64   `json:"percent_precise"`
	ResetsAt       *time.Time `json:"resets_at"`
	IsActive       bool       `json:"is_active"`
	Scope          *struct {
		Model *struct {
			DisplayName string `json:"display_name"`
		} `json:"model"`
	} `json:"scope"`
	// Live marks a limit that did not come from the cache, which can be stale.
	Live bool `json:"-"`
}

type ExtraUsage struct {
	IsEnabled   bool     `json:"is_enabled"`
	Utilization *float64 `json:"utilization"`
}

type Usage struct {
	FiveHour   *Window     `json:"five_hour"`
	SevenDay   *Window     `json:"seven_day"`
	Limits     []Limit     `json:"limits"`
	ExtraUsage *ExtraUsage `json:"extra_usage"`
}

// maxLimits is far more than the API sends, but keeps the output short
// whatever the response holds.
const maxLimits = 32

// Parse decodes the response field by field, since the endpoint is
// undocumented: a field of an unexpected type is dropped or defaulted, and a
// limit without a kind or a percentage is skipped, as are those after the first
// maxLimits. It only fails when the body is not a JSON object or has none of the
// fields this package knows.
func Parse(body []byte) (*Usage, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		return nil, err
	}
	known := false
	for _, k := range []string{"five_hour", "seven_day", "limits", "extra_usage"} {
		if _, ok := top[k]; ok {
			known = true
		}
	}
	if !known {
		return nil, errors.New("no usage fields in response")
	}

	u := &Usage{
		FiveHour:   parseWindow(top["five_hour"]),
		SevenDay:   parseWindow(top["seven_day"]),
		ExtraUsage: parseExtraUsage(top["extra_usage"]),
	}
	var entries []json.RawMessage
	if json.Unmarshal(top["limits"], &entries) == nil {
		for _, e := range entries {
			if len(u.Limits) == maxLimits {
				break
			}
			if l, ok := parseLimit(e); ok {
				u.Limits = append(u.Limits, l)
			}
		}
	}
	return u, nil
}

func parseLimit(raw json.RawMessage) (Limit, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return Limit{}, false
	}
	l := Limit{
		Kind:           clean(text(m["kind"])),
		PercentPrecise: percentage(m["percent_precise"]),
		ResetsAt:       timestamp(m["resets_at"]),
		IsActive:       flag(m["is_active"]),
	}
	p := percentage(m["percent"])
	if l.Kind == "" || p == nil && l.PercentPrecise == nil && (!absent(m["percent"]) || !absent(m["percent_precise"])) {
		return Limit{}, false
	}
	if p != nil {
		l.Percent = *p
	}
	if json.Unmarshal(m["scope"], &l.Scope) != nil {
		l.Scope = nil
	}
	if l.Scope != nil && l.Scope.Model != nil {
		l.Scope.Model.DisplayName = clean(l.Scope.Model.DisplayName)
	}
	return l, true
}

// absent treats a missing or null value as 0%, as the API sends before any usage.
func absent(raw json.RawMessage) bool {
	return len(raw) == 0 || string(raw) == "null"
}

func parseWindow(raw json.RawMessage) *Window {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return nil
	}
	u, p := percentage(m["utilization"]), percentage(m["utilization_precise"])
	if u == nil && p == nil && (!absent(m["utilization"]) || !absent(m["utilization_precise"])) {
		return nil
	}
	w := &Window{UtilizationPrecise: p, ResetsAt: timestamp(m["resets_at"])}
	if u != nil {
		w.Utilization = *u
	}
	return w
}

func parseExtraUsage(raw json.RawMessage) *ExtraUsage {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return nil
	}
	return &ExtraUsage{IsEnabled: flag(m["is_enabled"]), Utilization: percentage(m["utilization"])}
}

const maxLabel = 64

// clean makes a label from the API or the cache safe to print.
func clean(s string) string {
	s = stripControl(s)
	if r := []rune(s); len(r) > maxLabel {
		s = string(r[:maxLabel])
	}
	return s
}

// stripControl removes control characters, which would let text from the API
// or the cache inject terminal escape sequences.
func stripControl(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

func text(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// maxPercent leaves room for usage above 100%, in the five columns the
// terminal view has for the number.
const maxPercent = 1000

func percentage(raw json.RawMessage) *float64 {
	var f *float64
	if json.Unmarshal(raw, &f) != nil {
		v, err := strconv.ParseFloat(text(raw), 64)
		if err != nil {
			return nil
		}
		f = &v
	}
	if f == nil || math.IsNaN(*f) || *f < 0 || *f >= maxPercent {
		return nil
	}
	return f
}

func timestamp(raw json.RawMessage) *time.Time {
	t, err := time.Parse(time.RFC3339, text(raw))
	if err != nil {
		return nil
	}
	return &t
}

func flag(raw json.RawMessage) bool {
	var b bool
	return json.Unmarshal(raw, &b) == nil && b
}

func (l Limit) Value() float64 {
	if l.PercentPrecise != nil {
		return *l.PercentPrecise
	}
	return l.Percent
}

// Expired reports whether the limit has reset since it was reported, so that
// its percentage is no longer known.
func (l Limit) Expired(now time.Time) bool {
	return l.ResetsAt != nil && !l.ResetsAt.After(now)
}

func (l Limit) ScopeName() string {
	if l.Scope != nil && l.Scope.Model != nil {
		return l.Scope.Model.DisplayName
	}
	return ""
}

// AllLimits prefers the server's limits list and falls back to the older
// five_hour/seven_day fields when it is absent.
func (u *Usage) AllLimits() []Limit {
	if len(u.Limits) > 0 {
		return u.Limits
	}
	var out []Limit
	if u.FiveHour != nil {
		out = append(out, u.FiveHour.limit(KindSession))
	}
	if u.SevenDay != nil {
		out = append(out, u.SevenDay.limit(KindWeeklyAll))
	}
	return out
}

func (w *Window) limit(kind string) Limit {
	return Limit{Kind: kind, Percent: w.Utilization, PercentPrecise: w.UtilizationPrecise, ResetsAt: w.ResetsAt}
}
