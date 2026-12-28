package usage

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const DefaultURL = "https://api.anthropic.com/api/oauth/usage"

const maxBody = 1 << 20

// MaxSource is the most output accepted from a Source.
const MaxSource = maxBody

var errNoCacheDir = errors.New("no user cache directory")

type Fetcher struct {
	URL    string
	Client *http.Client
	// CacheFile holds the last response; empty disables caching, and with it
	// every fetch with a max age.
	CacheFile string
	// Token supplies the access token, and is only called on a cache miss. It
	// should give up when ctx ends, since it may run security on macOS.
	Token func(context.Context) (string, error)
	// EnvToken means Token comes from CLAUDE_CODE_OAUTH_TOKEN, which changes
	// the advice given for 401 and 403 responses.
	EnvToken bool
	// Source, when set, supplies the response instead of the API, and Token
	// is not used.
	Source func(context.Context) ([]byte, error)

	root *os.Root
}

type Snapshot struct {
	Body      []byte
	FetchedAt time.Time
	// Stale is set when Get's fetch failed and Body came from an older cache,
	// or when Cached found the cache no longer fresh.
	Stale bool
	// CacheErr says why the cache directory was not used.
	CacheErr error
}

// CacheFile is the cache path under the user cache directory for key, a
// config directory or "token:" followed by the token. The cache follows the
// directory, not the login in it, so after switching accounts in one directory
// the previous account's numbers can still be shown. It returns "", which
// turns caching off, when there is no user cache directory.
func CacheFile(key string) string {
	dir, err := os.UserCacheDir()
	if err != nil || !filepath.IsAbs(dir) {
		return ""
	}
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(dir, "claude-usage", "usage-"+hex.EncodeToString(sum[:6])+".json")
}

// Get returns the usage body, from the cache when it is younger than maxAge
// and none of its limits has reset since.
// With maxAge set it needs a cache it can write to, and fails without one.
// When a fetch fails but a cache exists, it returns the stale snapshot along
// with the fetch error, unless the error is ErrNoLogin or the cache is older
// than maxStale. A failed request is not retried before the time the
// server sent in Retry-After. With maxAge set, it is also not retried for
// maxAge, doubling with each consecutive failure up to maxBackoff, so a status
// line redrawing every few seconds cannot keep a rate limit tripped. A request
// that got no response only waits for unreachableRetry.
func (f *Fetcher) Get(ctx context.Context, maxAge time.Duration) (Snapshot, error) {
	g := *f
	cacheErr := errNoCacheDir
	if f.CacheFile != "" {
		if g.root, cacheErr = openCache(filepath.Dir(f.CacheFile)); cacheErr == nil {
			defer g.root.Close()
		}
	}
	// The cache is what throttles runs with a max age, such as every tmux
	// client on every redraw, so without it they don't call the API at all.
	if g.root == nil && maxAge > 0 {
		hint := "make it a directory only you can write to"
		if f.CacheFile == "" {
			hint = "set HOME or XDG_CACHE_HOME (LocalAppData on Windows)"
		}
		return Snapshot{CacheErr: cacheErr}, cleanError{unthrottled(cacheErr, hint)}
	}
	snap, err := g.get(ctx, maxAge)
	snap.CacheErr = cacheErr
	if err != nil {
		err = cleanError{err}
	}
	return snap, err
}

func unthrottled(reason error, hint string) error {
	return fmt.Errorf("not calling the usage API without a cache to throttle it: %w; %s, or run without --max-age", reason, hint)
}

// cleanError strips control characters from an error's text, which can carry
// a server's or proxy's reason phrase.
type cleanError struct{ err error }

func (e cleanError) Error() string { return stripControl(e.err.Error()) }
func (e cleanError) Unwrap() error { return e.err }

