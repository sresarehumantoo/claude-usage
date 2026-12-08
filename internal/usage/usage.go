// Package usage reads Claude Code's subscription login and fetches plan usage
// from the endpoint behind Claude Code's /usage command.
package usage

import (
	"encoding/json"
	"time"
)

// Limit kinds the API reports. Unknown kinds pass through unchanged.
const (
	KindSession      = "session"
	KindWeeklyAll    = "weekly_all"
	KindWeeklyScoped = "weekly_scoped"
)

type Window struct {
	Utilization float64    `json:"utilization"`
	ResetsAt    *time.Time `json:"resets_at"`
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

func Parse(body []byte) (*Usage, error) {
	var u Usage
	if err := json.Unmarshal(body, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

func (l Limit) Value() float64 {
	if l.PercentPrecise != nil {
		return *l.PercentPrecise
	}
	return l.Percent
}

// ScopeName is the model a scoped limit applies to, or "".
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
		out = append(out, Limit{Kind: KindSession, Percent: u.FiveHour.Utilization, ResetsAt: u.FiveHour.ResetsAt})
	}
	if u.SevenDay != nil {
		out = append(out, Limit{Kind: KindWeeklyAll, Percent: u.SevenDay.Utilization, ResetsAt: u.SevenDay.ResetsAt})
	}
	return out
}
