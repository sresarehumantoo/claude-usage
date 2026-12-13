package main

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/sresarehumantoo/claude-usage/internal/usage"
	"golang.org/x/term"
)

var stdin io.Reader = os.Stdin

// startRefresh runs claude-usage with args in the background and does not
// wait for it.
var startRefresh = func(args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = detached()
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// refreshMarkerTTL outlasts a refresh, which gives up after 10s, so a marker
// left by a refresh that was killed only holds back others for this long.
const refreshMarkerTTL = 30 * time.Second

func refreshMarker(f *usage.Fetcher) string {
	return f.CacheFile + ".refreshing"
}

// refreshInBackground starts `claude-usage --refresh` unless one is already
// running for this cache, so the next prompt or status line has fresh data
// without this one waiting for the API.
func refreshInBackground(f *usage.Fetcher, maxAge time.Duration, configDir string) {
	if f.CacheFile == "" {
		return
	}
	marker := refreshMarker(f)
	if st, err := os.Stat(marker); err == nil && time.Since(st.ModTime()) > refreshMarkerTTL {
		os.Remove(marker)
	}
	if os.MkdirAll(filepath.Dir(marker), 0o700) != nil {
		return
	}
	mf, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	mf.Close()
	args := []string{"--refresh", "--max-age", maxAge.String()}
	if configDir != "" {
		args = append(args, "--config-dir", configDir)
	}
	if startRefresh(args) != nil {
		os.Remove(marker)
	}
}

type rateWindow struct {
	UsedPercentage *float64 `json:"used_percentage"`
	ResetsAt       *float64 `json:"resets_at"`
}

func (w *rateWindow) limit(kind string) (usage.Limit, bool) {
	if w == nil || w.UsedPercentage == nil {
		return usage.Limit{}, false
	}
	l := usage.Limit{Kind: kind, Percent: *w.UsedPercentage}
	if w.ResetsAt != nil {
		t := time.Unix(int64(*w.ResetsAt), 0)
		l.ResetsAt = &t
	}
	return l, true
}

// statusLineLimits reads the session and weekly limits from the JSON Claude
// Code passes to a statusLine command. It returns none for anything it cannot
// read, so the line falls back to the cache.
func statusLineLimits(r io.Reader) []usage.Limit {
	if f, ok := r.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		return nil
	}
	var in struct {
		RateLimits *struct {
			FiveHour *rateWindow `json:"five_hour"`
			SevenDay *rateWindow `json:"seven_day"`
		} `json:"rate_limits"`
	}
	if json.NewDecoder(io.LimitReader(r, 1<<20)).Decode(&in) != nil || in.RateLimits == nil {
		return nil
	}
	var out []usage.Limit
	if l, ok := in.RateLimits.FiveHour.limit(usage.KindSession); ok {
		out = append(out, l)
	}
	if l, ok := in.RateLimits.SevenDay.limit(usage.KindWeeklyAll); ok {
		out = append(out, l)
	}
	return out
}

// mergeLimits puts live limits in place of the cached limits of the same
// kind. cached may be nil.
func mergeLimits(live []usage.Limit, cached *usage.Usage) *usage.Usage {
	limits := slices.Clone(live)
	if cached != nil {
		for _, l := range cached.AllLimits() {
			if !slices.ContainsFunc(live, func(x usage.Limit) bool { return x.Kind == l.Kind }) {
				limits = append(limits, l)
			}
		}
	}
	rank := func(l usage.Limit) int {
		switch l.Kind {
		case usage.KindSession:
			return 0
		case usage.KindWeeklyAll:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(limits, func(a, b usage.Limit) int { return rank(a) - rank(b) })
	return &usage.Usage{Limits: limits}
}