func (f *Fetcher) get(ctx context.Context, maxAge time.Duration) (Snapshot, error) {
	cached, cachedAt, cacheErr := f.readCache()
	if cacheErr == nil && fresh(cached, cachedAt, maxAge) {
		return Snapshot{Body: cached, FetchedAt: cachedAt}, nil
	}

	unlock, err := f.lock(ctx)
	if err == nil {
		defer unlock()
		// Another process may have fetched while this one waited for the lock.
		cached, cachedAt, cacheErr = f.readCache()
		if cacheErr == nil && fresh(cached, cachedAt, maxAge) {
			return Snapshot{Body: cached, FetchedAt: cachedAt}, nil
		}
		var body []byte
		body, err = f.refresh(ctx, maxAge)
		if err == nil {
			return Snapshot{Body: body, FetchedAt: time.Now()}, nil
		}
	}
	// Without a login there is no account for the cache to belong to.
	if cacheErr == nil && !errors.Is(err, ErrNoLogin) && time.Since(cachedAt).Abs() <= maxStale {
		return Snapshot{Body: cached, FetchedAt: cachedAt, Stale: true}, err
	}
	return Snapshot{}, err
}

// fresh treats a cache from the future as stale, since its age is unknown,
// but allows clockSkew because file times can run slightly ahead of time.Now.
// A cache with a limit that has reset since is stale at any age.
func fresh(cached []byte, cachedAt time.Time, maxAge time.Duration) bool {
	now := time.Now()
	age := now.Sub(cachedAt)
	return age > -clockSkew && age < maxAge && !resetSince(cached, cachedAt, now)
}

// resetSince leaves out limits that had already reset when they were fetched,
// since fetching again right away would likely return the same.
func resetSince(cached []byte, cachedAt, now time.Time) bool {
	u, err := Parse(cached)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(u.AllLimits(), func(l Limit) bool { return l.Expired(now) && !l.Expired(cachedAt) })
}

const clockSkew = time.Second

// Cached returns the cached response without fetching, with Stale set when
// it is not younger than maxAge or a limit in it has reset since. Like Get, it
// shows nothing older than maxStale or after the login was found gone.
func (f *Fetcher) Cached(maxAge time.Duration) (Snapshot, error) {
	if f.CacheFile == "" {
		return Snapshot{}, errNoCacheDir
	}
	g := *f
	var err error
	if g.root, err = openCache(filepath.Dir(f.CacheFile)); err != nil {
		return Snapshot{CacheErr: err}, err
	}
	defer g.root.Close()
	body, at, err := g.readCache()
	if err != nil {
		return Snapshot{}, err
	}
	if time.Since(at).Abs() > maxStale {
		return Snapshot{}, errors.New("the cache is too old to show")
	}
	if fl, ok := g.readFailure(); ok && fl.NoLogin {
		return Snapshot{}, ErrNoLogin
	}
	return Snapshot{Body: body, FetchedAt: at, Stale: !fresh(body, at, maxAge)}, nil
}

func (f *Fetcher) refresh(ctx context.Context, maxAge time.Duration) ([]byte, error) {
	now := time.Now()
	fl, ok := f.readFailure()
	fl = fl.dropFuture(now, maxAge)
	backingOff := ok && fl.backingOff(now, maxAge)
	if backingOff && fl.waiting(now) {
		return nil, fl.err(now, maxAge)
	}
	// Writing the record back shows that the outcome can be recorded too, which
	// is what keeps the next run from loading the token and fetching again.
	if maxAge > 0 {
		if err := f.writeFailure(fl); err != nil {
			return nil, unthrottled(err, "make "+filepath.Dir(f.CacheFile)+" writable or free up disk space")
		}
	}
	token, err := f.token(ctx)
	id := tokenID(token)
	// The refused token's backoff is moot once its login is gone.
	if backingOff && !errors.Is(err, ErrNoLogin) && (err != nil || id == fl.Token) {
		fl.Checked = now
		if errors.Is(err, context.DeadlineExceeded) {
			fl = fl.tokenTimedOut(time.Now(), maxAge)
		}
		_ = f.writeFailure(fl)
		return nil, fl.err(now, maxAge)
	}
	if err != nil {
		// Keeping the count lets the backoff of an outage go on afterwards.
		if maxAge > 0 {
			fl.TokenErr, fl.NoLogin, fl.Err = true, errors.Is(err, ErrNoLogin), stripControl(err.Error())
			if errors.Is(err, context.DeadlineExceeded) {
				fl = fl.tokenTimedOut(time.Now(), maxAge)
			} else {
				fl.Until = now.Add(min(maxAge, tokenRetry))
			}
			_ = f.writeFailure(fl)
		}
		return nil, err
	}
	// A new token, such as one Claude Code just refreshed, resets the backoff
	// but not the server's Retry-After, which is for the account.
	if fl.Token != id {
		fl.Until, fl.Count = time.Time{}, 0
	}
	body, status, retryAfter, err := f.fetch(ctx, token)
	if err == nil {
		if err := f.writeCache(body); err != nil && maxAge > 0 {
			_ = f.writeFailure(failure{Until: time.Now().Add(maxAge), Token: id, Err: stripControl("saving the last response: " + err.Error())})
		} else {
			f.clearFailure()
		}
		return body, nil
	}
	// Runs without maxAge ignore the backoff, so they leave its count alone.
	now = time.Now()
	next := failure{Until: fl.Until, Count: fl.Count, Token: id, Status: status, Checked: now}
	if retryAfter > 0 {
		next.RetryAfter = now.Add(retryAfter)
	}
	switch {
	case maxAge > 0 && status == 0 && f.Source == nil:
		// Keeping the count lets the backoff of a rate limit go on afterwards.
		next.Until = now.Add(min(maxAge, unreachableRetry))
	case maxAge > 0:
		next.Count++
		next.Until = now.Add(max(backoff(maxAge, next.Count), retryAfter))
	}
	if maxAge > 0 || retryAfter > 0 {
		next.Err = stripControl(err.Error())
		_ = f.writeFailure(next)
	}
	return nil, next.withRetryTime(err, now, maxAge)
}

