#!/usr/bin/env bash
# Loads claude-usage.tmux into a private tmux server with a stub claude-usage
# and checks the status line and the job's arguments, including option values
# that try to run commands. The plugin runs under the bash running this script.
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
real_tmux=$(command -v tmux)
tmp=$(mktemp -d /tmp/claude-usage-test.XXXXXX)
server=claude-usage-test-$$
plugin="$tmp/plugin dir's"
failures=0
name=

export TMUX_TMPDIR=$tmp CU_TEST_DIR=$tmp CU_TEST_TMUX=$real_tmux CU_TEST_SERVER=$server
unset TMUX

cleanup() {
    "$real_tmux" -L "$server-outer" kill-server 2>/dev/null || true
    "$real_tmux" -L "$server" kill-server 2>/dev/null || true
    rm -rf "$tmp"
}
trap cleanup EXIT

t() {
    "$real_tmux" -L "$server" "$@"
}

fail() {
    printf 'FAIL %s: %s\n' "$name" "$*" >&2
    failures=$((failures + 1))
}

mkdir -p "$tmp/stubs" "$plugin/bin"

# The plugin's tmux: records messages instead of showing them, and talks to
# the private server.
cat >"$tmp/stubs/tmux" <<'EOF'
#!/bin/sh
if [ "$1" = display-message ]; then
    printf '%s\n' "$2" >>"$CU_TEST_DIR/messages"
    exit 0
fi
exec "$CU_TEST_TMUX" -L "$CU_TEST_SERVER" "$@"
EOF

# Builds the stub binary with CU_TEST_GO_WORKS set, and fails otherwise.
cat >"$tmp/stubs/go" <<'EOF'
#!/bin/sh
if [ -n "$CU_TEST_GO_WORKS" ] && [ "$1 $2" = 'build -o' ]; then
    exec cp "$CU_TEST_DIR/stub" "$3"
fi
echo "go: downloading golang.org/x/term v0.30.0" >&2
echo "go: golang.org/x/term@v0.30.0: dial tcp: lookup proxy.golang.org: no such host #(touch $CU_TEST_DIR/pwned-go)" >&2
exit 1
EOF

cat >"$tmp/stub" <<'EOF'
#!/bin/sh
for a in "$0" "$@"; do printf '[%s]' "$a"; done >>"$CU_TEST_DIR/argv"
echo >>"$CU_TEST_DIR/argv"
printf SEG
EOF
chmod +x "$tmp/stubs/tmux" "$tmp/stubs/go" "$tmp/stub"
# On PATH in every case, so that the plugin never falls back to a real one.
cp "$tmp/stub" "$tmp/stubs/claude-usage"

# Copies the plugin and the stub binary into $1.
install_plugin() {
    mkdir -p "$1/bin"
    cp "$root/claude-usage.tmux" "$1/"
    cp "$tmp/stub" "$1/bin/claude-usage"
}

load() {
    PATH="$tmp/stubs:$PATH" "$BASH" "${1:-$plugin}/claude-usage.tmux" || fail "plugin exited with $?"
}

status_line() {
    "$real_tmux" -L "$server-outer" capture-pane -p | tail -n 1 | sed 's/^ *//'
}

# Waits for the attached client's status line to read $1.
expect_status() {
    local got i=0
    while got=$(status_line) && [[ "$got" != "$1" ]] && ((i++ < 50)); do
        sleep 0.1
    done
    [[ "$got" == "$1" ]] || fail "status line: want [$1], got [$got]"
}

# Waits for the stub to be run with the arguments $1, written as [arg]...
expect_argv() {
    local i=0
    while ! grep -qxF -- "$1" "$tmp/argv" && ((i++ < 50)); do
        sleep 0.1
    done
    grep -qxF -- "$1" "$tmp/argv" || fail "job arguments: want $1, got $(sort -u "$tmp/argv")"
}

expect_no_job() {
    sleep 1.5
    [[ ! -s "$tmp/argv" ]] || fail "job ran: $(sort -u "$tmp/argv")"
}

expect_messages() {
    local got
    got=$(cat "$tmp/messages")
    [[ "$got" == "$1" ]] || fail "messages: want [$1], got [$got]"
}

# Expects the plugin to have left status-right alone after showing message $1.
expect_rejected() {
    expect_messages "$1"
    [[ "$(t show-option -gv status-right)" == '#{claude_usage}END' ]] || fail "status-right changed: $(t show-option -gv status-right)"
    expect_status END
    expect_no_job
}

