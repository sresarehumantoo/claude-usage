package usage

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode"
)

// TestMain points any request that bypasses the test servers at a dead proxy
// before the first one, because net/http reads the proxy environment only
// once per process.
func TestMain(m *testing.M) {
	os.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	os.Unsetenv("NO_PROXY")
	os.Unsetenv("no_proxy")
	os.Exit(m.Run())
}

const okBody = `{"limits":[{"kind":"session","percent":5}]}`

func newTestFetcher(t *testing.T, handler http.HandlerFunc) (*Fetcher, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return &Fetcher{
		URL:       srv.URL,
		Client:    srv.Client(),
		CacheFile: filepath.Join(t.TempDir(), "cache", "usage.json"),
		Token:     func(context.Context) (string, error) { return "tok", nil },
	}, &calls
}

// rooted opens f's cache directory as Get does, for tests that look inside.
func rooted(t *testing.T, f *Fetcher) *Fetcher {
	t.Helper()
	root, err := openCache(filepath.Dir(f.CacheFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	g := *f
	g.root = root
	return &g
}

func TestGetSendsAuthHeaders(t *testing.T) {
	f, _ := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("anthropic-beta"); got != "oauth-2025-04-20" {
			t.Errorf("anthropic-beta = %q", got)
		}
		w.Write([]byte(okBody))
	})
	snap, err := f.Get(context.Background(), 0)
	if err != nil || string(snap.Body) != okBody || snap.Stale {
		t.Fatalf("got %q stale=%v err=%v", snap.Body, snap.Stale, err)
	}
}

func TestGetUsesFreshCache(t *testing.T) {
	f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(okBody)) })
	for i := 0; i < 3; i++ {
		if _, err := f.Get(context.Background(), time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("server called %d times, want 1", n)
	}
}

func TestGetRefetchesWithoutMaxAge(t *testing.T) {
	f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(okBody)) })
	f.Get(context.Background(), 0)
	f.Get(context.Background(), 0)
	if n := calls.Load(); n != 2 {
		t.Errorf("server called %d times, want 2", n)
	}
}

func TestGetFallsBackToStaleCache(t *testing.T) {
	fail := false
	f, _ := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
		if fail {
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return
		}
		w.Write([]byte(okBody))
	})
	if _, err := f.Get(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	fail = true
	snap, err := f.Get(context.Background(), 0)
	if err == nil {
		t.Fatal("want the fetch error")
	}
	if !snap.Stale || string(snap.Body) != okBody {
		t.Errorf("got %q stale=%v, want the cached body", snap.Body, snap.Stale)
	}
}

func TestGetBacksOffAfterFailure(t *testing.T) {
	fail := false
	f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
		if fail {
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return
		}
		w.Write([]byte(okBody))
	})
	if _, err := f.Get(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	os.Chtimes(f.CacheFile, old, old)
	fail = true
	for i := 0; i < 3; i++ {
		snap, err := f.Get(context.Background(), time.Minute)
		if err == nil || !snap.Stale || string(snap.Body) != okBody {
			t.Fatalf("call %d: got %q stale=%v err=%v, want the stale cache and an error", i, snap.Body, snap.Stale, err)
		}
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("server called %d times, want 2", n)
	}

	fail = false
	if _, err := f.Get(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.failureFile()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("failure marker left after success: %v", err)
	}
}

func TestGetConcurrentCallersShareOneFetch(t *testing.T) {
	f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		w.Write([]byte(okBody))
	})
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			snap, err := f.Get(context.Background(), time.Minute)
			if err != nil || snap.Stale || string(snap.Body) != okBody {
				t.Errorf("got %q stale=%v err=%v", snap.Body, snap.Stale, err)
			}
		}()
	}
	wg.Wait()
	if n := calls.Load(); n != 1 {
		t.Errorf("server called %d times, want 1", n)
	}
}

func TestGetLockTimeoutFallsBackToStaleCache(t *testing.T) {
	f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(okBody)) })
	if _, err := f.Get(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	os.Chtimes(f.CacheFile, old, old)

	unlock, err := rooted(t, f).lock(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	snap, err := f.Get(ctx, time.Minute)
	if !errors.Is(err, context.DeadlineExceeded) || !snap.Stale || string(snap.Body) != okBody {
		t.Fatalf("got %q stale=%v err=%v, want the stale cache and a timeout", snap.Body, snap.Stale, err)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("server called %d times, want 1", n)
	}
}

func TestGetHonorsRetryAfter(t *testing.T) {
	f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "600")
		http.Error(w, "slow down", http.StatusTooManyRequests)
	})
	f.Get(context.Background(), time.Minute)
	fl, ok := rooted(t, f).readFailure()
	if !ok || time.Until(fl.Until) < 9*time.Minute {
		t.Fatalf("failure = %+v, %v; want a wait of about 10m", fl, ok)
	}
	f.Get(context.Background(), time.Minute)
	if n := calls.Load(); n != 1 {
		t.Errorf("server called %d times, want 1", n)
	}
}

func TestGetBackoffGrowsWithConsecutiveFailures(t *testing.T) {
	f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "slow down", http.StatusTooManyRequests)
	})
	for i, want := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute} {
		f.Get(context.Background(), time.Minute)
		fl, ok := rooted(t, f).readFailure()
		if wait := time.Until(fl.Until); !ok || fl.Count != i+1 || wait > want || wait < want-5*time.Second {
			t.Fatalf("failure %d = %+v, %v; want count %d and a wait of %v", i+1, fl, ok, i+1, want)
		}
		fl.Until = time.Now().Add(-time.Second)
		rooted(t, f).writeFailure(fl)
	}
	if n := calls.Load(); n != 3 {
		t.Errorf("server called %d times, want 3", n)
	}
}

