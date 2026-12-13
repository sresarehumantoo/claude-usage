package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/sresarehumantoo/claude-usage/internal/usage"
)

// startRefresh runs claude-usage with args in the background and does not
// wait for it.
var startRefresh = func(args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = detached()
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// refreshMarkerTTL outlasts a refresh, which gives up after 10s, so a marker
// left by a refresh that was killed only holds back others for this long.
const refreshMarkerTTL = 30 * time.Second

func refreshMarker(f *usage.Fetcher) string {
	return f.CacheFile + ".refreshing"
}

// refreshInBackground starts `claude-usage --refresh` unless one is already
// running for this cache, so the next prompt or status line has fresh data
// without this one waiting for the API.
func refreshInBackground(f *usage.Fetcher, maxAge time.Duration, configDir string) {
	if f.CacheFile == "" {
		return
	}
	marker := refreshMarker(f)
	if st, err := os.Stat(marker); err == nil && time.Since(st.ModTime()) > refreshMarkerTTL {
		os.Remove(marker)
	}
	if os.MkdirAll(filepath.Dir(marker), 0o700) != nil {
		return
	}
	mf, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	mf.Close()
	args := []string{"--refresh", "--max-age", maxAge.String()}
	if configDir != "" {
		args = append(args, "--config-dir", configDir)
	}
	if startRefresh(args) != nil {
		os.Remove(marker)
	}
}
