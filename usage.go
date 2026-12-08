package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const usageURL = "https://api.anthropic.com/api/oauth/usage"

type credentials struct {
	AccessToken      string `json:"accessToken"`
	ExpiresAt        int64  `json:"expiresAt"`
	SubscriptionType string `json:"subscriptionType"`
	RateLimitTier    string `json:"rateLimitTier"`
}

type window struct {
	Utilization float64    `json:"utilization"`
	ResetsAt    *time.Time `json:"resets_at"`
}

type limit struct {
	Kind           string     `json:"kind"`
	Percent        float64    `json:"percent"`
	PercentPrecise *float64   `json:"percent_precise"`
	ResetsAt       *time.Time `json:"resets_at"`
	IsActive       bool       `json:"is_active"`
	Scope          *struct {
		Model *struct {
			DisplayName string `json:"display_name"`
		} `json:"model"`
	} `json:"scope"`
}

type usage struct {
	FiveHour   *window `json:"five_hour"`
	SevenDay   *window `json:"seven_day"`
	Limits     []limit `json:"limits"`
	ExtraUsage *struct {
		IsEnabled   bool     `json:"is_enabled"`
		Utilization *float64 `json:"utilization"`
	} `json:"extra_usage"`
}

func (l limit) percent() float64 {
	if l.PercentPrecise != nil {
		return *l.PercentPrecise
	}
	return l.Percent
}

func (l limit) scopeName() string {
	if l.Scope != nil && l.Scope.Model != nil {
		return l.Scope.Model.DisplayName
	}
	return ""
}

// normalizedLimits prefers the server's limits list and falls back to the
// older five_hour/seven_day fields when it is absent.
func (u *usage) normalizedLimits() []limit {
	if len(u.Limits) > 0 {
		return u.Limits
	}
	var out []limit
	if u.FiveHour != nil {
		out = append(out, limit{Kind: "session", Percent: u.FiveHour.Utilization, ResetsAt: u.FiveHour.ResetsAt})
	}
	if u.SevenDay != nil {
		out = append(out, limit{Kind: "weekly_all", Percent: u.SevenDay.Utilization, ResetsAt: u.SevenDay.ResetsAt})
	}
	return out
}

func claudeConfigDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

func loadCredentials() (credentials, error) {
	if tok := os.Getenv("CLAUDE_CODE_OAUTH_TOKEN"); tok != "" {
		return credentials{AccessToken: tok, SubscriptionType: "token"}, nil
	}
	path := filepath.Join(claudeConfigDir(), ".credentials.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return credentials{}, fmt.Errorf("reading %s: %w (log in with `claude` first)", path, err)
	}
	var f struct {
		OAuth *credentials `json:"claudeAiOauth"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return credentials{}, fmt.Errorf("parsing %s: %w", path, err)
	}
	if f.OAuth == nil || f.OAuth.AccessToken == "" {
		return credentials{}, errors.New("no Claude subscription login found (API key users have no plan limits)")
	}
	// Refreshing here would rotate the refresh token out from under Claude
	// Code, so leave that to Claude Code itself.
	if f.OAuth.ExpiresAt > 0 && time.Now().UnixMilli() >= f.OAuth.ExpiresAt {
		return credentials{}, errors.New("access token expired; start `claude` once to refresh it")
	}
	return *f.OAuth, nil
}

func fetchUsage(token string) ([]byte, error) {
	req, err := http.NewRequest("GET", usageURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("User-Agent", "claude-usage")
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("usage API returned %s", resp.Status)
	}
	return body, nil
}

func cachePath() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "claude-usage", "usage.json")
}

// getUsage returns the usage body, served from the cache when it is younger
// than maxAge. A failed fetch falls back to a stale cache and reports stale.
func getUsage(maxAge time.Duration) (body []byte, fetchedAt time.Time, stale bool, err error) {
	path := cachePath()
	cached, cacheErr := os.ReadFile(path)
	var cachedAt time.Time
	if cacheErr == nil {
		if st, err := os.Stat(path); err == nil {
			cachedAt = st.ModTime()
		}
		if maxAge > 0 && time.Since(cachedAt) < maxAge {
			return cached, cachedAt, false, nil
		}
	}

	creds, err := loadCredentials()
	if err == nil {
		body, err = fetchUsage(creds.AccessToken)
	}
	if err != nil {
		if cacheErr == nil {
			return cached, cachedAt, true, err
		}
		return nil, time.Time{}, false, err
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
		if f, err := os.CreateTemp(filepath.Dir(path), "usage-*.tmp"); err == nil {
			_, werr := f.Write(body)
			f.Close()
			if werr == nil && os.Rename(f.Name(), path) == nil {
				return body, time.Now(), false, nil
			}
			os.Remove(f.Name())
		}
	}
	return body, time.Now(), false, nil
}