func TestGetRetriesSoonWithoutResponse(t *testing.T) {
	for _, c := range []struct {
		maxAge, want time.Duration
	}{
		{5 * time.Minute, unreachableRetry},
		{30 * time.Second, 30 * time.Second},
	} {
		var up atomic.Bool
		f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
			if !up.Load() {
				panic(http.ErrAbortHandler)
			}
			w.Write([]byte(okBody))
		})
		rooted(t, f).writeFailure(failure{Until: time.Now().Add(-time.Second), Count: 2, Status: http.StatusTooManyRequests, Token: tokenID("tok")})
		for i := 1; i <= 3; i++ {
			for range 2 {
				if _, err := f.Get(context.Background(), c.maxAge); err == nil {
					t.Fatalf("max age %v: no error without a response", c.maxAge)
				}
			}
			fl, ok := rooted(t, f).readFailure()
			if wait := time.Until(fl.Until); !ok || fl.Count != 2 || wait > c.want || wait < c.want-5*time.Second {
				t.Fatalf("max age %v, failure %d = %+v; want count 2 and a wait of %v", c.maxAge, i, fl, c.want)
			}
			if n := calls.Load(); n != int32(i) {
				t.Fatalf("max age %v: server called %d times, want %d", c.maxAge, n, i)
			}
			fl.Until = time.Now().Add(-time.Second)
			rooted(t, f).writeFailure(fl)
		}
		up.Store(true)
		if snap, err := f.Get(context.Background(), c.maxAge); err != nil || string(snap.Body) != okBody {
			t.Errorf("max age %v: got %q, %v once the server is back", c.maxAge, snap.Body, err)
		}
	}
}

func TestBackoff(t *testing.T) {
	for _, c := range []struct {
		base     time.Duration
		failures int
		want     time.Duration
	}{
		{time.Minute, 1, time.Minute},
		{time.Minute, 3, 4 * time.Minute},
		{time.Minute, 10, maxBackoff},
		{5 * time.Minute, 4, maxBackoff},
		{time.Hour, 3, time.Hour},
		{0, 5, 0},
	} {
		if got := backoff(c.base, c.failures); got != c.want {
			t.Errorf("backoff(%v, %d) = %v, want %v", c.base, c.failures, got, c.want)
		}
	}
}

func TestGetTokenErrorIsThrottledBriefly(t *testing.T) {
	for _, c := range []struct {
		maxAge, want time.Duration
	}{
		{5 * time.Minute, tokenRetry},
		{30 * time.Second, 30 * time.Second},
	} {
		f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(okBody)) })
		var loads int
		denied := errors.New("reading the macOS Keychain: exit status 51")
		f.Token = func(context.Context) (string, error) { loads++; return "", denied }
		for i := 0; i < 3; i++ {
			if _, err := f.Get(context.Background(), c.maxAge); err == nil || !strings.Contains(err.Error(), "exit status 51") {
				t.Fatalf("max age %v, call %d: err = %v", c.maxAge, i, err)
			}
		}
		fl, ok := rooted(t, f).readFailure()
		if wait := time.Until(fl.Until); loads != 1 || !ok || fl.Count != 0 || wait > c.want || wait < c.want-5*time.Second {
			t.Errorf("max age %v: %d token loads, failure %+v; want 1 load and a wait of %v", c.maxAge, loads, fl, c.want)
		}
		f.Get(context.Background(), 0)
		if loads != 2 {
			t.Errorf("max age %v: a terminal run did not retry the token", c.maxAge)
		}

		f.Token = func(context.Context) (string, error) { return "tok", nil }
		fl.Until = time.Now().Add(-time.Second)
		rooted(t, f).writeFailure(fl)
		if snap, err := f.Get(context.Background(), c.maxAge); err != nil || string(snap.Body) != okBody || calls.Load() != 1 {
			t.Errorf("max age %v: got %q, %v after the token loaded", c.maxAge, snap.Body, err)
		}
	}
}

func TestGetTokenTimeoutBacksOff(t *testing.T) {
	f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(okBody)) })
	var loads int
	f.Token = func(ctx context.Context) (string, error) {
		loads++
		<-ctx.Done()
		return "", fmt.Errorf("reading the macOS Keychain: %w", ctx.Err())
	}
	get := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		_, err := f.Get(ctx, 5*time.Minute)
		return err
	}
	for i, want := range []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 30 * time.Minute, 30 * time.Minute} {
		if err := get(); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("timeout %d: err = %v", i+1, err)
		}
		if err := get(); err == nil || loads != i+1 {
			t.Fatalf("timeout %d: %d token loads, want the next run to wait", i+1, loads)
		}
		fl, _ := rooted(t, f).readFailure()
		if wait := time.Until(fl.Until); !fl.TokenErr || wait > want || wait < want-5*time.Second {
			t.Errorf("timeout %d: waits %v, want %v", i+1, wait.Round(time.Second), want)
		}
		fl.Until = time.Now().Add(-time.Second)
		rooted(t, f).writeFailure(fl)
	}

	// While a 401 backs off, a token check that times out also stops checks.
	fl := failure{Until: time.Now().Add(time.Hour), Status: http.StatusUnauthorized, Count: 1, Token: tokenID("old")}
	rooted(t, f).writeFailure(fl)
	loads = 0
	if err := get(); err == nil || loads != 1 {
		t.Fatalf("401 backoff: err %v after %d token loads", err, loads)
	}
	got, _ := rooted(t, f).readFailure()
	got.Checked = time.Now().Add(-tokenRetry)
	rooted(t, f).writeFailure(got)
	if get(); loads != 1 || !got.TokenErr || got.Count != 2 {
		t.Errorf("401 backoff: %d token loads, failure %+v; want no second load", loads, got)
	}
	if calls.Load() != 0 {
		t.Errorf("%d requests, want none", calls.Load())
	}
}

