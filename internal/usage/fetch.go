package usage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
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
// with the fetch error. With maxAge set, a failed request is not retried for
// maxAge, or for longer if the server sent Retry-After, so a status line
// redrawing every few seconds cannot keep a rate limit tripped.
func (f *Fetcher) Get(ctx context.Context, maxAge time.Duration) (Snapshot, error) {
	cached, cachedAt, cacheErr := f.readCache()
	if cacheErr == nil && maxAge > 0 && time.Since(cachedAt) < maxAge {
		return Snapshot{Body: cached, FetchedAt: cachedAt}, nil
	}

	var err error
	if fl, ok := f.readFailure(); maxAge > 0 && ok && time.Now().Before(fl.Until) {
		err = errors.New(fl.Err)
	} else {
		var body []byte
		var retryAfter time.Duration
		body, retryAfter, err = f.fetch(ctx)
		if err == nil {
			f.writeCache(body)
			f.clearFailure()
			return Snapshot{Body: body, FetchedAt: time.Now()}, nil
		}
		if retryAfter >= 0 {
			f.writeFailure(err, max(maxAge, retryAfter))
		}
	}
	if cacheErr == nil {
		return Snapshot{Body: cached, FetchedAt: cachedAt, Stale: true}, err
	}
	return Snapshot{}, err
}

// fetch returns retryAfter < 0 when it failed before sending a request, so
// that a missing login is not throttled.
func (f *Fetcher) fetch(ctx context.Context) (body []byte, retryAfter time.Duration, err error) {
	token, err := f.Token()
	if err != nil {
		return nil, -1, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL, nil)
	if err != nil {
		return nil, -1, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("User-Agent", "claude-usage")
	resp, err := f.Client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err = io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()), fmt.Errorf("usage API returned %s", resp.Status)
	}
	if _, err := Parse(body); err != nil {
		return nil, 0, fmt.Errorf("usage API returned invalid JSON: %w", err)
	}
	return body, 0, nil
}

func parseRetryAfter(v string, now time.Time) time.Duration {
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

type failure struct {
	Until time.Time `json:"until"`
	Err   string    `json:"error"`
}

func (f *Fetcher) failureFile() string {
	return f.CacheFile + ".failed"
}

func (f *Fetcher) readFailure() (failure, bool) {
	var fl failure
	if f.CacheFile == "" {
		return fl, false
	}
	b, err := os.ReadFile(f.failureFile())
	if err != nil || json.Unmarshal(b, &fl) != nil {
		return fl, false
	}
	return fl, true
}

func (f *Fetcher) writeFailure(err error, wait time.Duration) {
	if f.CacheFile == "" {
		return
	}
	b, _ := json.Marshal(failure{Until: time.Now().Add(wait), Err: err.Error()})
	if os.MkdirAll(filepath.Dir(f.CacheFile), 0o700) == nil {
		_ = os.WriteFile(f.failureFile(), b, 0o600)
	}
}

func (f *Fetcher) clearFailure() {
	if f.CacheFile != "" {
		os.Remove(f.failureFile())
	}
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
