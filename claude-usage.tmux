#!/usr/bin/env bash
# Replaces #{claude_usage} in status-left/status-right with Claude subscription
# usage, shown only while the active pane is running Claude Code.
set -euo pipefail

CURRENT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PLACEHOLDER='#{claude_usage}'

option() {
    local v
    v=$(tmux show-option -gqv "$1")
    printf '%s\n' "${v:-$2}"
}

# Replaces every $2 in $1 with $3. Bash 3.2 (macOS) keeps the quotes in
# "${v//"$a"/"$b"}" literally and handles backslashes in the replacement
# differently, and bash 5.2 expands & in an unquoted replacement, so split and
# join instead.
replace_all() {
    local s=$1 out=
    while [[ "$s" == *"$2"* ]]; do
        out+=${s%%"$2"*}$3
        s=${s#*"$2"}
    done
    printf '%s\n' "$out$s"
}

# Replaces the first $2 in $1 with $3.
replace_first() {
    local pre=${1%%"$2"*} post=${1#*"$2"}
    printf '%s\n' "$pre$3$post"
}

# Quotes $1 as one word for the shell that runs the #() job. tmux
# format-expands the job command first, so # is doubled, and #[ is split
# because newer tmux versions leave ##[ as it is.
job_arg() {
    local v
    v=$(replace_all "$1" "'" "'\\''")
    v=$(replace_all "'$v'" '#[' "#''[")
    replace_all "$v" '#' '##'
}

# Commas and closing braces end a #{?...} branch early unless escaped.
escape_cond() {
    local v
    v=$(replace_all "$1" , '#,')
    replace_all "$v" '}' '#}'
}

# Keeps #() and #{} literal in text that tmux format-expands, but not #[]
# styles.
escape_text() {
    local v
    v=$(replace_all "$1" '#' '##')
    escape_cond "$(replace_all "$v" '##[' '#[')"
}

# tmux ends a #() job at the first ) that closes its (, quoted or not.
balanced() {
    local p=${1//[!()]/}
    while [[ "$p" == *'()'* ]]; do
        p=$(replace_all "$p" '()' '')
    done
    [[ -z "$p" ]]
}

binary() {
    local bin src out
    bin=$(option @claude-usage-bin "")
    if [[ -n "$bin" ]]; then
        printf '%s\n' "$bin"
        return
    fi
    bin="$CURRENT_DIR/bin/claude-usage"
    if command -v go >/dev/null && [[ -w "$CURRENT_DIR" ]]; then
        for src in "$CURRENT_DIR"/go.mod "$CURRENT_DIR"/*.go "$CURRENT_DIR"/internal/*/*.go; do
            if [[ ! -x "$bin" || "$src" -nt "$bin" ]]; then
                if ! out=$(cd "$CURRENT_DIR" && go build -o bin/claude-usage . 2>&1); then
                    out=$(printf '%s\n' "$out" | tail -n 1)
                    tmux display-message "claude-usage: go build failed: $(replace_all "$out" '#' '##')"
                fi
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

main() {
    local bin match cmd scoped segment opt value new before config_dir source_cmd show pane='' max_age warn crit
    local duration='^(0|([0-9]+(\.[0-9]+)?(ns|us|ms|s|m|h))+)$' number='^[0-9]+(\.[0-9]+)?$'
    bin=$(binary)
    if [[ -z "$bin" ]]; then
        tmux display-message "claude-usage: binary not found; run 'make install' in the plugin dir or set @claude-usage-bin"
        return
    fi

    max_age=$(option @claude-usage-max-age 5m)
    if ! [[ "$max_age" =~ $duration ]]; then
        tmux display-message "claude-usage: @claude-usage-max-age must be a duration like 5m or 1h30m"
        return
    fi
    warn=$(option @claude-usage-warn 50)
    crit=$(option @claude-usage-crit 80)
    if ! [[ "$warn" =~ $number && "$crit" =~ $number ]]; then
        tmux display-message "claude-usage: @claude-usage-warn and @claude-usage-crit must be numbers"
        return
    fi

    match=$(escape_text "$(option @claude-usage-match '^claude$')")
    cmd="$(job_arg "$bin") --tmux --max-age $max_age --warn $warn --crit $crit"
    cmd+=" --ok-color $(job_arg "$(option @claude-usage-ok-color green)")"
    cmd+=" --warn-color $(job_arg "$(option @claude-usage-warn-color yellow)")"
    cmd+=" --crit-color $(job_arg "$(option @claude-usage-crit-color red)")"
    cmd+=" --dim-color $(job_arg "$(option @claude-usage-dim-color colour244)")"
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
        cmd+=" --config-dir $(job_arg "$config_dir")"
    fi
    source_cmd=$(option @claude-usage-source-command "")
    if [[ -n "$source_cmd" ]]; then
        cmd+=" --source-command $(job_arg "$source_cmd")"
    fi
    if ! balanced "$cmd"; then
        tmux display-message "claude-usage: parentheses in the binary path, colors, config dir and source command must be balanced"
        return
    fi

    show="#{m/r:$match,#{pane_current_command}}"
    if [[ -n "$source_cmd" ]]; then
        # Added after escaping, which would break its closing brace.
        pane=' --pane #{pane_id}'
        show="#{?#{@claude-usage-source},1,$show}"
    fi
    segment="#{?$show,#($(escape_cond "$cmd")$pane)$(escape_text "$(option @claude-usage-suffix ' ')"),}"

    before=$(option @claude-usage-insert-before "")
    value=$(tmux show-option -gqv status-right)
    if [[ -n "$before" && "$value" != *"$PLACEHOLDER"* && "$value" != *"--tmux --max-age"* && "$value" == *"$before"* ]]; then
        tmux set-option -g status-right "$(replace_first "$value" "$before" "$PLACEHOLDER$before")"
    fi

    for opt in status-left status-right; do
        value=$(tmux show-option -gqv "$opt")
        new=$(replace_all "$value" "$PLACEHOLDER" "$segment")
        if [[ "$new" != "$value" ]]; then
            tmux set-option -g "$opt" "$new"
        fi
    done
}

main
