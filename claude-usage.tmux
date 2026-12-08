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
escape() {
    local v=$1
    echo "${v//#/##}"
}

binary() {
    local bin
    bin=$(option @claude-usage-bin "")
    if [[ -n "$bin" ]]; then
        echo "$bin"
        return
    fi
    bin="$CURRENT_DIR/bin/claude-usage"
    if [[ ! -x "$bin" ]] && command -v go >/dev/null; then
        (cd "$CURRENT_DIR" && go build -o bin/claude-usage .) >/dev/null 2>&1 || true
    fi
    if [[ -x "$bin" ]]; then
        echo "$bin"
    elif command -v claude-usage >/dev/null; then
        command -v claude-usage
    fi
}

main() {
    local bin match cmd segment opt value before
    bin=$(binary)
    if [[ -z "$bin" ]]; then
        tmux display-message "claude-usage: binary not found; run 'go build -o bin/claude-usage .' in $CURRENT_DIR"
        return
    fi

    match=$(option @claude-usage-match '^claude$')
    cmd="'$bin' --tmux"
    cmd+=" --max-age $(option @claude-usage-max-age 60s)"
    cmd+=" --warn $(option @claude-usage-warn 50) --crit $(option @claude-usage-crit 80)"
    cmd+=" --ok-color '$(escape "$(option @claude-usage-ok-color green)")'"
    cmd+=" --warn-color '$(escape "$(option @claude-usage-warn-color yellow)")'"
    cmd+=" --crit-color '$(escape "$(option @claude-usage-crit-color red)")'"
    cmd+=" --dim-color '$(escape "$(option @claude-usage-dim-color colour244)")'"

    segment="#{?#{m/r:$match,#{pane_current_command}},#($cmd)$(option @claude-usage-suffix ' '),}"

    before=$(option @claude-usage-insert-before "")
    value=$(tmux show-option -gqv status-right)
    if [[ -n "$before" && "$value" != *"$PLACEHOLDER"* && "$value" != *"$cmd"* && "$value" == *"$before"* ]]; then
        tmux set-option -g status-right "${value/"$before"/"$PLACEHOLDER$before"}"
    fi

    for opt in status-left status-right; do
        value=$(tmux show-option -gqv "$opt")
        if [[ "$value" == *"$PLACEHOLDER"* ]]; then
            tmux set-option -g "$opt" "${value//"$PLACEHOLDER"/"$segment"}"
        fi
    done
}

main