func TestGetTokenErrorKeepsBackoff(t *testing.T) {
	f, _ := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	})
	f.Get(context.Background(), time.Minute)
	fl, _ := rooted(t, f).readFailure()
	fl.Count, fl.Until = 5, time.Now().Add(-time.Second)
	rooted(t, f).writeFailure(fl)

	f.Token = func(context.Context) (string, error) { return "", errors.New("keychain locked") }
	f.Get(context.Background(), time.Minute)
	got, _ := rooted(t, f).readFailure()
	if wait := time.Until(got.Until); got.Count != 5 || got.Token != tokenID("tok") || !got.TokenErr || wait > tokenRetry || wait < tokenRetry-5*time.Second {
		t.Errorf("failure after a token error = %+v, want count 5, the token's ID and a wait of %v", got, tokenRetry)
	}

	got.Until = time.Now().Add(-time.Second)
	rooted(t, f).writeFailure(got)
	f.Token = func(context.Context) (string, error) { return "tok", nil }
	f.Get(context.Background(), time.Minute)
	if got, _ = rooted(t, f).readFailure(); got.Count != 6 || got.TokenErr || time.Until(got.Until) < 29*time.Minute {
		t.Errorf("next failure = %+v, want count 6 and the full backoff", got)
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	for v, want := range map[string]time.Duration{
		"120":                           2 * time.Minute,
		"Tue, 08 Dec 2026 12:05:00 GMT": 5 * time.Minute,
		"Tue, 08 Dec 2026 11:00:00 GMT": 0,
		"":                              0,
		"soon":                          0,
		"0":                             0,
		"-5":                            0,
		"3600":                          time.Hour,
		"86400":                         maxRetryAfter,
		"9223372036854775807":           maxRetryAfter,
		"99999999999999999999":          0,
		"1e9":                           0,
		"Wed, 09 Dec 2026 12:00:00 GMT": maxRetryAfter,
		"Fri, 31 Dec 9999 23:59:59 GMT": maxRetryAfter,
	} {
		if got := parseRetryAfter(v, now); got != want {
			t.Errorf("parseRetryAfter(%q) = %v, want %v", v, got, want)
		}
	}
}

func TestGetErrorWithoutCache(t *testing.T) {
	f, _ := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusUnauthorized)
	})
	snap, err := f.Get(context.Background(), time.Minute)
	if err == nil || snap.Body != nil {
		t.Fatalf("got %q, %v; want an error and no body", snap.Body, err)
	}
}

func TestGetStatusErrorMessages(t *testing.T) {
	const secret = "sk-ant-oat01-secret"
	for _, c := range []struct {
		name     string
		status   int
		envToken bool
		want     []string
		notWant  []string
	}{
		{"401", http.StatusUnauthorized, false, []string{"401 Unauthorized", "expired or invalid", "start `claude` once"}, nil},
		{"401 env", http.StatusUnauthorized, true, []string{"401 Unauthorized", "CLAUDE_CODE_OAUTH_TOKEN is expired or invalid"}, []string{"start `claude`"}},
		{"403", http.StatusForbidden, false, []string{"403 Forbidden"}, []string{"CLAUDE_CODE_OAUTH_TOKEN"}},
		{"403 env", http.StatusForbidden, true, []string{"403 Forbidden", "CLAUDE_CODE_OAUTH_TOKEN may not have access to usage data"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, _ := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "echo "+r.Header.Get("Authorization"), c.status)
			})
			f.Token = func(context.Context) (string, error) { return secret, nil }
			f.EnvToken = c.envToken
			_, err := f.Get(context.Background(), 0)
			if err == nil {
				t.Fatal("want an error")
			}
			msg := err.Error()
			for _, s := range c.want {
				if !strings.Contains(msg, s) {
					t.Errorf("%q lacks %q", msg, s)
				}
			}
			for _, s := range append(c.notWant, secret, "Bearer") {
				if strings.Contains(msg, s) {
					t.Errorf("%q contains %q", msg, s)
				}
			}
		})
	}
}

func TestGetRateLimitSaysWhenToRetry(t *testing.T) {
	const secret = "sk-ant-oat01-secret"
	f, _ := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "600")
		http.Error(w, "echo "+r.Header.Get("Authorization"), http.StatusTooManyRequests)
	})
	f.Token = func(context.Context) (string, error) { return secret, nil }
	// The second call is served from the failure marker during backoff.
	for i, maxAge := range []time.Duration{0, time.Minute} {
		_, err := f.Get(context.Background(), maxAge)
		if err == nil {
			t.Fatalf("call %d: want an error", i)
		}
		msg := err.Error()
		now := time.Now()
		at := now.Add(10 * time.Minute)
		want, prev := "retry after "+ShortTime(at, now), "retry after "+ShortTime(at.Add(-time.Minute), now)
		if !strings.Contains(msg, "429 Too Many Requests") || !strings.Contains(msg, want) && !strings.Contains(msg, prev) {
			t.Errorf("call %d: %q, want the status and %q", i, msg, want)
		}
		if strings.Contains(msg, secret) {
			t.Errorf("call %d: %q contains the token", i, msg)
		}
	}
}

