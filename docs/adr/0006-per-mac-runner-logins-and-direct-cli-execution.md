# ADR-0006: Per-Mac runner logins and direct CLI execution for all providers

*Status: accepted — shipped in PR #9, #21 (`v0.6.0`, `internal/macos/logins.go`, `actions/{review,steward}-claude/`).*

## Context

Originally, Antigravity (`agy`) and Codex ran directly on self-hosted Mac runners using
local logins under the `ci` user, while Claude always ran through
`anthropics/claude-code-action` and required a per-repository `CLAUDE_CODE_OAUTH_TOKEN`
GitHub secret.

That split created avoidable friction and inconsistency:
1. Every new private repository required copying/rotating `CLAUDE_CODE_OAUTH_TOKEN` into
   Actions secrets (and mirroring it to Dependabot secrets) even though the self-hosted
   Mac runner already ran every other provider locally.
2. Setting up logins for `agy`, `claude`, and `codex` under the headless `ci` user had
   three different manual procedures.
3. Relying on checking a single hardcoded credential file path broke when CLI versions
   changed file names (for example, `agy 1.6.4` writing `antigravity-oauth-token-unified`).

## Decision

- **Unified per-Mac login management (`gaffer auth agy|claude|codex`):**
  - Log each provider in **once per Mac** under the runner user (`ci`), storing credentials
    in `0600` files owned by `ci` (`~ci/.gemini/antigravity-cli/`,
    `~ci/.config/gaffer/claude-oauth-token`, `~ci/.codex/auth.json`). Every private repo
    runner on that Mac shares the login with zero per-repo secrets.
  - Verify `agy` and `codex` logins by asking the CLI (`agy login --status`,
    `codex login status`) rather than trusting a single filename, and recognize both
    legacy and unified `agy` token files in `gaffer doctor`.
- **Direct `claude -p` on self-hosted runners, `claude-code-action` on hosted runners:**
  - On self-hosted, same-repo runs where `claude` is installed, `actions/review-claude`
    and `actions/steward-claude` invoke `claude -p` directly using the local token file
    first (falling back to `CLAUDE_CODE_OAUTH_TOKEN` secret if present), locked down with
    `claude_gate.py`, `.claude/` stripped, and `--permission-mode dontAsk --setting-sources user --strict-mcp-config --disable-slash-commands --no-session-persistence`.
  - On GitHub-hosted runners (public repos, or self-hosted runners without `claude`),
    Claude runs via `anthropics/claude-code-action` with `CLAUDE_CODE_OAUTH_TOKEN`
    configured via `gaffer auth claude <owner/repo>`.

## Consequences

- Private repos on a Mac runner need **zero** provider secrets (`CLAUDE_CODE_OAUTH_TOKEN`
  is only needed for public repos or GitHub-hosted fallback).
- All three providers share one consistent setup (`gaffer auth agy|claude|codex`),
  one doctor check, and one read-only security model.
- Because every job running as `ci` can read `~ci`'s login files, keeping public repos
  and untrusted forks off self-hosted runners (ADR-0002) remains mandatory.
