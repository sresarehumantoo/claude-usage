package usage

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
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
	c, err := LoadCredentials(context.Background(), dir, time.Now())
	if err != nil || c.AccessToken != "tok" {
		t.Fatalf("got %q, %v", c.AccessToken, err)
	}
}

func TestLoadCredentialsRefusesHugeFile(t *testing.T) {
	dir := t.TempDir()
	data := `{"claudeAiOauth":{"accessToken":"tok"}}` + strings.Repeat(" ", maxBody)
	if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCredentials(context.Background(), dir, time.Now()); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("err = %v, want the size limit", err)
	}
}

func TestLoadCredentialsMissingFile(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("falls back to the Keychain on macOS")
	}
	if _, err := LoadCredentials(context.Background(), t.TempDir(), time.Now()); !errors.Is(err, os.ErrNotExist) || !errors.Is(err, ErrNoLogin) || strings.Contains(err.Error(), "API key") {
		t.Errorf("err = %v, want not exist and ErrNoLogin without the API key remark", err)
	}
}

func TestParseCredentialsAPIKeyRemark(t *testing.T) {
	if _, err := ParseCredentials([]byte(`{}`), time.Now()); !errors.Is(err, ErrNoLogin) || !strings.Contains(err.Error(), "API key users have no plan limits") {
		t.Errorf("err = %v, want ErrNoLogin with the API key remark", err)
	}
}

func TestLoadCredentialsKeychainErrors(t *testing.T) {
	oldGOOS, oldRead := goos, readKeychain
	t.Cleanup(func() { goos, readKeychain = oldGOOS, oldRead })
	goos = "darwin"
	denied := errors.New("exit status 51")
	for _, c := range []struct {
		err     error
		noLogin bool
	}{
		{errNoItem, true},
		{denied, false},
	} {
		readKeychain = func(context.Context, string) ([]byte, error) { return nil, c.err }
		_, err := LoadCredentials(context.Background(), t.TempDir(), time.Now())
		if !errors.Is(err, c.err) || errors.Is(err, ErrNoLogin) != c.noLogin {
			t.Errorf("Keychain error %v: err = %v, want ErrNoLogin %v", c.err, err, c.noLogin)
		}
	}
}

func TestKeychainError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	for code, want := range map[string]error{"44": errNoItem, "51": nil} {
		err := keychainError(exec.Command("sh", "-c", "exit "+code).Run())
		if want != nil && !errors.Is(err, want) || want == nil && (err == nil || errors.Is(err, errNoItem)) {
			t.Errorf("exit %s: got %v", code, err)
		}
	}
}

func TestConfigDir(t *testing.T) {
	home := filepath.FromSlash("/home/alice")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	work := filepath.Join(home, ".claude-work")
	trailing, backslash := "/home/alice/.claude-work/", `~\.claude-work`
	if runtime.GOOS == "windows" {
		trailing, backslash = work, work
	}
	tests := []struct{ override, env, want string }{
		{"", "", ""},
		{"", "/env/dir", "/env/dir"},
		{"/flag/dir", "/env/dir", "/flag/dir"},
		{"/flag/dir", "", "/flag/dir"},
		{"~/.claude-work", "/env/dir", work},
		{"~/.claude-work/", "", trailing},
		{`~\.claude-work`, "", backslash},
		{"~", "", home},
		{"~bob/.claude", "", "~bob/.claude"},
	}
	for _, tt := range tests {
		t.Setenv("CLAUDE_CONFIG_DIR", tt.env)
		if got := ConfigDir(tt.override); got != tt.want {
			t.Errorf("ConfigDir(%q) with env %q = %q, want %q", tt.override, tt.env, got, tt.want)
		}
	}
}

func TestLoadCredentialsUnexpandedHome(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	_, err := LoadCredentials(context.Background(), "~/.claude-work", time.Now())
	if err == nil || !strings.Contains(err.Error(), "the shell did not expand") || strings.Contains(err.Error(), "without a home directory") {
		t.Errorf("err = %v, want one about the unexpanded ~", err)
	}
}

