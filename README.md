# claude-usage

Shows your Claude subscription usage (the 5-hour session limit, the weekly limit and any per-model weekly limits) in the terminal, in the tmux status bar while the active pane is running Claude Code, and in Claude Code's own status line or a shell prompt.

```
Session (5h)  ████│███░░░░░░░░░░░░░░░░░░░░░░  27.1%  resets in 4h11m (03:36)
Weekly        ██████│███████████░░░░░░░░░░░░  60.0%  resets in 5d13h (Thu 31 Dec 12:25)
Weekly Fable  █░░░░░│░░░░░░░░░░░░░░░░░░░░░░░   3.6%  resets in 5d13h (Thu 31 Dec 12:25)
Extra usage   off
```

The `│` on a bar marks how much of that limit's window has elapsed, so a bar filled past it is being used up faster than the window passes.

It uses the login Claude Code already has, and queries the same usage endpoint as Claude Code's `/usage` command. That endpoint is not a documented public API, so it may change without notice.

It runs on Linux, macOS and Windows. The tmux plugin needs a Unix shell, so on Windows use it under WSL.

## Install

With Go 1.26 or newer:

```sh
go install github.com/sresarehumantoo/claude-usage@latest
```

Or from a clone, `make install` builds it into `~/.local/bin` (set `PREFIX` to change that), and `make uninstall` removes it. Prebuilt binaries for Linux, macOS and Windows (amd64 and arm64) are on the releases page.

### Verifying releases

Release archives carry a GitHub build provenance attestation. To check that an archive was built from this repository by its release workflow:

```sh
gh attestation verify claude-usage_<version>_linux_amd64.tar.gz --repo sresarehumantoo/claude-usage
```

The version in archive names has no leading `v`: the archive for `v1.2.0` is `claude-usage_1.2.0_linux_amd64.tar.gz`.

## Usage

```sh
claude-usage               # bars for every limit
claude-usage --json        # the raw API response
claude-usage --tmux        # the status-bar line
claude-usage --line        # a line for prompts and status bars
claude-usage --statusline  # the same for Claude Code's statusLine
```