start() {
    name=$1
    t set-option -g status-left ''
    t set-option -g status-right END
    expect_status END
    sleep 0.2
    local o
    for o in bin match max-age warn crit ok-color warn-color crit-color dim-color scoped suffix insert-before config-dir source-command; do
        t set-option -gqu "@claude-usage-$o"
    done
    t set-option -pqu @claude-usage-source
    t set-option -g @claude-usage-match '^sleep$'
    t set-option -g status-right '#{claude_usage}END'
    : >"$tmp/argv"
    : >"$tmp/messages"
}

install_plugin "$plugin"
t -f /dev/null new-session -d -x 250 -y 5 'exec sleep 86400' \; \
    set-option -g status-interval 1 \; set-option -g status-left '' \; \
    set-option -g status-right-length 250 \; set-option -g window-status-format '' \; \
    set-option -g window-status-current-format ''
"$real_tmux" -L "$server-outer" -f /dev/null start-server \; \
    set-option -g default-terminal screen \; set-option -g status off \; \
    new-session -d -x 250 -y 5 "env -u TMUX '$real_tmux' -L '$server' attach"
i=0
while [[ -z "$(t list-clients)" ]] && ((i++ < 50)); do
    sleep 0.1
done

defaults="[--tmux][--max-age][5m][--warn][50][--crit][80][--ok-color][green][--warn-color][yellow][--crit-color][red][--dim-color][colour244]"

start "defaults, from a plugin path with ' and spaces"
t set-option -g status-right '#{claude_usage}#{claude_usage}END'
load
expect_argv "[$plugin/bin/claude-usage]$defaults"
expect_status 'SEG SEG END'
expect_messages ''

start 'hostile values'
config="$tmp/it's a dir, } #{pane_id} #(touch $tmp/pwned-1) #[fg=red] \`touch $tmp/pwned-2\`"
t set-option -g @claude-usage-match "^(sleep|it's|a,b|x{1}|#(touch $tmp/pwned-3)|\$(touch $tmp/pwned-4))\$"
t set-option -g @claude-usage-max-age 1h30m
t set-option -g @claude-usage-warn 50.5
t set-option -g @claude-usage-crit 90
t set-option -g @claude-usage-ok-color "it's"
t set-option -g @claude-usage-warn-color "a;touch $tmp/pwned-5"
t set-option -g @claude-usage-crit-color "\$(touch $tmp/pwned-6)"
t set-option -g @claude-usage-dim-color '#a6e3a1'
t set-option -g @claude-usage-scoped warn
t set-option -g @claude-usage-config-dir "$config"
t set-option -g @claude-usage-suffix " #(touch $tmp/pwned-7) #{pane_id} a,b} it's \$(touch $tmp/pwned-8) #[fg=red]|"
load
expect_argv "[$plugin/bin/claude-usage][--tmux][--max-age][1h30m][--warn][50.5][--crit][90][--ok-color][it's][--warn-color][a;touch $tmp/pwned-5][--crit-color][\$(touch $tmp/pwned-6)][--dim-color][#a6e3a1][--scoped][warn][--config-dir][$config]"
expect_status "SEG #(touch $tmp/pwned-7) #{pane_id} a,b} it's \$(touch $tmp/pwned-8) |END"
expect_messages ''

start '@claude-usage-bin with quotes, spaces, # and braces'
bin="$tmp/bin dir/it's #1, {x}"
mkdir -p "$bin"
cp "$tmp/stub" "$bin/claude-usage"
t set-option -g @claude-usage-bin "$bin/claude-usage"
load
expect_argv "[$bin/claude-usage]$defaults"
expect_status 'SEG END'

start 'status-left'
t set-option -g status-left '#{claude_usage}L'
t set-option -g status-right ''
load
expect_argv "[$plugin/bin/claude-usage]$defaults"
expect_status 'SEG L'

start 'match that does not match'
t set-option -g @claude-usage-match "^(it's|a,b|x{1}|#(touch $tmp/pwned-9))\$"
load
expect_status END
expect_no_job