func TestCredentialsDirDefault(t *testing.T) {
	home := filepath.FromSlash("/home/alice")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if got, want := CredentialsDir(""), filepath.Join(home, ".claude"); got != want {
		t.Errorf("CredentialsDir(\"\") = %q, want %q", got, want)
	}
	if got := CredentialsDir("/some/dir"); got != "/some/dir" {
		t.Errorf("CredentialsDir(/some/dir) = %q", got)
	}
}

func TestCredentialsDirRelative(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	t.Chdir(dir)
	want := map[string]string{}
	for _, rel := range []string{"work", "work/", "../work"} {
		want[rel] = dir + string(filepath.Separator) + rel
		if got := CredentialsDir(rel); got != want[rel] {
			t.Errorf("CredentialsDir(%q) = %q, want %q", rel, got, want[rel])
		}
	}
	t.Setenv(WorkingDirEnv, dir)
	t.Chdir(other)
	for rel, want := range want {
		if got := CredentialsDir(rel); got != want {
			t.Errorf("in a refresh, CredentialsDir(%q) = %q, want %q", rel, got, want)
		}
	}
}

func TestCredentialsDirRelativeThroughSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "a", "b"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("a", "b"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a", ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"tok"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(dir, "link"))
	if c, err := LoadCredentials(context.Background(), "..", time.Now()); err != nil || c.AccessToken != "tok" {
		t.Errorf("got %q, %v, want the login in the real parent directory", c.AccessToken, err)
	}
}

// The hashes were computed with sha256sum, independently of the code.
func TestKeychainService(t *testing.T) {
	tests := []struct{ dir, want string }{
		{"", "Claude Code-credentials"},
		{"/Users/alice/.claude-work", "Claude Code-credentials-be865d75"},
		{"/Users/alice/.claude-work/", "Claude Code-credentials-95672096"},
		{"/Users/alice/.claude", "Claude Code-credentials-5ac5e874"},
	}
	for _, tt := range tests {
		if got := KeychainService(tt.dir); got != tt.want {
			t.Errorf("KeychainService(%q) = %q, want %q", tt.dir, got, tt.want)
		}
	}
}

func TestLoadCredentialsKeychainGivesUpWithContext(t *testing.T) {
	oldGOOS, oldRead := goos, readKeychain
	t.Cleanup(func() { goos, readKeychain = oldGOOS, oldRead })
	goos = "darwin"
	readKeychain = func(ctx context.Context, _ string) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := LoadCredentials(ctx, t.TempDir(), time.Now()); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v, want the deadline", err)
	}
}

