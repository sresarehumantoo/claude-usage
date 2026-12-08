# claude-usage

Shows your Claude subscription usage (the 5-hour session limit, the weekly limit and any per-model weekly limits) in the terminal, and in the tmux status bar while the active pane is running Claude Code.

It reads the OAuth login Claude Code stores in `~/.claude/.credentials.json` (or `$CLAUDE_CONFIG_DIR`, or `$CLAUDE_CODE_OAUTH_TOKEN`) and queries the same usage endpoint as `/usage`. It never refreshes the token itself: if it has expired, starting `claude` refreshes it.

## CLI

```sh
make install   # builds and installs to ~/.local/bin; PREFIX=/usr/local to change
claude-usage
```

`make uninstall` removes it again.

```
Session (5h)  ████████░░░░░░░░░░░░░░░░░░░░░░  27.1%  resets in 4h11m (17:10)
Weekly        █░░░░░░░░░░░░░░░░░░░░░░░░░░░░░   3.6%  resets in 6d23h (Tue 15 Dec 12:00)
Weekly Fable  ░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░   0.0%  resets in 6d23h (Tue 15 Dec 12:00)
Extra usage   off
```

Flags: `--json` prints the raw response, `--tmux` prints the status-bar line, `--max-age 60s` reuses a cached response (kept in `~/.cache/claude-usage/`), `--warn`/`--crit` set the color thresholds in percent. See `--help`.

## tmux plugin

With TPM, add the plugin, then put `#{claude_usage}` where you want it in `status-right` (or `status-left`). The placeholder must be set before TPM runs.

```tmux
set -g status-right '#{claude_usage}%R'
set -g @plugin '<path-or-repo>/claude-usage'
```

Without TPM: `run-shell ~/projects/claude-usage/claude-usage.tmux` after setting `status-right`.

The plugin builds `bin/claude-usage` on first load if Go is installed. The segment shows only the session and weekly limits, like `5h 27% 4h10m · wk 4%`, and it refreshes every `status-interval`; the API is called at most once per `@claude-usage-max-age`. A trailing `?` means the last fetch failed and cached data is shown.

| Option | Default | |
| --- | --- | --- |
| `@claude-usage-match` | `^claude$` | regex on `pane_current_command` that enables the segment (use `^(claude\|node)$` for npm installs) |
| `@claude-usage-max-age` | `60s` | cache lifetime |
| `@claude-usage-warn` / `-crit` | `50` / `80` | thresholds in percent |
| `@claude-usage-ok-color` / `-warn-color` / `-crit-color` | `green` / `yellow` / `red` | percent colors |
| `@claude-usage-dim-color` | `colour244` | labels and reset time |
| `@claude-usage-suffix` | a space | text after the segment |
| `@claude-usage-insert-before` | | instead of the placeholder, insert the segment before the first occurrence of this text in `status-right` |
| `@claude-usage-bin` | | use this binary instead of building one |

The segment only sets foreground colors, so it inherits the background of whatever segment it sits in.
