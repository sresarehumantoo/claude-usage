package usage

import (
	"context"
	"path/filepath"
	"time"
)

// refreshMarkerTTL outlasts a background refresh, which main bounds at 10s
// including the token load, so a marker left by one that was killed only
// holds back others this long.
const refreshMarkerTTL = 30 * time.Second

func (f *Fetcher) refreshMarker() string {
	return filepath.Base(f.CacheFile) + ".refreshing"
}

// ClaimRefresh reports whether the caller should start a background refresh,
// and if so marks one as started until ReleaseRefresh. It says no without a
// usable cache, since Get then refuses to fetch with a max age, while a fetch
// holds the lock or another refresh is marked as started, and while the
// backoff after a failure would keep a refresh from calling the API.
func (f *Fetcher) ClaimRefresh(maxAge time.Duration) bool {
	if f.CacheFile == "" {
		return false
	}
	g := *f
	var err error
	if g.root, err = openCache(filepath.Dir(f.CacheFile)); err != nil {
		return false
	}
	defer g.root.Close()
	// Holding the lock makes checking and replacing the marker one step, so
	// of the callers that find it expired only one claims the refresh. A
	// canceled context makes lock give up at once if it is taken.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	unlock, err := g.lock(ctx)
	if err != nil {
		return false
	}
	defer unlock()
	if fi, err := g.root.Lstat(g.refreshMarker()); err == nil {
		if age := time.Since(fi.ModTime()); age > -clockSkew && age < refreshMarkerTTL {
			return false
		}
	}
	now := time.Now()
	if fl, ok := g.readFailure(); ok {
		if fl = fl.dropFuture(now, maxAge); fl.backingOff(now, maxAge) && fl.waiting(now) {
			return false
		}
	}
	return writeFile(g.root, g.refreshMarker(), nil) == nil
}

// ReleaseRefresh removes the mark ClaimRefresh set.
func (f *Fetcher) ReleaseRefresh() {
	if f.CacheFile == "" {
		return
	}
	root, err := openCache(filepath.Dir(f.CacheFile))
	if err != nil {
		return
	}
	defer root.Close()
	_ = root.Remove(f.refreshMarker())
}