// ShortTime formats t in now's location as 15:04, adding the date when t is
// on another day.
func ShortTime(t, now time.Time) string {
	t = t.In(now.Location())
	if ty, tm, td := t.Date(); ty != now.Year() || tm != now.Month() || td != now.Day() {
		return t.Format("Mon 2 Jan 15:04")
	}
	return t.Format("15:04")
}

const maxBackoff = 30 * time.Minute

// maxStale is the oldest cache shown after a failed fetch. A day rides out an
// outage, but by then the session limit has reset several times and the
// weekly one may be far off.
const maxStale = 24 * time.Hour

// tokenRetry is how long runs with a max age wait after failing to load the
// token. It is short, so that logging in shows up soon.
const tokenRetry = time.Minute

// unreachableRetry is how long runs with a max age wait after a request that
// got no response. It is short, so that usage is back soon after the network.
const unreachableRetry = time.Minute

func backoff(base time.Duration, failures int) time.Duration {
	d := base
	for i := 1; i < failures && d < maxBackoff; i++ {
		d = min(2*d, maxBackoff)
	}
	return d
}

// openCache creates the cache directory and opens it as a root, so that later
// operations stay in the directory that was checked even if its path is
// swapped. It refuses a directory another user could plant or replace files
// in.
func openCache(dir string) (*os.Root, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	if err := checkCacheDir(dir, root); err != nil {
		root.Close()
		return nil, err
	}
	return root, nil
}

func checkCacheDir(dir string, root *os.Root) error {
	fi, err := root.Stat(".")
	if err != nil {
		return err
	}
	li, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	switch {
	case li.Mode()&os.ModeSymlink != 0:
		return fmt.Errorf("%s is a symlink", dir)
	case li.Mode().Type() != os.ModeDir:
		return fmt.Errorf("%s is not a directory", dir)
	case !os.SameFile(fi, li):
		return fmt.Errorf("%s was replaced while it was opened", dir)
	}
	return checkOwner(dir, fi)
}

var errLocked = errors.New("locked by another process")