func TestGetSaysWhenThisRunMayRetry(t *testing.T) {
	for _, old := range []bool{false, true} {
		f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "600")
			http.Error(w, "slow down", http.StatusTooManyRequests)
		})
		_, first := f.Get(context.Background(), 30*time.Minute)
		fl, _ := rooted(t, f).readFailure()
		if fl.Err != "usage API returned 429 Too Many Requests" {
			t.Errorf("recorded %q, want no retry time", fl.Err)
		}
		if old {
			fl.Err = first.Error()
			rooted(t, f).writeFailure(fl)
		}
		_, backoff := f.Get(context.Background(), 30*time.Minute)
		_, plain := f.Get(context.Background(), 0)
		for _, c := range []struct {
			name string
			err  error
			at   time.Time
		}{
			{"failed run", first, fl.Until},
			{"run with max age", backoff, fl.Until},
			{"plain run", plain, fl.RetryAfter},
		} {
			want := "usage API returned 429 Too Many Requests; retry after " + ShortTime(c.at, time.Now())
			if c.err == nil || c.err.Error() != want {
				t.Errorf("recorded by an old version %v, %s: got %v, want %s", old, c.name, c.err, want)
			}
		}
		if n := calls.Load(); n != 1 {
			t.Errorf("server called %d times, want 1", n)
		}
	}
}

func TestGetRetryAfterIsCapped(t *testing.T) {
	for _, v := range []string{"999999999", "Fri, 31 Dec 9999 23:59:59 GMT"} {
		f, _ := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", v)
			http.Error(w, "slow down", http.StatusTooManyRequests)
		})
		f.Get(context.Background(), time.Minute)
		fl, ok := rooted(t, f).readFailure()
		if wait := time.Until(fl.Until); !ok || wait > maxRetryAfter || wait < maxRetryAfter-5*time.Second {
			t.Errorf("Retry-After %q: failure = %+v, %v; want a wait of %v", v, fl, ok, maxRetryAfter)
		}
	}
}

func TestGetRateLimitWithoutRetryAfter(t *testing.T) {
	f, _ := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "slow down", http.StatusTooManyRequests)
	})
	if _, err := f.Get(context.Background(), 0); err == nil || strings.Contains(err.Error(), "retry after") {
		t.Errorf("err = %v, want no retry time without Retry-After or backoff", err)
	}
}

func TestGetRejectsInvalidJSON(t *testing.T) {
	f, _ := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("<html>")) })
	if _, err := f.Get(context.Background(), 0); err == nil {
		t.Fatal("want an error")
	}
	if _, err := os.Stat(f.CacheFile); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("invalid body was cached: %v", err)
	}
}

func TestGetTokenErrorSkipsRequest(t *testing.T) {
	f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(okBody)) })
	f.Token = func(context.Context) (string, error) { return "", ErrNoLogin }
	if _, err := f.Get(context.Background(), 0); !errors.Is(err, ErrNoLogin) {
		t.Fatalf("err = %v, want ErrNoLogin", err)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("server called %d times, want 0", n)
	}
}

func TestCacheFileIsPerAccount(t *testing.T) {
	a, b := CacheFile("/home/a/.claude"), CacheFile("/home/b/.claude")
	if a == b {
		t.Errorf("both accounts share %s", a)
	}
	if a != CacheFile("/home/a/.claude") {
		t.Error("cache path is not stable")
	}
}

func TestCacheFileWithoutCacheDir(t *testing.T) {
	for _, v := range []string{"XDG_CACHE_HOME", "HOME", "LocalAppData"} {
		t.Setenv(v, "")
	}
	if got := CacheFile("/home/a/.claude"); got != "" {
		t.Errorf("CacheFile = %q, want caching off", got)
	}
	t.Setenv("HOME", "relative")
	t.Setenv("LocalAppData", "relative")
	if got := CacheFile("/home/a/.claude"); got != "" {
		t.Errorf("CacheFile = %q with a relative home, want caching off", got)
	}
}

func TestGetRefusesSymlinkedCacheDir(t *testing.T) {
	f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(okBody)) })
	target := t.TempDir()
	if err := os.Symlink(target, filepath.Dir(f.CacheFile)); err != nil {
		t.Skip("cannot create symlinks:", err)
	}
	snap, err := f.Get(context.Background(), time.Minute)
	if snap.CacheErr == nil || !strings.Contains(snap.CacheErr.Error(), "is a symlink") {
		t.Errorf("CacheErr = %v, want it to name the symlink", snap.CacheErr)
	}
	if err == nil || snap.Body != nil || snap.CacheErr == nil || calls.Load() != 0 {
		t.Fatalf("got %q, %v, CacheErr %v after %d calls; want no fetch with max age", snap.Body, err, snap.CacheErr, calls.Load())
	}
	snap, err = f.Get(context.Background(), 0)
	if err != nil || string(snap.Body) != okBody || snap.CacheErr == nil {
		t.Fatalf("got %q, %v, CacheErr %v; want a fetch without the cache", snap.Body, err, snap.CacheErr)
	}
	if entries, _ := os.ReadDir(target); len(entries) != 0 {
		t.Errorf("wrote %d files through the symlink", len(entries))
	}
}

func TestGetDoesNotFollowSymlinks(t *testing.T) {
	for _, c := range []struct{ name, suffix, content string }{
		{"cache", "", `{"limits":[{"kind":"session","percent":99}]}`},
		{"failure marker", ".failed", fmt.Sprintf(`{"until":%q,"error":"planted","count":1}`, time.Now().Add(30*time.Minute).Format(time.RFC3339))},
		{"lock", ".lock", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(okBody)) })
			if err := os.MkdirAll(filepath.Dir(f.CacheFile), 0o700); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(t.TempDir(), "target")
			if c.content != "" {
				if err := os.WriteFile(target, []byte(c.content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(target, f.CacheFile+c.suffix); err != nil {
				t.Skip("cannot create symlinks:", err)
			}
			snap, err := f.Get(context.Background(), time.Hour)
			if err != nil || string(snap.Body) != okBody || calls.Load() != 1 {
				t.Fatalf("got %q, %v after %d calls; want a fresh fetch", snap.Body, err, calls.Load())
			}
			b, err := os.ReadFile(target)
			if c.content == "" && !errors.Is(err, os.ErrNotExist) {
				t.Errorf("created the symlink's target: %v", err)
			}
			if c.content != "" && string(b) != c.content {
				t.Errorf("wrote through the symlink: target now %q, %v", b, err)
			}
		})
	}
}

