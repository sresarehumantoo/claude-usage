package usage

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestParseCredentials(t *testing.T) {
	now := time.UnixMilli(1_000_000)
	tests := []struct {
		name    string
		data    string
		want    string
		wantErr error
	}{
		{"valid", `{"claudeAiOauth":{"accessToken":"tok","expiresAt":2000000,"subscriptionType":"max"}}`, "tok", nil},
		{"no expiry", `{"claudeAiOauth":{"accessToken":"tok"}}`, "tok", nil},
		{"expired", `{"claudeAiOauth":{"accessToken":"tok","expiresAt":1000000}}`, "", ErrExpired},
		{"no oauth block", `{"other":{}}`, "", ErrNoLogin},
		{"empty token", `{"claudeAiOauth":{"accessToken":""}}`, "", ErrNoLogin},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := ParseCredentials([]byte(tt.data), now)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if c.AccessToken != tt.want {
				t.Errorf("token = %q, want %q", c.AccessToken, tt.want)
			}
		})
	}
}

func TestParseCredentialsMalformed(t *testing.T) {
	if _, err := ParseCredentials([]byte(`{`), time.Now()); err == nil {
		t.Error("want an error")
	}
}

func TestLoadCredentialsFromFile(t *testing.T) {
	dir := t.TempDir()
	data := `{"claudeAiOauth":{"accessToken":"tok","expiresAt":0}}`
	if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadCredentials(dir, time.Now())
	if err != nil || c.AccessToken != "tok" {
		t.Fatalf("got %q, %v", c.AccessToken, err)
	}
}

func TestLoadCredentialsMissingFile(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("falls back to the Keychain on macOS")
	}
	if _, err := LoadCredentials(t.TempDir(), time.Now()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("err = %v, want not exist", err)
	}
}

func TestConfigDirHonorsEnv(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "/some/dir")
	if got := ConfigDir(); got != "/some/dir" {
		t.Errorf("ConfigDir() = %q", got)
	}
}
