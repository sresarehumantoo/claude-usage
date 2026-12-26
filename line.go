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

// startRefresh runs claude-usage with args in the background, in dir, and does
// not wait for it.
var startRefresh = func(dir string, args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = detached()
	cmd.Dir = dir
	if wd, err := usage.WorkingDir(); err == nil {
		cmd.Env = append(cmd.Environ(), usage.WorkingDirEnv+"="+wd)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// refreshInBackground starts `claude-usage --refresh` to update the cache for
// the next call, unless ClaimRefresh says one is not needed or not useful.
// account holds the flags that choose what f fetches.
func refreshInBackground(f *usage.Fetcher, maxAge time.Duration, account []string) {
	if !f.ClaimRefresh(maxAge) {
		return
	}
	args := append([]string{"--refresh", "--max-age", maxAge.String()}, account...)
	// The caller's directory can be any the user visits, and may be one to
	// unmount or delete. ClaimRefresh checked that this one is private.
	if startRefresh(filepath.Dir(f.CacheFile), args) != nil {
		f.ReleaseRefresh()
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
	l := usage.Limit{Kind: kind, Percent: *w.UsedPercentage, Live: true}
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
// kind, and leaves out cached limits that have reset since: Claude Code drops
// a window from its JSON once it resets. cached may be nil.
func mergeLimits(live []usage.Limit, cached *usage.Usage, now time.Time) *usage.Usage {
	limits := slices.Clone(live)
	if cached != nil {
		for _, l := range cached.AllLimits() {
			if !l.Expired(now) && !slices.ContainsFunc(live, func(x usage.Limit) bool { return x.Kind == l.Kind }) {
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