start 'insert before'
t set-option -g status-right 'L R'
t set-option -g @claude-usage-insert-before ' R'
load
expect_argv "[$plugin/bin/claude-usage]$defaults"
expect_status 'LSEG  R'
first=$(t show-option -gv status-right)
load
[[ "$(t show-option -gv status-right)" == "$first" ]] || fail "inserted twice: $(t show-option -gv status-right)"

start 'max-age with a command'
t set-option -g @claude-usage-max-age "5m \$(touch $tmp/pwned-10)"
load
expect_rejected 'claude-usage: @claude-usage-max-age must be a duration like 5m or 1h30m'

start 'warn with a semicolon'
t set-option -g @claude-usage-warn "50;touch $tmp/pwned-11"
load
expect_rejected 'claude-usage: @claude-usage-warn and @claude-usage-crit must be numbers'

start 'crit with a command'
t set-option -g @claude-usage-crit "80 \$(touch $tmp/pwned-12)"
load
expect_rejected 'claude-usage: @claude-usage-warn and @claude-usage-crit must be numbers'

start 'invalid scoped'
t set-option -g @claude-usage-scoped sometimes
load
expect_rejected 'claude-usage: @claude-usage-scoped must be off, warn or always'

start 'unbalanced parenthesis'
t set-option -g @claude-usage-config-dir "$tmp/a) #(touch $tmp/pwned-13)"
load
expect_rejected 'claude-usage: parentheses in the binary path, colors, config dir and source command must be balanced'

start 'source command with an unbalanced parenthesis'
t set-option -g @claude-usage-source-command "ssh \"\$1\" claude-usage --json) #(touch $tmp/pwned-14)"
load
expect_rejected 'claude-usage: parentheses in the binary path, colors, config dir and source command must be balanced'

start 'source command, pane option unset'
source_cmd="ssh -o BatchMode=yes \"\$1\" 'claude-usage --json' # it's, } #{pane_id} #(touch $tmp/pwned-15) \`touch $tmp/pwned-16\`"
t set-option -g @claude-usage-source-command "$source_cmd"
pane_id=$(t display-message -p '#{pane_id}')
load
expect_argv "[$plugin/bin/claude-usage]${defaults}[--source-command][$source_cmd][--pane][$pane_id]"
expect_status 'SEG END'

start 'source command, pane option set while the command does not match'
t set-option -g @claude-usage-source-command "$source_cmd"
t set-option -g @claude-usage-match '^claude$'
load
expect_status END
expect_no_job
t set-option -p @claude-usage-source "x;\$(touch $tmp/pwned-17) #(touch $tmp/pwned-18)"
expect_argv "[$plugin/bin/claude-usage]${defaults}[--source-command][$source_cmd][--pane][$pane_id]"
expect_status 'SEG END'
t set-option -pu @claude-usage-source
expect_status END
sleep 0.2
: >"$tmp/argv"
expect_no_job

start 'failed rebuild'
install_plugin "$tmp/build"
touch -t 202001010000 "$tmp/build/bin/claude-usage"
touch "$tmp/build/go.mod"
load "$tmp/build"
expect_messages "claude-usage: go build failed: go: golang.org/x/term@v0.30.0: dial tcp: lookup proxy.golang.org: no such host ##(touch $tmp/pwned-go)"
expect_argv "[$tmp/build/bin/claude-usage]$defaults"
expect_status 'SEG END'

start 'rebuild after a change under internal'
install_plugin "$tmp/rebuild"
: >"$tmp/rebuild/bin/claude-usage"
touch -t 202001010000 "$tmp/rebuild/bin/claude-usage"
mkdir -p "$tmp/rebuild/internal/usage"
touch "$tmp/rebuild/internal/usage/usage.go"
CU_TEST_GO_WORKS=1 load "$tmp/rebuild"
expect_messages ''
expect_argv "[$tmp/rebuild/bin/claude-usage]$defaults"
expect_status 'SEG END'

start 'binary from PATH'
install_plugin "$tmp/no-binary"
rm "$tmp/no-binary/bin/claude-usage"
load "$tmp/no-binary"
expect_argv "[$tmp/stubs/claude-usage]$defaults"
expect_status 'SEG END'

name='injected commands'
pwned=$(cd "$tmp" && find . -name 'pwned-*')
[[ -z "$pwned" ]] || fail "ran: $pwned"

if ((failures)); then
    echo "$failures failed" >&2
    exit 1
fi
echo "plugin tests passed (bash $BASH_VERSION, $("$real_tmux" -V))"
