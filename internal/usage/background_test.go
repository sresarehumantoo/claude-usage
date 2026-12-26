package usage

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newClaimFetcher(t *testing.T) *Fetcher {
	t.Helper()
	return &Fetcher{CacheFile: filepath.Join(t.TempDir(), "cache", "usage.json")}
}

func TestClaimRefreshOnceUntilReleased(t *testing.T) {
	f := newClaimFetcher(t)
	if !f.ClaimRefresh(time.Minute) {
		t.Fatal("first claim refused")
	}
	if f.ClaimRefresh(time.Minute) {
		t.Error("second claim granted while the first is running")
	}
	f.ReleaseRefresh()
	if !f.ClaimRefresh(time.Minute) {
		t.Error("claim refused after release")
	}
}

func TestClaimRefreshExpiredMarkerRace(t *testing.T) {
	f := newClaimFetcher(t)
	marker := f.CacheFile + ".refreshing"
	for i := 0; i < 200; i++ {
		if !f.ClaimRefresh(time.Minute) && i == 0 {
			t.Fatal("first claim refused")
		}
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(marker, old, old); err != nil {
			t.Fatal(err)
		}
		var claims atomic.Int32
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if f.ClaimRefresh(time.Minute) {
					claims.Add(1)
				}
			}()
		}
		wg.Wait()
		if n := claims.Load(); n != 1 {
			t.Fatalf("trial %d: %d of 8 callers took over an expired marker, want 1", i, n)
		}
	}
}

func TestClaimRefreshWhileFetching(t *testing.T) {
	f := newClaimFetcher(t)
	g := rooted(t, f)
	unlock, err := g.lock(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if f.ClaimRefresh(time.Minute) {
		t.Error("claim granted while a fetch holds the lock")
	}
	unlock()
	if !f.ClaimRefresh(time.Minute) {
		t.Error("claim refused after the fetch")
	}
}

func TestClaimRefreshWithoutUsableCache(t *testing.T) {
	if (&Fetcher{}).ClaimRefresh(time.Minute) {
		t.Error("claim granted without a cache file")
	}
	f := newClaimFetcher(t)
	if err := os.WriteFile(filepath.Dir(f.CacheFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if f.ClaimRefresh(time.Minute) {
		t.Error("claim granted with a file in place of the cache directory")
	}
}

func TestClaimRefreshDuringBackoff(t *testing.T) {
	now := time.Now()
	for _, tt := range []struct {
		name string
		fl   failure
		want bool
	}{
		{"backing off", failure{Until: now.Add(time.Hour), Status: 500}, false},
		{"retry after", failure{RetryAfter: now.Add(time.Hour), Status: 429}, false},
		{"token error", failure{Until: now.Add(time.Hour), TokenErr: true}, false},
		{"refused token checked recently", failure{Until: now.Add(time.Hour), Status: 401, Checked: now}, false},
		{"refused token due a check", failure{Until: now.Add(time.Hour), Status: 401, Checked: now.Add(-time.Hour)}, true},
		{"backoff over", failure{Until: now.Add(-time.Second), Status: 500}, true},
		{"backoff from before the clock was set back", failure{Until: now.Add(5 * time.Hour), Status: 500}, true},
		{"retry after from before the clock was set back", failure{RetryAfter: now.Add(5 * time.Hour), Status: 429}, true},
		{"token check from before the clock was set back", failure{Until: now.Add(time.Hour), Status: 401, Checked: now.Add(30 * time.Minute)}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newClaimFetcher(t)
			rooted(t, f).writeFailure(tt.fl)
			if got := f.ClaimRefresh(time.Hour); got != tt.want {
				t.Errorf("ClaimRefresh = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestClaimRefreshMarkerFromTheFuture(t *testing.T) {
	for skew, want := range map[time.Duration]bool{500 * time.Millisecond: false, time.Hour: true} {
		f := newClaimFetcher(t)
		if !f.ClaimRefresh(time.Minute) {
			t.Fatal("first claim refused")
		}
		at := time.Now().Add(skew)
		if err := os.Chtimes(f.CacheFile+".refreshing", at, at); err != nil {
			t.Fatal(err)
		}
		if got := f.ClaimRefresh(time.Minute); got != want {
			t.Errorf("marker %v ahead: claim = %v, want %v", skew, got, want)
		}
	}
}

func TestClaimRefreshUnwritableMarker(t *testing.T) {
	f := newClaimFetcher(t)
	if err := os.MkdirAll(f.CacheFile+".refreshing", 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(f.CacheFile+".refreshing", old, old); err != nil {
		t.Fatal(err)
	}
	if f.ClaimRefresh(time.Minute) {
		t.Error("claim granted with a directory in place of the marker")
	}
}
