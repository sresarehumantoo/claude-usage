package usage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

var (
	ErrNoLogin = errors.New("no Claude subscription login found")
	ErrExpired = errors.New("access token expired; start `claude` once to refresh it")
	errNoHome  = errors.New("no home directory to find .claude in; set CLAUDE_CONFIG_DIR or --config-dir")
	errNoItem  = errors.New("no such item")
)

const keychainService = "Claude Code-credentials"

type Credentials struct {
	AccessToken      string `json:"accessToken"`
	ExpiresAt        int64  `json:"expiresAt"`
	SubscriptionType string `json:"subscriptionType"`
}

var (
	goos         = runtime.GOOS
	readKeychain = func(ctx context.Context, service string) ([]byte, error) {
		out, err := exec.CommandContext(ctx, "security", "find-generic-password", "-s", service, "-w").Output()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return out, keychainError(err)
	}
)

// keychainError maps exit status 44, errSecItemNotFound, to errNoItem, so
// that a missing item reads as no login while a denied one stays an error.
func keychainError(err error) error {
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 44 {
		return errNoItem
	}
	return err
}

// ConfigDir returns override, with a leading ~ expanded when the home
// directory is known, or else CLAUDE_CONFIG_DIR, or "" when neither is set and
// Claude Code uses its default.
func ConfigDir(override string) string {
	if override == "" {
		return os.Getenv("CLAUDE_CONFIG_DIR")
	}
	if homeRelative(override) {
		home, err := os.UserHomeDir()
		if err != nil {
			return override
		}
		if runtime.GOOS == "windows" {
			return filepath.Join(home, override[1:])
		}
		// Joining would clean the path, which changes the Keychain item it names.
		return home + override[1:]
	}
	return override
}

func homeRelative(dir string) bool {
	return dir == "~" || strings.HasPrefix(dir, "~") && os.IsPathSeparator(dir[1])
}

// CredentialsDir is the directory holding .credentials.json for configDir, or
// "" for the default when the home directory is unknown.
func CredentialsDir(configDir string) string {
	if configDir != "" {
		return configDir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude")
}

// KeychainService is the Keychain item Claude Code keeps its login in. Once
// CLAUDE_CONFIG_DIR is set, even to the default, Claude Code appends a hash
// of the value exactly as given, without cleaning the path.
func KeychainService(configDir string) string {
	if configDir == "" {
		return keychainService
	}
	sum := sha256.Sum256([]byte(configDir))
	return keychainService + "-" + hex.EncodeToString(sum[:4])
}

// LoadCredentials reads the login Claude Code stored for configDir (see
// ConfigDir), falling back to the Keychain on macOS when the file has no
// usable login. It never refreshes the token: that would rotate the refresh
// token out from under Claude Code.
func LoadCredentials(ctx context.Context, configDir string, now time.Time) (Credentials, error) {
	// Reading a leading ~ relative to the working directory could pick up a
	// planted login.
	if homeRelative(configDir) {
		if _, err := os.UserHomeDir(); err != nil {
			return Credentials{}, fmt.Errorf("cannot expand %s without a home directory; use an absolute path", configDir)
		}
		return Credentials{}, fmt.Errorf("config directory %s starts with a ~ the shell did not expand; use an absolute path", configDir)
	}
	dir := CredentialsDir(configDir)
	if dir == "" && goos != "darwin" {
		return Credentials{}, errNoHome
	}
	path := filepath.Join(dir, ".credentials.json")
	var data []byte
	err := os.ErrNotExist
	if dir != "" {
		data, err = readRegular(path)
	}
	c, err := checkCredentials(path, data, err, now)
	if goos != "darwin" || !errors.Is(err, ErrNoLogin) && !errors.Is(err, ErrExpired) {
		return c, err
	}
	service := KeychainService(configDir)
	data, kerr := readKeychain(ctx, service)
	c, kerr = checkCredentials("the macOS Keychain ("+service+")", data, kerr, now)
	// Without a login in the Keychain either, the error about the file says
	// more. A Keychain that could not be read may hold the login in use.
	if errors.Is(kerr, ErrNoLogin) && !errors.Is(err, os.ErrNotExist) {
		return Credentials{}, err
	}
	return c, kerr
}

func checkCredentials(path string, data []byte, err error, now time.Time) (Credentials, error) {
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, errNoItem) {
		return Credentials{}, fmt.Errorf("%w: reading %s: %w (log in with `claude` first)", ErrNoLogin, path, err)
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

// readRegular opens path nonblocking and reads it only if it is a regular
// file, so that a FIFO there cannot hang a refresh holding the fetch lock.
func readRegular(path string) ([]byte, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|nonblock, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if fi, err := file.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	b, err := io.ReadAll(io.LimitReader(file, maxBody+1))
	if err == nil && len(b) > maxBody {
		err = fmt.Errorf("%s is larger than %d bytes", path, maxBody)
	}
	return b, err
}

func ParseCredentials(data []byte, now time.Time) (Credentials, error) {
	var f struct {
		OAuth *Credentials `json:"claudeAiOauth"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return Credentials{}, err
	}
	if f.OAuth == nil || f.OAuth.AccessToken == "" {
		return Credentials{}, fmt.Errorf("%w (API key users have no plan limits)", ErrNoLogin)
	}
	if f.OAuth.ExpiresAt > 0 && now.UnixMilli() >= f.OAuth.ExpiresAt {
		return Credentials{}, ErrExpired
	}
	return *f.OAuth, nil
}
