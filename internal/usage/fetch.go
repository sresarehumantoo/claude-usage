package usage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const DefaultURL = "https://api.anthropic.com/api/oauth/usage"

type Fetcher struct {
	URL    string
	Client *http.Client
	// CacheFile holds the last response; empty disables caching.
	CacheFile string
	// Token supplies the access token, and is only called on a cache miss.
	Token func() (string, error)
}

type Snapshot struct {
	Body      []byte
	FetchedAt time.Time
	// Stale is set when the fetch failed and Body came from an older cache.
	Stale bool
}

// CacheFile is a per-account cache path under the user cache directory, so
// two logins never see each other's numbers.
func CacheFile(account string) string {
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = os.TempDir()
	}
	sum := sha256.Sum256([]byte(account))
	return filepath.Join(dir, "claude-usage", "usage-"+hex.EncodeToString(sum[:6])+".json")
}

// Get returns the usage body, from the cache when it is younger than maxAge.
// When a fetch fails but a cache exists, it returns the stale snapshot along
// with the fetch error.
func (f *Fetcher) Get(ctx context.Context, maxAge time.Duration) (Snapshot, error) {
	cached, cachedAt, cacheErr := f.readCache()
	if cacheErr == nil && maxAge > 0 && time.Since(cachedAt) < maxAge {
		return Snapshot{Body: cached, FetchedAt: cachedAt}, nil
	}

	body, err := f.fetch(ctx)
	if err != nil {
		if cacheErr == nil {
			return Snapshot{Body: cached, FetchedAt: cachedAt, Stale: true}, err
		}
		return Snapshot{}, err
	}
	f.writeCache(body)
	return Snapshot{Body: body, FetchedAt: time.Now()}, nil
}

func (f *Fetcher) fetch(ctx context.Context) ([]byte, error) {
	token, err := f.Token()
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("User-Agent", "claude-usage")
	resp, err := f.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("usage API returned %s", resp.Status)
	}
	if _, err := Parse(body); err != nil {
		return nil, fmt.Errorf("usage API returned invalid JSON: %w", err)
	}
	return body, nil
}

func (f *Fetcher) readCache() ([]byte, time.Time, error) {
	if f.CacheFile == "" {
		return nil, time.Time{}, os.ErrNotExist
	}
	st, err := os.Stat(f.CacheFile)
	if err != nil {
		return nil, time.Time{}, err
	}
	body, err := os.ReadFile(f.CacheFile)
	return body, st.ModTime(), err
}

// writeCache is best effort: a failed write only costs the next call a fetch.
func (f *Fetcher) writeCache(body []byte) {
	if f.CacheFile == "" {
		return
	}
	dir := filepath.Dir(f.CacheFile)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, "usage-*.tmp")
	if err != nil {
		return
	}
	_, werr := tmp.Write(body)
	cerr := tmp.Close()
	if werr != nil || cerr != nil || os.Rename(tmp.Name(), f.CacheFile) != nil {
		os.Remove(tmp.Name())
	}
}
