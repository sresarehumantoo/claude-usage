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
