# Security Policy

## Supported Versions

Only the latest release on the `@v0` major tag is supported with security updates.

| Version | Supported |
| ------- | --------- |
| `@v0` (latest `v0.x`) | Yes |

## Reporting a Vulnerability

Please report security vulnerabilities privately via [GitHub Private Vulnerability Reporting](https://github.com/meseer/gaffer/security/advisories/new) rather than opening a public issue.

Include:
- A description of the issue and potential impact (for example: sandbox escape, token exposure, or unintended workflow execution).
- Minimal reproduction steps or a failing test case.

We will acknowledge reports within 72 hours and coordinate a fix and release before public disclosure.

## Security Model & Boundaries

- **Self-hosted runners are for private repositories only.** `gaffer runner add` refuses public repositories because an approved fork PR can edit `pull_request` workflows and run arbitrary commands under the runner's macOS user. Public repositories should run GitHub-hosted Claude reviews (`gaffer auth claude <owner/repo>`) on `ubuntu-latest`.
- **Untrusted PR code never sees secrets.** AI reviewer jobs run with `persist-credentials: false`, `contents: read`, and no repository secrets except the optional `CLAUDE_CODE_OAUTH_TOKEN`, which only signs in to Claude. Only trusted `Prepare` / `Verdict` / `Publish` / `Merge` jobs running code from `main` or pinned `@v0` hold write tokens.
- **Reviewer logins are shared by everything the runner user runs.** `gaffer auth agy|claude|codex` stores each login in a file with mode `0600`. Other macOS users cannot read them, but any job that runs as `ci` (including build scripts and their dependencies) can. Do not run builds you do not trust under that user.
- **Checkout confinement.** Local AI reviewer sessions (`agy_gate.py`, `claude_gate.py`) deny reads outside the checked-out repository and restrict shell commands to a strict read-only `git` flag allowlist.
- **Pinned third-party actions.** All third-party GitHub Actions in `meseer/gaffer` are pinned to full 40-character commit SHAs and updated via Dependabot with a cooldown window.