func TestLoadCredentialsKeychainService(t *testing.T) {
	oldGOOS, oldRead := goos, readKeychain
	t.Cleanup(func() { goos, readKeychain = oldGOOS, oldRead })
	goos = "darwin"
	var asked string
	readKeychain = func(_ context.Context, service string) ([]byte, error) {
		asked = service
		return []byte(`{"claudeAiOauth":{"accessToken":"tok"}}`), nil
	}

	dir := t.TempDir()
	c, err := LoadCredentials(context.Background(), dir, time.Now())
	if err != nil || c.AccessToken != "tok" {
		t.Fatalf("got %q, %v", c.AccessToken, err)
	}
	if want := KeychainService(dir); asked != want {
		t.Errorf("asked for %q, want %q", asked, want)
	}

	t.Chdir(dir)
	if _, err := LoadCredentials(context.Background(), "work", time.Now()); err != nil {
		t.Fatal(err)
	}
	if want := KeychainService("work"); asked != want {
		t.Errorf("relative dir asked for %q, want %q", asked, want)
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if _, err := LoadCredentials(context.Background(), "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if asked != "Claude Code-credentials" {
		t.Errorf("default dir asked for %q", asked)
	}
}

func TestLoadCredentialsWithoutHome(t *testing.T) {
	oldGOOS, oldRead := goos, readKeychain
	t.Cleanup(func() { goos, readKeychain = oldGOOS, oldRead })
	readKeychain = func(_ context.Context, service string) ([]byte, error) {
		return []byte(`{"claudeAiOauth":{"accessToken":"tok"}}`), nil
	}
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	t.Chdir(t.TempDir())
	if err := os.Mkdir(".claude", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(".claude", ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"cwd"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := CredentialsDir(""); got != "" {
		t.Errorf("CredentialsDir(\"\") = %q, want \"\"", got)
	}
	if got := ConfigDir("~/.claude-work"); got != "~/.claude-work" {
		t.Errorf("ConfigDir(~/.claude-work) = %q, want it unexpanded", got)
	}

	if err := os.MkdirAll(filepath.Join("~", ".claude-work"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("~", ".claude-work", ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"planted"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, g := range []string{"linux", "darwin"} {
		goos = g
		if c, err := LoadCredentials(context.Background(), ConfigDir("~/.claude-work"), time.Now()); err == nil || !strings.Contains(err.Error(), "cannot expand") {
			t.Errorf("%s: got %q, %v; want an error, not the login under the working directory", g, c.AccessToken, err)
		}
	}

	goos = "linux"
	if c, err := LoadCredentials(context.Background(), "", time.Now()); !errors.Is(err, errNoHome) {
		t.Errorf("got %q, %v; want errNoHome, not the login in the working directory", c.AccessToken, err)
	}
	goos = "darwin"
	if c, err := LoadCredentials(context.Background(), "", time.Now()); err != nil || c.AccessToken != "tok" {
		t.Errorf("got %q, %v; want the default Keychain item", c.AccessToken, err)
	}
}

func TestLoadCredentialsKeychainAfterUnusableFile(t *testing.T) {
	oldGOOS, oldRead := goos, readKeychain
	t.Cleanup(func() { goos, readKeychain = oldGOOS, oldRead })
	const (
		valid    = `{"claudeAiOauth":{"accessToken":"file"}}`
		expired  = `{"claudeAiOauth":{"accessToken":"file","expiresAt":1}}`
		noLogin  = `{"mcpOAuth":{}}`
		keychain = `{"claudeAiOauth":{"accessToken":"keychain"}}`
	)
	denied := errors.New("exit status 51")
	unwanted := errors.New("the Keychain was read")
	for _, tt := range []struct {
		name, goos, file string
		item             string
		itemErr          error
		want, wantErr    string
	}{
		{"valid file", "darwin", valid, "", unwanted, "file", ""},
		{"malformed file", "darwin", "{", "", unwanted, "", "unexpected end of JSON input"},
		{"expired file on Linux", "linux", expired, "", unwanted, "", ErrExpired.Error()},
		{"expired file", "darwin", expired, keychain, nil, "keychain", ""},
		{"file without login", "darwin", noLogin, keychain, nil, "keychain", ""},
		{"expired file, no item", "darwin", expired, "", errNoItem, "", ErrExpired.Error()},
		{"expired file, item without login", "darwin", expired, noLogin, nil, "", ErrExpired.Error()},
		{"expired file, Keychain denied", "darwin", expired, "", denied, "", denied.Error()},
		{"file without login, no item", "darwin", noLogin, "", errNoItem, "", "API key users have no plan limits"},
		{"file without login, expired item", "darwin", noLogin, expired, nil, "", ErrExpired.Error()},
		{"file without login, Keychain denied", "darwin", noLogin, "", denied, "", denied.Error()},
	} {
		t.Run(tt.name, func(t *testing.T) {
			goos = tt.goos
			readKeychain = func(context.Context, string) ([]byte, error) { return []byte(tt.item), tt.itemErr }
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte(tt.file), 0o600); err != nil {
				t.Fatal(err)
			}
			c, err := LoadCredentials(context.Background(), dir, time.Now())
			if c.AccessToken != tt.want {
				t.Errorf("token = %q, want %q", c.AccessToken, tt.want)
			}
			if (err != nil) != (tt.wantErr != "") || err != nil && !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want %q", err, tt.wantErr)
			}
			if tt.itemErr == denied && errors.Is(err, ErrNoLogin) {
				t.Error("an unreadable Keychain counts as no login")
			}
		})
	}
}