| Flag | Default | |
| --- | --- | --- |
| `--max-age` | `0`, or `5m` with `--tmux`, `--line` or `--statusline` | reuse a cached response younger than this; at least `1m` with `--tmux`, `--line` and `--statusline` |
| `--warn` / `--crit` | `50` / `80` | percent at which a limit turns yellow / red |
| `--ok-color`, `--warn-color`, `--crit-color`, `--dim-color` | `green`, `yellow`, `red`, `colour244` | tmux colors for `--tmux` |
| `--scoped` | `off` | per-model weekly limits in `--tmux`, `--line` and `--statusline`: `off`, `warn` (only from `--warn`) or `always` |
| `--config-dir` | `$CLAUDE_CONFIG_DIR` or `~/.claude` | Claude Code config directory of the account to show, see [Credentials](#credentials) |
| `--source-command` | | shell command that prints the usage JSON, as `--json` does, to use instead of the API; runs with `sh`, which Windows usually lacks, see [Claude Code on another machine](#claude-code-on-another-machine) |
| `--pane` | | with `--tmux` and `--source-command`: use the command only while this tmux pane has `@claude-usage-source` set |
| `--no-stale` | off | fail instead of showing cached data when a fetch fails; not with `--tmux`, `--line` or `--statusline` |
| `--version` | | print the version |

Color in the terminal follows `NO_COLOR` and is off when output is not a terminal. To fit the terminal width (or `COLUMNS` when output is not a terminal), the bars shrink, then the reset dates go, then the bars; very narrow terminals still wrap. `claude-usage --help` also lists the environment variables and exit codes: 0 when usage was shown, even from the cache after a failed fetch; 1 when there is nothing to show, or when a fetch failed with `--no-stale`; 2 for invalid flags.

### Credentials

In order, it uses:

1. `CLAUDE_CODE_OAUTH_TOKEN`, if set and `--config-dir` is not.
2. `.credentials.json` in the config directory: `--config-dir`, else `$CLAUDE_CONFIG_DIR`, else `~/.claude` (Linux and Windows, and macOS if present).
3. On macOS, if that file is missing, has expired or holds no subscription login, the Keychain item Claude Code stores its login in: `Claude Code-credentials`, or with a config directory set, `Claude Code-credentials-` followed by the first 8 hex digits of the SHA-256 of that directory as written (Claude Code also normalizes it to Unicode NFC, which claude-usage does not, so a path with decomposed accented characters names a different item). macOS may ask once to allow access.

`--config-dir` stands in for `CLAUDE_CONFIG_DIR`, for when the environment is not the one Claude Code ran with (as in tmux). A leading `~` is expanded. On macOS the Keychain item depends on the exact spelling, so use the path `CLAUDE_CONFIG_DIR` held when you logged in, after shell expansion: a trailing slash names a different item, and so does `~/.claude` for a login made without `CLAUDE_CONFIG_DIR`.

Under WSL, if Claude Code runs on the Windows side, point claude-usage at its login with `--config-dir /mnt/c/Users/<you>/.claude` or `CLAUDE_CONFIG_DIR=/mnt/c/Users/<you>/.claude`.

It never refreshes the token itself, because that would rotate the refresh token and log Claude Code out. If the token has expired, start `claude` once. API key logins have no plan limits, so there is nothing to show.

Responses are cached in the user cache directory (`~/.cache/claude-usage` on Linux, `~/Library/Caches/claude-usage` on macOS, `%LocalAppData%\claude-usage` on Windows), one cache per config directory, or per token with `CLAUDE_CODE_OAUTH_TOKEN`. A cache is also refreshed once a limit in it has reset. The cache follows the directory, not the login in it: after logging in to another account in the same directory, the previous account's numbers can still be shown for up to `--max-age`, and as stale data while fetches fail. When a fetch fails, the last cached response is shown if it is less than a day old, and a note on stderr gives its age and the error. With `--json` that note is the only sign of stale data: stdout is still the cached response and the exit code is 0. With `--no-stale` the run fails instead: it prints only the error, on stderr, and the exit code is 1. A run that finds no subscription login, that is when neither the credentials file nor, on macOS, the Keychain item holds one, shows nothing cached. But a run only looks for the login when it is about to call the API, so after a logout cached data is still shown while it is younger than `--max-age` and during the backoff after an outage or rate limit. `--line` and `--statusline` leave that to their background refresh, so they show it until the refresh has found the login gone.

Without a user cache directory (when `HOME` is unset, as under cron or `env -i`), nothing is cached. Nor is anything cached when the `claude-usage` cache directory is a symlink, or on Linux and macOS when it belongs to another user or can be written by other users; Windows has no such check and relies on `%LocalAppData%` being private to the user. The cache is what throttles runs with a nonzero `--max-age`, so without it they don't call the API at all: the tmux segment and `--line` stay empty, and `--statusline` shows only what Claude Code passes it; a plain terminal run still calls it, and says on stderr why nothing was cached. When the directory cannot be written to, as on a full disk, runs with a nonzero `--max-age` don't call the API either, but still show what is cached.

## tmux plugin

Requires tmux 3.0a or newer. Put `#{claude_usage}` where you want it in `status-right` (or `status-left`) before TPM runs, and add the plugin:

```tmux
set -g status-right '#{claude_usage}%R'
set -g @plugin 'sresarehumantoo/claude-usage'
```

Without TPM, run the plugin script after setting `status-right`:

```tmux
run-shell /path/to/claude-usage/claude-usage.tmux
```

The segment shows the session and weekly limits, like `5h 27% 4h10m · wk 3%`, and per-model weekly limits only if `@claude-usage-scoped` asks for them, like `5h 27% 4h10m · wk 3% · fable 62%`. A weekly or per-model limit also shows its reset time once it reaches `@claude-usage-crit`, like `5h 27% 4h11m · wk 100% 2d18h`. The segment shows only while the active pane's command matches `@claude-usage-match`. It refreshes every `status-interval`, but the API is called at most once per `@claude-usage-max-age`, and once more when a limit resets, however many tmux clients are attached. A trailing `?` means the last fetch failed and cached data is shown. A limit that has reset since the data was fetched shows `?` in place of its percent, in the terminal too. A failed fetch is retried after `@claude-usage-max-age`, doubling after each consecutive failure up to 30 minutes, or later if the API sends `Retry-After` (at most an hour). When no response arrives, as without a network, the API is tried again after a minute, or after `@claude-usage-max-age` if that is shorter. Once a refresh finds no subscription login, the segment stays empty; run `claude-usage` in a terminal to see why. A login that is missing or could not be read (expired, or Keychain access denied) is tried again after a minute, or after `@claude-usage-max-age` if that is shorter. A Keychain prompt left unanswered for 10 seconds backs off like a failed fetch, so it does not come back every minute; a terminal run waits up to two minutes for it.

The plugin uses `@claude-usage-bin` if it is set. Otherwise it uses `bin/claude-usage` in the plugin directory, building or rebuilding it when Go is installed and the sources are newer, and then `claude-usage` from `PATH`. A failed build shows a message, and an earlier build is still used if there is one.

| Option | Default | |
| --- | --- | --- |
| `@claude-usage-match` | `^claude$` | regex on `pane_current_command` that enables the segment (use `^(claude\|node)$` for npm installs) |
| `@claude-usage-max-age` | `5m` | cache lifetime, at least `1m` |
| `@claude-usage-warn` / `-crit` | `50` / `80` | thresholds in percent |
| `@claude-usage-ok-color` / `-warn-color` / `-crit-color` | `green` / `yellow` / `red` | percent colors |
| `@claude-usage-dim-color` | `colour244` | labels and reset time |
| `@claude-usage-scoped` | `off` | per-model weekly limits: `off`, `warn` (each once it reaches `@claude-usage-warn`) or `always` |
| `@claude-usage-suffix` | a space | text after the segment |
| `@claude-usage-insert-before` | | instead of the placeholder, insert the segment before the first occurrence of this text in `status-right` |
| `@claude-usage-config-dir` | | Claude Code config directory of the account to show, passed as `--config-dir` |
| `@claude-usage-source-command` | | command that prints the usage of a pane's remote session, see [Claude Code on another machine](#claude-code-on-another-machine) |
| `@claude-usage-bin` | | use this binary, without building `bin/claude-usage` |

tmux runs the segment with its global environment, not the pane's, so a `CLAUDE_CONFIG_DIR` set only for `claude` is not seen there. To show another account, set `@claude-usage-config-dir`, for example to `~/.claude-work`. The segment then shows that account in every pane, except in panes marked as described in [A different account per pane](#a-different-account-per-pane).

### A different account per pane

To show the account that each pane's Claude Code uses, let the pane name its config directory, with the same options as for [Claude Code on another machine](#claude-code-on-another-machine):

```tmux
set -g @claude-usage-source-command 'claude-usage --json --no-stale --config-dir "$1"'
```

and start Claude Code with a wrapper in your shell, here `claude_in DIR [claude arguments]`:

```sh
claude_in() {
    [ -n "$TMUX" ] && tmux set -p -t "$TMUX_PANE" @claude-usage-source "$1"
    CLAUDE_CONFIG_DIR=$1 claude "${@:2}"
    local rc=$?
    [ -n "$TMUX" ] && tmux set -pu -t "$TMUX_PANE" @claude-usage-source
    return $rc
}
```

For example, `claude_in ~/.claude-work`. The directory must be an absolute path, which the shell makes of `~`, of at most 128 letters, digits and `._@:/+=-`; with a space or any other character in it the segment stays empty. On macOS, spell it exactly as when you logged in, see [Credentials](#credentials). A plain `claude` shows the account of `@claude-usage-config-dir` as before. If `claude-usage` is not on tmux's `PATH`, give its full path. There is one source command for all panes, so to show remote sessions as well, use a script that tells a directory from a host by its leading `/`.

### Claude Code on another machine

When Claude Code runs over ssh, mosh or similar, the pane's command is `ssh`, and the usage that matters is that of the remote login. tmux cannot see either, so whatever opens the connection marks the pane, and a command you choose fetches the usage:

- `@claude-usage-source`, a pane option, says the pane is showing a remote session. Its value, at most 128 letters, digits and `._@:/+=-`, is yours to define, for example the host. Set on a window or a session, or globally, it applies to all panes there without a value of their own.
- `@claude-usage-source-command` runs with `sh` and that value as `$1`, and prints the usage JSON, which `claude-usage --json --no-stale` prints on the remote.

While the pane option is set, the segment shows whatever the pane's command is, with that command's data, cached and backed off like the API, one cache per value. While it is unset, the segment works as before. The command runs without a terminal and with an empty stdin, so use a login that does not prompt, and keep `--max-age` off on the remote side: the local cache already limits how often the command runs.

With a claude-usage that has `--no-stale` installed on the remote:

```tmux
set -g @claude-usage-source-command 'ssh -o BatchMode=yes -o ConnectTimeout=5 "$1" claude-usage --json --no-stale'
```

and a wrapper in your shell to connect with, here for `cssh HOST [ssh arguments]`:

```sh
cssh() {
    [ -n "$TMUX" ] && tmux set -p -t "$TMUX_PANE" @claude-usage-source "$1"
    ssh "$@"
    local rc=$?
    [ -n "$TMUX" ] && tmux set -pu -t "$TMUX_PANE" @claude-usage-source
    return $rc
}
```

`--no-stale` makes a failed fetch on the remote count as one here, so that the segment shows the trailing `?`. Without it the remote prints its cached data, which then looks fresh. An older claude-usage on the remote refuses the flag, and the segment gets no new data until it is updated.

The command runs in a non-login shell on the remote, so if `claude-usage` is not on that `PATH`, give its full path. For a remote with several Claude accounts, put the account in the value and pick it apart in a script, since tmux runs `%` in option values through strftime:

```sh
#!/bin/sh
# claude-usage-remote HOST[/CONFIG-DIR], with CONFIG-DIR relative to the remote home
host=${1%%/*}
dir=${1#"$host"}
exec ssh -o BatchMode=yes -o ConnectTimeout=5 "$host" claude-usage --json --no-stale ${dir:+--config-dir "${dir#/}"}
```

```tmux
set -g @claude-usage-source-command '~/bin/claude-usage-remote "$1"'
```

A wrapper killed before it unsets the option leaves the segment on until the pane closes; `tmux set -pu @claude-usage-source` clears it.

`@claude-usage-max-age` must be a duration like `5m` or `1h30m`, `@claude-usage-warn` and `-crit` must be numbers, `@claude-usage-scoped` must be `off`, `warn` or `always`, and parentheses in the binary path, colors, config directory and source command must be balanced. Otherwise the plugin shows a message when it loads and leaves the segment out. `warn` or `always` needs a `claude-usage` binary that supports `--scoped`. tmux does not expand `#(...)`, `#{...}` or short aliases like `#H` in `@claude-usage-match` and `@claude-usage-suffix`, but `#[...]` styles in the suffix apply. tmux still runs `%` sequences in option values through strftime, so avoid `%` in them. The segment only sets foreground colors, so it inherits the background of whatever segment it sits in, and text after it is drawn in the foreground of `status-right-style` (or `status-left-style`). To keep an inline color after the segment, repeat it after the placeholder, as in `#[fg=blue]#{claude_usage}#[fg=blue]%R`.

## Prompts and status bars

`claude-usage --line` prints the line the tmux segment shows, like `5h 27% 4h10m · wk 3%`, with ANSI colors unless `NO_COLOR` is set. It never waits for the API: it prints what the cache holds, or nothing before the first fetch, and when that is older than `--max-age`, or a limit in it has reset since, it starts one `claude-usage` in the background to refresh the cache for the next call. A trailing `?` means the data is out of date in that way, because a refresh is running or failed; run `claude-usage` to see why. It exits 0 even when there is nothing to show.

A [Starship](https://starship.rs) module, in `starship.toml`:

```toml
[custom.claude]
command = 'claude-usage --line'
when = true
format = '$output '
```

Bars that do not read ANSI colors, such as waybar, polybar and i3blocks, can run `NO_COLOR=1 claude-usage --line`.

The command given with `--source-command` to `--line` or `--statusline` runs in the cache directory, so a script needs an absolute path there.

### Claude Code status line

In `~/.claude/settings.json`:

```json
{
  "statusLine": {
    "type": "command",
    "command": "claude-usage --statusline"
  }
}
```

For Pro, Max and Ultra subscribers, Claude Code passes the session and weekly limits to the command once the session has had a response. `--statusline` shows those, which come from the session's latest API response, and only uses the cache for what they lack: per-model limits with `--scoped`, or both limits before the first response. The line fits `COLUMNS`, less the four columns Claude Code keeps, by dropping the reset times and then limits from the end. The command cannot see the `statusLine` `padding` setting, so with padding the line may be cut off. Claude Code runs the command on events such as a new message, so to keep the reset times counting down while the session is idle, add `"refreshInterval": 60`.

## Troubleshooting

**The tmux segment is empty.** The segment only shows while the active pane's command matches `@claude-usage-match`. With Claude Code running in the active pane, check what tmux sees with `tmux display -p '#{pane_current_command}'` (from another terminal, or as `display '#{pane_current_command}'` at the tmux command prompt). npm installs usually show `node`, so set `@claude-usage-match` to `^(claude|node)$`. If the command matches, run `claude-usage` in a terminal to see the error.

**Access token expired, or 401 Unauthorized.** The token is expired or was revoked. Start `claude` once so it refreshes the login; claude-usage never refreshes it itself, but during the backoff after a 401 or 403 it checks once a minute whether the token changed, and tries a new one right away. With `CLAUDE_CODE_OAUTH_TOKEN`, replace the token instead.

**403 Forbidden.** The token was refused for usage data. With `CLAUDE_CODE_OAUTH_TOKEN` this may mean that token cannot read usage at all; unset it to use Claude Code's own login.

**429 Too Many Requests.** The usage API is rate limiting you, and cached data is shown meanwhile. The message says when to retry if the API sent `Retry-After` or `--max-age` is nonzero (5m with `--tmux`). Every run, including a plain terminal run, waits for `Retry-After`, and runs with a nonzero `--max-age` also back off as described for the tmux plugin. Otherwise a plain terminal run calls the API every time.

**No plan limits reported.** The API answered but listed no limits for this login, so there is nothing to draw.

## Development

```sh
make test          # go test -race ./...
make test-plugin   # the tmux plugin against a private tmux server and a stub binary
make ci            # gofmt, go vet, golangci-lint, shellcheck and tests, as CI runs them,
                   # and test-plugin if tmux is installed
```

## License

MIT