func TestGetThrottlesWhenResponseCannotBeCached(t *testing.T) {
	f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(okBody)) })
	if err := os.MkdirAll(f.CacheFile, 0o700); err != nil {
		t.Fatal(err)
	}
	if snap, err := f.Get(context.Background(), 5*time.Minute); err != nil || string(snap.Body) != okBody {
		t.Fatalf("got %q, %v; want the response", snap.Body, err)
	}
	for range 10 {
		if snap, err := f.Get(context.Background(), 5*time.Minute); err == nil || !strings.Contains(err.Error(), "saving the last response") {
			t.Fatalf("got %q, %v; want the reason", snap.Body, err)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("server called %d times, want 1", n)
	}
	if _, err := f.Get(context.Background(), 0); err != nil || calls.Load() != 2 {
		t.Errorf("without max age: %v after %d calls; want a fetch", err, calls.Load())
	}
}

func TestGetIgnoresOversizedCache(t *testing.T) {
	f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(okBody)) })
	if err := os.MkdirAll(filepath.Dir(f.CacheFile), 0o700); err != nil {
		t.Fatal(err)
	}
	big := `{"limits":[],"pad":"` + strings.Repeat("x", maxBody) + `"}`
	if err := os.WriteFile(f.CacheFile, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := rooted(t, f).readCache(); err == nil {
		t.Error("read an oversized cache")
	}
	snap, err := f.Get(context.Background(), time.Hour)
	if err != nil || string(snap.Body) != okBody || calls.Load() != 1 {
		t.Errorf("got %d bytes, %v; want a fresh fetch", len(snap.Body), err)
	}
}

func TestGetDoesNotFollowRedirects(t *testing.T) {
	for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/elsewhere" {
					t.Errorf("followed the redirect, Authorization %q", r.Header.Get("Authorization"))
					w.Write([]byte(okBody))
					return
				}
				http.Redirect(w, r, "/elsewhere", status)
			})
			snap, err := f.Get(context.Background(), 0)
			if err == nil || !strings.Contains(err.Error(), http.StatusText(status)) || snap.Body != nil {
				t.Errorf("got %q, %v; want a failed fetch", snap.Body, err)
			}
			if n := calls.Load(); n != 1 {
				t.Errorf("server called %d times, want 1", n)
			}
		})
	}
}

func TestGetStripsControlCharactersFromErrors(t *testing.T) {
	const evil = "Oops\x1b]0;pwned\x07\u009b2J\x9b"
	f, _ := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
		conn, buf, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		buf.WriteString("HTTP/1.1 500 " + evil + "\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		buf.Flush()
	})
	hasControl := func(s string) bool { return strings.ContainsFunc(s, unicode.IsControl) || strings.Contains(s, "\x9b") }
	// The second call replays the error from the failure marker.
	for i := 0; i < 2; i++ {
		_, err := f.Get(context.Background(), time.Minute)
		if err == nil || !strings.Contains(err.Error(), "Oops]0;pwned2J") || hasControl(err.Error()) {
			t.Errorf("call %d: err = %q, want the reason phrase without control characters", i, err)
		}
	}
	if fl, ok := rooted(t, f).readFailure(); !ok || hasControl(fl.Err) {
		t.Errorf("failure marker = %q, %v", fl.Err, ok)
	}

	fl, _ := rooted(t, f).readFailure()
	fl.Err = "planted \x1b[31mred"
	rooted(t, f).writeFailure(fl)
	if _, err := f.Get(context.Background(), time.Minute); err == nil || hasControl(err.Error()) {
		t.Errorf("replayed marker: err = %q", err)
	}
}

func TestGetWithoutMaxAgeKeepsBackoffCount(t *testing.T) {
	for _, retryAfter := range []string{"", "1200"} {
		f, _ := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
			if retryAfter != "" {
				w.Header().Set("Retry-After", retryAfter)
			}
			http.Error(w, "down", http.StatusServiceUnavailable)
		})
		f.Get(context.Background(), time.Minute)
		before, _ := rooted(t, f).readFailure()
		for i := 0; i < 5; i++ {
			f.Get(context.Background(), 0)
		}
		after, ok := rooted(t, f).readFailure()
		if !ok || after.Count != 1 || after.Until.Before(before.Until) {
			t.Errorf("Retry-After %q: failure %+v after terminal runs, was %+v; want count 1 and no shorter wait", retryAfter, after, before)
		}

		after.Until, after.RetryAfter = time.Now().Add(-time.Second), time.Time{}
		rooted(t, f).writeFailure(after)
		f.Get(context.Background(), time.Minute)
		fl, _ := rooted(t, f).readFailure()
		want := 2 * time.Minute
		if retryAfter != "" {
			want = 20 * time.Minute
		}
		if wait := time.Until(fl.Until); fl.Count != 2 || wait > want || wait < want-5*time.Second {
			t.Errorf("Retry-After %q: next failure %+v, want count 2 and a wait of %v", retryAfter, fl, want)
		}
	}
}

