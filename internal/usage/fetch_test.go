package usage

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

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
		Token:     func() (string, error) { return "tok", nil },
	}, &calls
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

func TestGetErrorWithoutCache(t *testing.T) {
	f, _ := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusUnauthorized)
	})
	snap, err := f.Get(context.Background(), time.Minute)
	if err == nil || snap.Body != nil {
		t.Fatalf("got %q, %v; want an error and no body", snap.Body, err)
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
	f.Token = func() (string, error) { return "", ErrNoLogin }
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
