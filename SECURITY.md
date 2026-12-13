# Security Policy

## Scope

claude-usage reads your Claude Code OAuth access token (from `CLAUDE_CODE_OAUTH_TOKEN`, the `.credentials.json` file in your Claude config directory, or the macOS Keychain), sends it to the Anthropic usage API, and caches the response in your user cache directory. A security issue is a flaw that could expose that token or harm the machine it runs on. Examples:

- The token leaking into output, logs, the cache file, error messages, or any host other than the Anthropic API.
- The cache file being created with permissions that let other local users read it, or being written somewhere unintended.
- Another local user being able to plant, replace or redirect the cache, lock or failure files, for example through a symlink.
- The tmux plugin running unintended commands, for example through crafted option values or API response content.
- Dependency or Go standard library vulnerabilities that are reachable through claude-usage's code paths.

Not in scope: bugs in Claude Code or the Anthropic API themselves. Report those to Anthropic.

## Reporting a vulnerability

**Do not open a public GitHub issue for security vulnerabilities.**

Report privately through [GitHub Security Advisories](https://github.com/SREsAreHumanToo/claude-usage/security/advisories/new), or use the "Report a vulnerability" button on the repository's Security tab. The advisory is visible only to you and the maintainers.

Include:

1. A description of the vulnerability and its impact.
2. Steps to reproduce or a proof of concept.
3. The version or commit hash you tested against.

## Response timeline

- **Acknowledgment:** within 72 hours of receipt.
- **Initial assessment:** within 7 days.
- **Fix release:** we aim to release a patch within 30 days of confirming a vulnerability, and will keep you informed of progress.
- **Disclosure:** coordinated with you; we ask for a 90-day window from the date of the report.

## Credit

We are happy to credit reporters in release notes and the advisory unless you prefer to remain anonymous.