func TestGetAlwaysHonorsRetryAfter(t *testing.T) {
	f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "600")
		http.Error(w, "slow down", http.StatusTooManyRequests)
	})
	f.Get(context.Background(), 0)
	fl, ok := rooted(t, f).readFailure()
	if wait := time.Until(fl.RetryAfter); !ok || fl.Count != 0 || wait < 9*time.Minute {
		t.Fatalf("failure = %+v, %v; want count 0 and a wait of about 10m", fl, ok)
	}
	for _, maxAge := range []time.Duration{0, time.Minute} {
		if _, err := f.Get(context.Background(), maxAge); err == nil || !strings.Contains(err.Error(), "retry after") {
			t.Errorf("max age %v: err = %v", maxAge, err)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("server called %d times, want 1", n)
	}
}

func TestGetNewTokenIgnoresFailure(t *testing.T) {
	const secret = "sk-ant-oat01-secret"
	f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer "+secret {
			http.Error(w, "nope", http.StatusUnauthorized)
			return
		}
		w.Write([]byte(okBody))
	})
	f.Token = func(context.Context) (string, error) { return secret, nil }
	f.Get(context.Background(), time.Minute)
	f.Get(context.Background(), time.Minute)
	if n := calls.Load(); n != 1 {
		t.Fatalf("server called %d times with the same token, want 1", n)
	}
	raw, err := os.ReadFile(f.failureFile())
	if err != nil || strings.Contains(string(raw), secret) || !strings.Contains(string(raw), tokenID(secret)) {
		t.Fatalf("failure marker %s, %v; want the token's ID and not the token", raw, err)
	}

	f.Token = func(context.Context) (string, error) { return "sk-ant-oat01-refreshed", nil }
	if _, err := f.Get(context.Background(), time.Minute); err == nil || calls.Load() != 1 {
		t.Fatalf("err %v after %d calls; want the token checked only after tokenRetry", err, calls.Load())
	}
	fl, _ := rooted(t, f).readFailure()
	fl.Checked = time.Now().Add(-tokenRetry)
	rooted(t, f).writeFailure(fl)
	snap, err := f.Get(context.Background(), time.Minute)
	if err != nil || string(snap.Body) != okBody || calls.Load() != 2 {
		t.Errorf("got %q, %v after %d calls; want a fetch with the new token", snap.Body, err, calls.Load())
	}
	if _, ok := rooted(t, f).readFailure(); ok {
		t.Error("failure marker left after success")
	}
}

func TestGetNewTokenKeepsRetryAfter(t *testing.T) {
	f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "600")
		http.Error(w, "slow down", http.StatusTooManyRequests)
	})
	f.Get(context.Background(), time.Minute)
	f.Token = func(context.Context) (string, error) { return "refreshed", nil }
	f.Get(context.Background(), time.Minute)
	if n := calls.Load(); n != 1 {
		t.Errorf("server called %d times, want 1", n)
	}
}

func TestGetTreatsFutureCacheAsStale(t *testing.T) {
	f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(okBody)) })
	if _, err := f.Get(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(f.CacheFile, future, future); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Get(context.Background(), 5*time.Minute); err != nil || calls.Load() != 2 {
		t.Errorf("err %v after %d calls, want a fetch", err, calls.Load())
	}
}

func TestFreshAllowsClockSkew(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		at   time.Time
		want bool
	}{
		{now.Add(-time.Minute), true},
		{now.Add(100 * time.Millisecond), true},
		{now.Add(time.Hour), false},
		{now.Add(-10 * time.Minute), false},
	} {
		if got := fresh([]byte(okBody), c.at, 5*time.Minute); got != c.want {
			t.Errorf("fresh(now%+v) = %v, want %v", c.at.Sub(now).Round(time.Millisecond), got, c.want)
		}
	}
}

func TestGetRefetchesOnceAfterLimitReset(t *testing.T) {
	at := func(d time.Duration) string { return time.Now().Add(d).UTC().Format(time.RFC3339) }
	limits := func(session, weekly string) string {
		return fmt.Sprintf(`{"limits":[{"kind":"session","percent":95,"resets_at":%q},{"kind":"weekly_all","percent":5,"resets_at":%q}]}`, session, weekly)
	}
	for _, c := range []struct {
		name   string
		cached string
		want   int32
	}{
		{"no limit has reset", limits(at(time.Hour), at(48*time.Hour)), 0},
		{"session has reset since", limits(at(-time.Minute), at(48*time.Hour)), 1},
		{"weekly has reset since", limits(at(time.Hour), at(-time.Minute)), 1},
		{"already reset when fetched", limits(at(-time.Hour), at(48*time.Hour)), 0},
		{"older response format", fmt.Sprintf(`{"five_hour":{"utilization":95,"resets_at":%q}}`, at(-time.Minute)), 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			// The API still sends the old window.
			f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(c.cached)) })
			rooted(t, f).writeCache([]byte(c.cached))
			fetched := time.Now().Add(-2 * time.Minute)
			if err := os.Chtimes(f.CacheFile, fetched, fetched); err != nil {
				t.Fatal(err)
			}
			if snap, err := f.Cached(5 * time.Minute); err != nil || snap.Stale != (c.want > 0) {
				t.Errorf("Cached: stale=%v, %v; want stale=%v", snap.Stale, err, c.want > 0)
			}
			for range 3 {
				if snap, err := f.Get(context.Background(), 5*time.Minute); err != nil || snap.Stale {
					t.Fatalf("stale=%v, %v", snap.Stale, err)
				}
			}
			if n := calls.Load(); n != c.want {
				t.Errorf("server called %d times, want %d", n, c.want)
			}
		})
	}
}

