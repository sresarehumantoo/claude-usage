package usage

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

var (
	ErrNoLogin = errors.New("no Claude subscription login found (API key users have no plan limits)")
	ErrExpired = errors.New("access token expired; start `claude` once to refresh it")
)

// keychainService is where Claude Code keeps its login on macOS.
const keychainService = "Claude Code-credentials"

type Credentials struct {
	AccessToken      string `json:"accessToken"`
	ExpiresAt        int64  `json:"expiresAt"`
	SubscriptionType string `json:"subscriptionType"`
}

// ConfigDir is Claude Code's config directory: $CLAUDE_CONFIG_DIR or ~/.claude.
func ConfigDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

// LoadCredentials reads the login Claude Code stored in configDir, falling
// back to the Keychain on macOS. It never refreshes the token: that would
// rotate the refresh token out from under Claude Code.
func LoadCredentials(configDir string, now time.Time) (Credentials, error) {
	path := filepath.Join(configDir, ".credentials.json")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && runtime.GOOS == "darwin" {
		data, err = exec.Command("security", "find-generic-password", "-s", keychainService, "-w").Output()
		path = "the macOS Keychain (" + keychainService + ")"
	}
	if err != nil {
		return Credentials{}, fmt.Errorf("reading %s: %w (log in with `claude` first)", path, err)
	}
	c, err := ParseCredentials(data, now)
	if err != nil && !errors.Is(err, ErrNoLogin) && !errors.Is(err, ErrExpired) {
		return Credentials{}, fmt.Errorf("parsing %s: %w", path, err)
	}
	return c, err
}

func ParseCredentials(data []byte, now time.Time) (Credentials, error) {
	var f struct {
		OAuth *Credentials `json:"claudeAiOauth"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return Credentials{}, err
	}
	if f.OAuth == nil || f.OAuth.AccessToken == "" {
		return Credentials{}, ErrNoLogin
	}
	if f.OAuth.ExpiresAt > 0 && now.UnixMilli() >= f.OAuth.ExpiresAt {
		return Credentials{}, ErrExpired
	}
	return *f.OAuth, nil
}