// lock serializes fetches across processes, so that tmux clients whose caches
// expire together send one request between them. It only fails when ctx ends
// while another process holds the lock; any other problem skips locking.
func (f *Fetcher) lock(ctx context.Context) (func(), error) {
	noop := func() {}
	if f.root == nil {
		return noop, nil
	}
	lf, err := openFile(f.root, filepath.Base(f.CacheFile)+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	// macOS can fail an O_CREATE open with ENOENT while another process
	// creates the same file, which by then exists.
	for i := 0; i < 3 && errors.Is(err, os.ErrNotExist); i++ {
		lf, err = openFile(f.root, filepath.Base(f.CacheFile)+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	}
	if err != nil {
		return noop, nil
	}
	for {
		err := lockFile(lf)
		if err == nil {
			return func() { unlockFile(lf); lf.Close() }, nil
		}
		if !errors.Is(err, errLocked) {
			lf.Close()
			return noop, nil
		}
		select {
		case <-ctx.Done():
			lf.Close()
			return nil, fmt.Errorf("waiting for another fetch: %w", ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (f *Fetcher) token(ctx context.Context) (string, error) {
	if f.Source != nil {
		return "", nil
	}
	return f.Token(ctx)
}

// fetch returns status 0 when no response arrived.
func (f *Fetcher) fetch(ctx context.Context, token string) (body []byte, status int, retryAfter time.Duration, err error) {
	if f.Source != nil {
		return f.fetchSource(ctx)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL, nil)
	if err != nil {
		return nil, 0, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("User-Agent", "claude-usage")
	// net/http keeps Authorization on a redirect to the same host, even from
	// https to http, so a redirect is a failed fetch instead.
	client := *f.Client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, 0, err
	}
	defer resp.Body.Close()
	body, err = io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, resp.StatusCode, 0, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()), f.statusError(resp)
	}
	if _, err := Parse(body); err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("unexpected usage API response: %w", err)
	}
	return body, resp.StatusCode, 0, nil
}

func (f *Fetcher) fetchSource(ctx context.Context) ([]byte, int, time.Duration, error) {
	body, err := f.Source(ctx)
	if err != nil {
		return nil, 0, 0, err
	}
	if len(body) > maxBody {
		return nil, 0, 0, fmt.Errorf("source command printed more than %d bytes", maxBody)
	}
	if _, err := Parse(body); err != nil {
		return nil, 0, 0, fmt.Errorf("unexpected source command output: %w", err)
	}
	return body, 0, 0, nil
}

func (f *Fetcher) statusError(resp *http.Response) error {
	err := fmt.Errorf("usage API returned %s", resp.Status)
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		if f.EnvToken {
			return fmt.Errorf("%w: the token in CLAUDE_CODE_OAUTH_TOKEN is expired or invalid", err)
		}
		return fmt.Errorf("%w: the access token is expired or invalid; start `claude` once to refresh it", err)
	case http.StatusForbidden:
		if f.EnvToken {
			return fmt.Errorf("%w: the token in CLAUDE_CODE_OAUTH_TOKEN may not have access to usage data; unset it to use the Claude Code login", err)
		}
	}
	return err
}

// maxRetryAfter caps the wait a server can ask for. It covers any plausible
// rate limit window, and a bogus value then costs one request an hour instead
// of stopping fetches for good.
const maxRetryAfter = time.Hour

func parseRetryAfter(v string, now time.Time) time.Duration {
	var d time.Duration
	if secs, err := strconv.ParseInt(v, 10, 64); err == nil {
		d = time.Duration(min(secs, int64(maxRetryAfter/time.Second))) * time.Second
	} else if t, err := http.ParseTime(v); err == nil {
		d = t.Sub(now)
	}
	return min(max(d, 0), maxRetryAfter)
}

// failure records a failed fetch. Every run waits for RetryAfter, which the
// server sent; only runs with a max age also wait for Until, the backoff.
type failure struct {
	Until      time.Time `json:"until"`
	RetryAfter time.Time `json:"retry_after,omitzero"`
	Err        string    `json:"error"`
	Count      int       `json:"count"`
	// Token identifies the token that failed, without revealing it.
	Token string `json:"token"`
	// Status is the HTTP status of the failed request, and Checked when the
	// token was last loaded for it.
	Status  int       `json:"status,omitempty"`
	Checked time.Time `json:"checked,omitzero"`
	// TokenErr means loading the token failed, NoLogin because there is none.
	TokenErr bool `json:"token_error,omitempty"`
	NoLogin  bool `json:"no_login,omitempty"`
}

func (fl failure) err(now time.Time, maxAge time.Duration) error {
	if fl.NoLogin {
		return ErrNoLogin
	}
	// Up to v0.3.0 the text included the retry time of the run that failed.
	text, _, _ := strings.Cut(fl.Err, "; retry after ")
	return fl.withRetryTime(errors.New(text), now, maxAge)
}

func (fl failure) withRetryTime(err error, now time.Time, maxAge time.Duration) error {
	if !fl.backingOff(now, maxAge) {
		return err
	}
	return fmt.Errorf("%w; retry after %s", err, ShortTime(fl.retryAt(maxAge), now))
}

// retryAt is when a run with maxAge may fetch again.
func (fl failure) retryAt(maxAge time.Duration) time.Time {
	if maxAge > 0 && fl.Until.After(fl.RetryAfter) {
		return fl.Until
	}
	return fl.RetryAfter
}

// dropFuture clears times further ahead than refresh sets them, which were
// recorded before the clock was set back.
func (fl failure) dropFuture(now time.Time, maxAge time.Duration) failure {
	now = now.Add(clockSkew)
	if fl.Until.After(now.Add(max(maxAge, maxRetryAfter))) {
		fl.Until = time.Time{}
	}
	if fl.RetryAfter.After(now.Add(maxRetryAfter)) {
		fl.RetryAfter = time.Time{}
	}
	if fl.Checked.After(now) {
		fl.Checked = time.Time{}
	}
	return fl
}

// tokenTimedOut backs off after loading the token ran out of time, which on
// macOS can mean a Keychain prompt nobody answered. Doubling the wait like a
// failed fetch, instead of retrying after tokenRetry, keeps a background run
// from raising the prompt again every minute.
func (fl failure) tokenTimedOut(now time.Time, maxAge time.Duration) failure {
	fl.TokenErr = true
	fl.Count++
	if until := now.Add(backoff(max(maxAge, tokenRetry), fl.Count)); until.After(fl.Until) {
		fl.Until = until
	}
	return fl
}

func (fl failure) backingOff(now time.Time, maxAge time.Duration) bool {
	return now.Before(fl.retryAt(maxAge))
}

// waiting reports whether a refresh during the backoff would only return the
// recorded failure. Loading the token can run security on macOS, so a backoff
// is honored without it. Only a refused token can be cured by a new one, so
// only then is the token checked, and at most once per tokenRetry.
func (fl failure) waiting(now time.Time) bool {
	refused := fl.Status == http.StatusUnauthorized || fl.Status == http.StatusForbidden
	return fl.TokenErr || !refused || now.Before(fl.RetryAfter) || now.Before(fl.Checked.Add(tokenRetry))
}

func tokenID(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:8])
}

