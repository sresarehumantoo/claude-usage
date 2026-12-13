# claude-usage

Shows your Claude subscription usage (the 5-hour session limit, the weekly limit and any per-model weekly limits) in the terminal, and in the tmux status bar while the active pane is running Claude Code.

```
Session (5h)  ████████░░░░░░░░░░░░░░░░░░░░░░  27.1%  resets in 4h11m (17:10)
Weekly        █░░░░░░░░░░░░░░░░░░░░░░░░░░░░░   3.6%  resets in 6d23h (Tue 15 Dec 12:00)
Weekly Fable  ░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░   0.0%  resets in 6d23h (Tue 15 Dec 12:00)
Extra usage   off
```

It uses the login Claude Code already has, and queries the same usage endpoint as Claude Code's `/usage` command. That endpoint is not a documented public API, so it may change without notice.

## Install

With Go 1.21 or newer:

```sh
go install github.com/sresarehumantoo/claude-usage@latest
```

Or from a clone, `make install` builds it into `~/.local/bin` (set `PREFIX` to change that), and `make uninstall` removes it. Prebuilt binaries for Linux and macOS are on the releases page.

## Usage

```sh
claude-usage           # bars for every limit
claude-usage --json    # the raw API response
claude-usage --tmux    # the status-bar line
```

| Flag | Default | |
| --- | --- | --- |
| `--max-age` | `0`, or `5m` with `--tmux` | reuse a cached response younger than this |
| `--warn` / `--crit` | `50` / `80` | percent at which a limit turns yellow / red |
| `--ok-color`, `--warn-color`, `--crit-color`, `--dim-color` | `green`, `yellow`, `red`, `colour244` | tmux colors for `--tmux` |
| `--version` | | print the version |

Color in the terminal follows `NO_COLOR` and is off when output is not a terminal. To fit the terminal width (or `COLUMNS` when output is not a terminal), the bars shrink, then the reset dates go, then the bars; very narrow terminals still wrap. `claude-usage --help` also lists the environment variables and exit codes: 0 when usage was shown, even from the cache after a failed fetch; 1 when there is nothing to show; 2 for invalid flags.

### Credentials

In order, it uses:

1. `CLAUDE_CODE_OAUTH_TOKEN`, if set.
2. `$CLAUDE_CONFIG_DIR/.credentials.json`, by default `~/.claude/.credentials.json` (Linux, and macOS if present).
3. On macOS, the `Claude Code-credentials` Keychain item. macOS may ask once to allow access.

It never refreshes the token itself, because that would rotate the refresh token and log Claude Code out. If the token has expired, start `claude` once. API key logins have no plan limits, so there is nothing to show.

Responses are cached per account in the user cache directory (`~/.cache/claude-usage` on Linux, `~/Library/Caches/claude-usage` on macOS). When a fetch fails, the last cached response is shown, and a note on stderr gives its age and the error. With `--json` that note is the only sign of stale data: stdout is still the cached response and the exit code is 0.

## tmux plugin

Requires tmux 3.0 or newer. Put `#{claude_usage}` where you want it in `status-right` (or `status-left`) before TPM runs, and add the plugin:

```tmux
set -g status-right '#{claude_usage}%R'
set -g @plugin 'sresarehumantoo/claude-usage'
```

Without TPM, run the plugin script after setting `status-right`:

```tmux
run-shell /path/to/claude-usage/claude-usage.tmux
```

The segment shows only the session and weekly limits, like `5h 27% 4h10m · wk 4%`, and only while the active pane's command matches `@claude-usage-match`. It refreshes every `status-interval`, but the API is called at most once per `@claude-usage-max-age`, however many tmux clients are attached. A trailing `?` means the last fetch failed and cached data is shown; a failed fetch is retried after `@claude-usage-max-age`, doubling after each consecutive failure up to 30 minutes, or later if the API sends `Retry-After`. Without a subscription login the segment stays empty; run `claude-usage` in a terminal to see why.

The plugin uses `bin/claude-usage` in the plugin directory, building or rebuilding it when Go is installed and the sources are newer. Otherwise it uses `claude-usage` from `PATH`, or `@claude-usage-bin`.

| Option | Default | |
| --- | --- | --- |
| `@claude-usage-match` | `^claude$` | regex on `pane_current_command` that enables the segment (use `^(claude\|node)$` for npm installs) |
| `@claude-usage-max-age` | `5m` | cache lifetime |
| `@claude-usage-warn` / `-crit` | `50` / `80` | thresholds in percent |
| `@claude-usage-ok-color` / `-warn-color` / `-crit-color` | `green` / `yellow` / `red` | percent colors |
| `@claude-usage-dim-color` | `colour244` | labels and reset time |
| `@claude-usage-suffix` | a space | text after the segment |
| `@claude-usage-insert-before` | | instead of the placeholder, insert the segment before the first occurrence of this text in `status-right` |
| `@claude-usage-bin` | | use this binary instead |

Option values must not contain `'`. The segment only sets foreground colors, so it inherits the background of whatever segment it sits in.

## Troubleshooting

**The tmux segment is empty.** The segment only shows while the active pane's command matches `@claude-usage-match`. With Claude Code running in the active pane, check what tmux sees with `tmux display -p '#{pane_current_command}'` (from another terminal, or as `display '#{pane_current_command}'` at the tmux command prompt). npm installs usually show `node`, so set `@claude-usage-match` to `^(claude|node)$`. If the command matches, run `claude-usage` in a terminal to see the error.

**Access token expired, or 401 Unauthorized.** The token is expired or was revoked. Start `claude` once so it refreshes the login; claude-usage never refreshes it itself. With `CLAUDE_CODE_OAUTH_TOKEN`, replace the token instead.

**403 Forbidden.** The token was refused for usage data. With `CLAUDE_CODE_OAUTH_TOKEN` this may mean that token cannot read usage at all; unset it to use Claude Code's own login.

**429 Too Many Requests.** The usage API is rate limiting you, and cached data is shown meanwhile. The message says when to retry if the API sent `Retry-After` or `--max-age` is nonzero (5m with `--tmux`), and runs with a nonzero `--max-age` wait until then. A plain terminal run calls the API every time.

**No plan limits reported.** The API answered but listed no limits for this login, so there is nothing to draw.

## Development

```sh
make test   # go test -race ./...
make ci     # gofmt, go vet, golangci-lint, shellcheck and tests, as CI runs them
```

## License

MIT