func TestFailureDropFuture(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	never := time.Time{}
	for _, c := range []struct {
		name     string
		maxAge   time.Duration
		in, want failure
	}{
		{"in range", time.Minute, failure{Until: now.Add(time.Hour), RetryAfter: now.Add(time.Hour), Checked: now}, failure{Until: now.Add(time.Hour), RetryAfter: now.Add(time.Hour), Checked: now}},
		{"set back a little", time.Minute, failure{RetryAfter: now.Add(time.Hour + 100*time.Millisecond), Checked: now.Add(100 * time.Millisecond)}, failure{RetryAfter: now.Add(time.Hour + 100*time.Millisecond), Checked: now.Add(100 * time.Millisecond)}},
		{"set back hours", time.Minute, failure{Until: now.Add(2 * time.Hour), RetryAfter: now.Add(2 * time.Hour), Checked: now.Add(2 * time.Hour), Count: 3}, failure{Until: never, RetryAfter: never, Checked: never, Count: 3}},
		{"long max age", 3 * time.Hour, failure{Until: now.Add(3 * time.Hour), RetryAfter: now.Add(3 * time.Hour)}, failure{Until: now.Add(3 * time.Hour), RetryAfter: never}},
	} {
		if got := c.in.dropFuture(now, c.maxAge); got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestGetFetchesAfterClockIsSetBack(t *testing.T) {
	ahead := time.Now().Add(5 * time.Hour)
	for _, c := range []struct {
		name   string
		maxAge time.Duration
		fl     failure
	}{
		{"backoff", time.Minute, failure{Until: ahead, Status: http.StatusServiceUnavailable, Token: tokenID("tok"), Checked: ahead}},
		{"Retry-After", 0, failure{RetryAfter: ahead, Status: http.StatusTooManyRequests, Token: tokenID("tok"), Checked: ahead}},
		{"new token", time.Minute, failure{Until: time.Now().Add(30 * time.Minute), Status: http.StatusUnauthorized, Token: tokenID("old"), Checked: time.Now().Add(25 * time.Minute)}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(okBody)) })
			rooted(t, f).writeFailure(c.fl)
			snap, err := f.Get(context.Background(), c.maxAge)
			if err != nil || string(snap.Body) != okBody || calls.Load() != 1 {
				t.Errorf("got %q, %v after %d calls; want a fetch", snap.Body, err, calls.Load())
			}
		})
	}
}

func TestGetWithoutLoginIgnoresCache(t *testing.T) {
	f, _ := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(okBody)) })
	if _, err := f.Get(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-3 * time.Hour)
	if err := os.Chtimes(f.CacheFile, old, old); err != nil {
		t.Fatal(err)
	}
	f.Token = func(context.Context) (string, error) { return "", ErrNoLogin }
	// The last call replays the failure marker the one before wrote.
	for i, maxAge := range []time.Duration{0, time.Minute, time.Minute} {
		snap, err := f.Get(context.Background(), maxAge)
		if !errors.Is(err, ErrNoLogin) || snap.Body != nil {
			t.Errorf("call %d: got %q, %v; want no body and ErrNoLogin", i, snap.Body, err)
		}
	}
}

func TestGetDropsVeryStaleCache(t *testing.T) {
	for _, c := range []struct {
		age       time.Duration
		wantStale bool
	}{
		{23 * time.Hour, true},
		{25 * time.Hour, false},
		{-25 * time.Hour, false},
	} {
		fail := false
		f, _ := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
			if fail {
				http.Error(w, "down", http.StatusServiceUnavailable)
				return
			}
			w.Write([]byte(okBody))
		})
		if _, err := f.Get(context.Background(), 0); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-c.age)
		if err := os.Chtimes(f.CacheFile, at, at); err != nil {
			t.Fatal(err)
		}
		fail = true
		snap, err := f.Get(context.Background(), time.Minute)
		if err == nil || snap.Stale != c.wantStale || (snap.Body != nil) != c.wantStale {
			t.Errorf("cache %v old: got %q stale=%v, %v; want stale=%v", c.age, snap.Body, snap.Stale, err, c.wantStale)
		}
	}
}

// TestGetThrottlesTokenLoadsDuringBackoff stands in for ten tmux clients
// redrawing for a while during an outage, without a usable cache.
func TestGetThrottlesTokenLoadsDuringBackoff(t *testing.T) {
	for _, c := range []struct {
		name       string
		status     int
		retryAfter string
	}{
		{"503", http.StatusServiceUnavailable, ""},
		{"429 with Retry-After", http.StatusTooManyRequests, "900"},
		{"401", http.StatusUnauthorized, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
				if c.retryAfter != "" {
					w.Header().Set("Retry-After", c.retryAfter)
				}
				http.Error(w, "no", c.status)
			})
			var loads atomic.Int32
			f.Token = func(context.Context) (string, error) { loads.Add(1); return "tok", nil }
			for i := 0; i < 600; i++ {
				f.Get(context.Background(), 5*time.Minute)
			}
			t.Logf("%d requests, %d token loads", calls.Load(), loads.Load())
			if calls.Load() != 1 || loads.Load() != 1 {
				t.Errorf("%d requests and %d token loads for 600 calls, want 1 and 1", calls.Load(), loads.Load())
			}

			// After tokenRetry, a refused token is loaded once more to see
			// whether it changed; other failures are not affected by it.
			fl, _ := rooted(t, f).readFailure()
			fl.Checked = time.Now().Add(-tokenRetry)
			rooted(t, f).writeFailure(fl)
			for i := 0; i < 600; i++ {
				f.Get(context.Background(), 5*time.Minute)
			}
			want := int32(1)
			if c.status == http.StatusUnauthorized {
				want = 2
			}
			if calls.Load() != 1 || loads.Load() != want {
				t.Errorf("after tokenRetry: %d requests and %d token loads, want 1 and %d", calls.Load(), loads.Load(), want)
			}
		})
	}
}