func (f *Fetcher) failureFile() string {
	return f.CacheFile + ".failed"
}

func (f *Fetcher) readFailure() (failure, bool) {
	var fl failure
	if f.root == nil {
		return fl, false
	}
	b, _, err := readFile(f.root, filepath.Base(f.failureFile()))
	if err != nil || json.Unmarshal(b, &fl) != nil {
		return fl, false
	}
	return fl, true
}

func (f *Fetcher) writeFailure(fl failure) error {
	if f.root == nil {
		return nil
	}
	b, _ := json.Marshal(fl)
	return writeFile(f.root, filepath.Base(f.failureFile()), b)
}

func (f *Fetcher) clearFailure() {
	if f.root != nil {
		_ = f.root.Remove(filepath.Base(f.failureFile()))
	}
}

func (f *Fetcher) readCache() ([]byte, time.Time, error) {
	if f.root == nil {
		return nil, time.Time{}, os.ErrNotExist
	}
	return readFile(f.root, filepath.Base(f.CacheFile))
}

func (f *Fetcher) writeCache(body []byte) error {
	if f.root == nil {
		return nil
	}
	return writeFile(f.root, filepath.Base(f.CacheFile), body)
}

func openFile(root *os.Root, name string, flag int, perm os.FileMode) (*os.File, error) {
	file, err := root.OpenFile(name, flag|nonblock, perm)
	if err != nil {
		return nil, err
	}
	if fi, err := file.Stat(); err != nil || !fi.Mode().IsRegular() {
		file.Close()
		return nil, fmt.Errorf("%s is not a regular file", name)
	}
	return file, nil
}

func readFile(root *os.Root, name string) ([]byte, time.Time, error) {
	file, err := openFile(root, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil {
		return nil, time.Time{}, err
	}
	b, err := io.ReadAll(io.LimitReader(file, maxBody+1))
	if err == nil && len(b) > maxBody {
		err = fmt.Errorf("%s is larger than %d bytes", name, maxBody)
	}
	return b, st.ModTime(), err
}

// writeFile replaces name with a new file instead of writing through it, so a
// symlink at name is replaced rather than followed.
func writeFile(root *os.Root, name string, data []byte) error {
	tmp := name + "-" + rand.Text() + ".tmp"
	file, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if cerr := file.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = root.Rename(tmp, name)
	}
	if err != nil {
		_ = root.Remove(tmp)
	}
	return err
}
