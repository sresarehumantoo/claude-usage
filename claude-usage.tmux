#!/usr/bin/env bash
# Replaces #{claude_usage} in status-left/status-right with Claude subscription
# usage, shown only while the active pane is running Claude Code.
set -euo pipefail

CURRENT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PLACEHOLDER='#{claude_usage}'

option() {
    local v
    v=$(tmux show-option -gqv "$1")
    echo "${v:-$2}"
}

# Text that lands inside a #() job is format-expanded by tmux, so hex colors
# like #a6e3a1 need their # doubled.
escape_job() {
    local v=$1
    echo "${v//#/##}"
}

# Commas and closing braces end a #{?...} branch early unless escaped.
escape_cond() {
    local v=$1
    v=${v//,/#,}
    echo "${v//\}/#\}}"
}

# Replaces the first $2 in $1 with $3. Bash 3.2 (macOS) keeps the quotes in
# "${v/"$a"/"$b"}" literally and bash 5.2 expands & in an unquoted
# replacement, so split and join instead.
replace_first() {
    local pre=${1%%"$2"*} post=${1#*"$2"}
    echo "$pre$3$post"
}

binary() {
    local bin src
    bin=$(option @claude-usage-bin "")
    if [[ -n "$bin" ]]; then
        echo "$bin"
        return
    fi
    bin="$CURRENT_DIR/bin/claude-usage"
    if command -v go >/dev/null && [[ -w "$CURRENT_DIR" ]]; then
        for src in "$CURRENT_DIR"/go.mod "$CURRENT_DIR"/*.go "$CURRENT_DIR"/internal/*/*.go; do
            if [[ ! -x "$bin" || "$src" -nt "$bin" ]]; then
                (cd "$CURRENT_DIR" && go build -o bin/claude-usage .) >/dev/null 2>&1 || true
                break
            fi
        done
    fi
    if [[ -x "$bin" ]]; then
        echo "$bin"
    elif command -v claude-usage >/dev/null; then
        command -v claude-usage
    fi
}

# "tmux master" has no version number and is assumed to be new enough.
tmux_too_old() {
    local re='([0-9]+)\.([0-9]+)'
    [[ "$(tmux -V)" =~ $re ]] || return 1
    ((BASH_REMATCH[1] < 3 || (BASH_REMATCH[1] == 3 && BASH_REMATCH[2] < 1)))
}

main() {
    local bin match cmd scoped segment opt value new before config_dir
    if tmux_too_old; then
        tmux display-message "claude-usage: needs tmux 3.1 or newer"
        return
    fi
    bin=$(binary)
    if [[ -z "$bin" ]]; then
        tmux display-message "claude-usage: binary not found; run 'make install' in the plugin dir or set @claude-usage-bin"
        return
    fi

    match=$(escape_cond "$(option @claude-usage-match '^claude$')")
    cmd="'$(escape_job "$bin")' --tmux"
    cmd+=" --max-age $(option @claude-usage-max-age 5m)"
    cmd+=" --warn $(option @claude-usage-warn 50) --crit $(option @claude-usage-crit 80)"
    cmd+=" --ok-color '$(escape_job "$(option @claude-usage-ok-color green)")'"
    cmd+=" --warn-color '$(escape_job "$(option @claude-usage-warn-color yellow)")'"
    cmd+=" --crit-color '$(escape_job "$(option @claude-usage-crit-color red)")'"
    cmd+=" --dim-color '$(escape_job "$(option @claude-usage-dim-color colour244)")'"
    scoped=$(option @claude-usage-scoped off)
    case "$scoped" in
        off) ;;
        warn | always) cmd+=" --scoped $scoped" ;;
        *)
            tmux display-message "claude-usage: @claude-usage-scoped must be off, warn or always"
            return
            ;;
    esac
    config_dir=$(option @claude-usage-config-dir "")
    if [[ -n "$config_dir" ]]; then
        cmd+=" --config-dir '$(escape_job "$config_dir")'"
    fi

    segment="#{?#{m/r:$match,#{pane_current_command}},#($(escape_cond "$cmd"))$(escape_cond "$(option @claude-usage-suffix ' ')"),}"

    before=$(option @claude-usage-insert-before "")
    value=$(tmux show-option -gqv status-right)
    if [[ -n "$before" && "$value" != *"$PLACEHOLDER"* && "$value" != *"--tmux --max-age"* && "$value" == *"$before"* ]]; then
        tmux set-option -g status-right "$(replace_first "$value" "$before" "$PLACEHOLDER$before")"
    fi

    for opt in status-left status-right; do
        value=$(tmux show-option -gqv "$opt")
        new=$value
        while [[ "$new" == *"$PLACEHOLDER"* ]]; do
            new=$(replace_first "$new" "$PLACEHOLDER" "$segment")
        done
        if [[ "$new" != "$value" ]]; then
            tmux set-option -g "$opt" "$new"
        fi
    done
}

main