func TestGetWithoutCacheFile(t *testing.T) {
	f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(okBody)) })
	f.CacheFile = ""
	if _, err := f.Get(context.Background(), time.Minute); !errors.Is(err, errNoCacheDir) || calls.Load() != 0 {
		t.Errorf("err %v after %d calls; want errNoCacheDir and no fetch", err, calls.Load())
	}
	if snap, err := f.Get(context.Background(), 0); err != nil || string(snap.Body) != okBody {
		t.Errorf("without max age: got %q, %v", snap.Body, err)
	}
}

func TestGetLogoutDuringAuthBackoffHidesCache(t *testing.T) {
	fail := false
	f, _ := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
		if fail {
			http.Error(w, "nope", http.StatusUnauthorized)
			return
		}
		w.Write([]byte(okBody))
	})
	if _, err := f.Get(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(f.CacheFile, old, old); err != nil {
		t.Fatal(err)
	}
	fail = true
	if snap, err := f.Get(context.Background(), time.Minute); !snap.Stale || err == nil {
		t.Fatalf("got %q stale=%v, %v; want the stale cache and the 401", snap.Body, snap.Stale, err)
	}
	fl, _ := rooted(t, f).readFailure()
	fl.Checked = time.Now().Add(-tokenRetry)
	rooted(t, f).writeFailure(fl)

	f.Token = func(context.Context) (string, error) { return "", ErrNoLogin }
	// The second call replays the failure marker the first one wrote.
	for i := 0; i < 2; i++ {
		snap, err := f.Get(context.Background(), time.Minute)
		if !errors.Is(err, ErrNoLogin) || snap.Body != nil {
			t.Errorf("call %d after logout: got %q, %v; want no body and ErrNoLogin", i, snap.Body, err)
		}
	}
	if got, _ := rooted(t, f).readFailure(); !got.NoLogin || time.Until(got.Until) > tokenRetry {
		t.Errorf("failure after logout = %+v, want no login and a wait of at most %v", got, tokenRetry)
	}
}

func TestCacheStaysInCheckedDir(t *testing.T) {
	f, _ := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {})
	g := rooted(t, f)
	dir := filepath.Dir(f.CacheFile)
	moved := dir + ".moved"
	if err := os.Rename(dir, moved); err != nil {
		t.Skip("cannot move an open directory:", err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	unlock, err := g.lock(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	g.writeFailure(failure{Err: "boom", Token: tokenID("tok")})
	g.writeCache([]byte(okBody))
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("wrote %d files into the directory swapped in", len(entries))
	}
	for _, name := range []string{"usage.json", "usage.json.failed", "usage.json.lock"} {
		if _, err := os.Stat(filepath.Join(moved, name)); err != nil {
			t.Errorf("%s not in the checked directory: %v", name, err)
		}
	}
}

func TestCheckCacheDirRefusesSwappedPath(t *testing.T) {
	checked, swapped := t.TempDir(), t.TempDir()
	for _, dir := range []string{checked, swapped} {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(checked)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := checkCacheDir(checked, root); err != nil {
		t.Fatalf("refused the opened directory: %v", err)
	}
	if err := checkCacheDir(swapped, root); err == nil {
		t.Error("accepted a path that no longer names the opened directory")
	}
}

func newSourceFetcher(t *testing.T, src func() ([]byte, error)) (*Fetcher, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	return &Fetcher{
		CacheFile: filepath.Join(t.TempDir(), "cache", "usage.json"),
		Token: func(context.Context) (string, error) {
			t.Error("Token called with a Source")
			return "", nil
		},
		Source: func(context.Context) ([]byte, error) {
			calls.Add(1)
			return src()
		},
	}, &calls
}

func TestGetFromSource(t *testing.T) {
	out, srcErr := []byte(okBody), error(nil)
	f, calls := newSourceFetcher(t, func() ([]byte, error) { return out, srcErr })
	ctx := context.Background()
	snap, err := f.Get(ctx, time.Minute)
	if err != nil || string(snap.Body) != okBody {
		t.Fatalf("Get = %q, %v", snap.Body, err)
	}
	if _, err := f.Get(ctx, time.Minute); err != nil || calls.Load() != 1 {
		t.Fatalf("second Get: %v, %d calls; want the cache", err, calls.Load())
	}
	out, srcErr = nil, errors.New("ssh: connect to host x port 22: Connection refused")
	snap, err = f.Get(ctx, 0)
	if !snap.Stale || string(snap.Body) != okBody || err == nil || !strings.Contains(err.Error(), "Connection refused") {
		t.Fatalf("failed source: %+v, %v; want the stale cache and the error", snap, err)
	}
}

func TestGetFromSourceBacksOff(t *testing.T) {
	f, calls := newSourceFetcher(t, func() ([]byte, error) { return nil, errors.New("exit status 255") })
	for range 3 {
		if _, err := f.Get(context.Background(), time.Minute); err == nil {
			t.Fatal("Get succeeded")
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("source calls = %d, want 1 during the backoff", calls.Load())
	}
}

func TestGetFromSourceRejectsInvalidOutput(t *testing.T) {
	for _, out := range []string{"", "not json", "5h 27%", `{"limits":[]}` + strings.Repeat(" ", maxBody)} {
		f, _ := newSourceFetcher(t, func() ([]byte, error) { return []byte(out), nil })
		if snap, err := f.Get(context.Background(), 0); err == nil || snap.Body != nil {
			t.Errorf("output %.20q: Get = %q, %v; want an error", out, snap.Body, err)
		}
	}
}
