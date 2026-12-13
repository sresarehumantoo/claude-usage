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
