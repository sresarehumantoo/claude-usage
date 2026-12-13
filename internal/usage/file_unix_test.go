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
	f, calls := newTestFetcher(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(okBody)) })
	dir := filepath.Dir(f.CacheFile)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		snap, err := f.Get(context.Background(), time.Minute)
		if err != nil || string(snap.Body) != okBody {
			t.Fatalf("got %q, %v", snap.Body, err)
		}
		if snap.CacheErr == nil || !strings.Contains(snap.CacheErr.Error(), "writable by other users") {
			t.Errorf("CacheErr = %v", snap.CacheErr)
		}
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("server called %d times, want 2 without a cache", n)
	}
	if _, err := os.Stat(f.CacheFile); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("cache written to a shared directory: %v", err)
	}
}
