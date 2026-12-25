//go:build !windows

package usage

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type foreignInfo struct{ os.FileInfo }

func (foreignInfo) Sys() any { return &syscall.Stat_t{Uid: uint32(os.Getuid()) + 1} }

func TestCheckOwner(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkOwner(dir, fi); err != nil {
		t.Errorf("own private directory refused: %v", err)
	}
	if err := checkOwner(dir, foreignInfo{fi}); err == nil || !strings.Contains(err.Error(), "not owned") {
		t.Errorf("foreign-owned directory: err = %v", err)
	}
}

func TestGetRefusesFIFO(t *testing.T) {
	for _, suffix := range []string{"", ".failed", ".lock"} {
		f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(okBody)) })
		if err := os.MkdirAll(filepath.Dir(f.CacheFile), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(f.CacheFile+suffix, 0o600); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			_, err := f.Get(context.Background(), time.Hour)
			done <- err
		}()
		select {
		case err := <-done:
			if err != nil || calls.Load() != 1 {
				t.Errorf("FIFO at %q: err %v after %d calls, want a fetch", "usage.json"+suffix, err, calls.Load())
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("FIFO at %q: Get blocked", "usage.json"+suffix)
		}
	}
}

func TestGetRefusesSharedCacheDir(t *testing.T) {
	f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "900")
		http.Error(w, "slow down", http.StatusTooManyRequests)
	})
	dir := filepath.Dir(f.CacheFile)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o770); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 600; i++ {
		snap, err := f.Get(context.Background(), 5*time.Minute)
		if snap.Body != nil || err == nil || !errors.Is(err, snap.CacheErr) || !strings.Contains(err.Error(), "writable by other users") {
			t.Fatalf("got %q, %v, CacheErr %v; want no fetch and the reason", snap.Body, err, snap.CacheErr)
		}
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("server called %d times with max age, want 0 without a cache", n)
	}
	snap, err := f.Get(context.Background(), 0)
	if n := calls.Load(); n != 1 || snap.CacheErr == nil || err == nil {
		t.Errorf("without max age: %d calls, CacheErr %v, err %v; want a fetch", n, snap.CacheErr, err)
	}
	if _, err := os.Stat(f.CacheFile + ".failed"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("failure written to a shared directory: %v", err)
	}
}

func TestGetWithUnwritableCacheDir(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write to any directory")
	}
	f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(okBody)) })
	if _, err := f.Get(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(f.CacheFile, old, old); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(f.CacheFile)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	calls.Store(0)
	token := f.Token
	f.Token = func(context.Context) (string, error) {
		t.Error("loaded the token with max age")
		return "tok", nil
	}
	for range 10 {
		snap, err := f.Get(context.Background(), 5*time.Minute)
		if !errors.Is(err, os.ErrPermission) || !strings.Contains(err.Error(), "without a cache to throttle it") || !snap.Stale || string(snap.Body) != okBody {
			t.Fatalf("got %q stale=%v, %v; want the stale cache and the reason", snap.Body, snap.Stale, err)
		}
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("server called %d times with max age, want 0", n)
	}
	f.Token = token
	if snap, err := f.Get(context.Background(), 0); err != nil || snap.Stale || calls.Load() != 1 {
		t.Errorf("without max age: stale=%v, %v after %d calls; want a fetch", snap.Stale, err, calls.Load())
	}
}

func TestClaimRefreshDoesNotFollowMarkerSymlink(t *testing.T) {
	f := newClaimFetcher(t)
	dir := filepath.Dir(f.CacheFile)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	long := time.Now().Add(-time.Hour)
	if err := os.Chtimes(target, long, long); err != nil {
		t.Fatal(err)
	}
	marker := f.CacheFile + ".refreshing"
	if err := os.Symlink(target, marker); err != nil {
		t.Fatal(err)
	}
	if f.ClaimRefresh(time.Minute) {
		t.Error("claim granted over a fresh symlink to an old file")
	}
	old := unix.NsecToTimeval(long.UnixNano())
	if err := unix.Lutimes(marker, []unix.Timeval{old, old}); err != nil {
		t.Fatal(err)
	}
	if !f.ClaimRefresh(time.Minute) {
		t.Fatal("claim refused over an old symlink")
	}
	f.ReleaseRefresh()
	if b, err := os.ReadFile(target); err != nil || string(b) != "keep" {
		t.Errorf("symlink target changed: %q, %v", b, err)
	}
	if _, err := os.Lstat(marker); !os.IsNotExist(err) {
		t.Errorf("marker left: %v", err)
	}
}

func TestLoadCredentialsRefusesFIFO(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, ".credentials.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := LoadCredentials(context.Background(), dir, time.Now())
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("err = %v, want not a regular file", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("LoadCredentials blocked on a FIFO")
	}
}
