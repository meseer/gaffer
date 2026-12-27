# ADR-0002: Strict read-only AI boundary and macOS LaunchDaemon runner isolation

*Status: accepted — shipped in PR #1, #6, #9, #11 (`agy_gate.py`, `claude_gate.py`, `internal/macos/`).*

## Context

Running AI coding models (Antigravity, Claude, Codex) automatically against pull requests
creates two serious threat vectors:

1. **Prompt injection via PR code.** A PR can edit `.github/review/*`, `.claude/`,
   `AGENTS.md`, or source files to trick the reviewer into approving itself, running
   write/network commands, or exfiltrating `GITHUB_TOKEN` / App private keys.
2. **Fork PR execution on self-hosted runners.** On a public repository, GitHub's
   "Require approval for outside collaborators" does not make a self-hosted runner safe:
   a single approved fork PR can modify `.github/workflows/*` and execute arbitrary code
   as the runner user (`ci`), reading every token and private repo runner on that Mac.
   `ACTIONS_RUNNER_HOOK_JOB_STARTED` does not prevent this either because `if: always()`
   steps can still execute or the workflow can bypass hooks.
3. **macOS headless service quirks.** Under macOS, GitHub's `./svc.sh` installs a
   `LaunchAgent` under `~/Library/LaunchAgents`, which fails to start for a headless
   `ci` user with no GUI login session and does not survive reboots. Also, `./config.sh`
   overwrites `.path` with the invoking shell's `PATH`, stripping `/opt/homebrew/bin`.

## Decision

- **Split every workflow into trusted non-AI jobs and isolated read-only AI jobs:**
  - `Prepare` / `Gather` check out rules, prompts, schemas, and `.github/gaffer.yml`
    strictly from `default_branch` (`main`), never PR head.
  - AI jobs (`antigravity`, `claude`, `codex`, `fallback_*`) run with `contents: read`,
    `persist-credentials: false`, zero GitHub App keys, and zero write tokens. Self-hosted
    AI jobs run only when `same_repo == 'true'`.
  - Local `agy` and `claude` jobs strip `.claude/` from the PR checkout and enforce
    external `PreToolUse` gates (`agy_gate.py`, `claude_gate.py`) written outside the
    workspace that block path traversal, symlinks outside the checkout, writes, shell
    metacharacters, and `git * --output*` / `--no-index`.
  - Codex reviews a clean `git archive HEAD` snapshot in a temp directory with
    `network.enabled=false`.
  - Only `Verdict` / `Publish` hold write permissions and post to GitHub or Linear.
- **Unconditionally refuse self-hosted runners on public repos:** `gaffer runner add`
  rejects public repositories with no override flag; public repos (including
  `meseer/gaffer` itself) review on GitHub-hosted `ubuntu-latest` instead.
- **Root-owned `LaunchDaemon`s under `ci`:** `gaffer runner add` installs
  `/Library/LaunchDaemons/gaffer.runner.<repo>.plist` (`UserName=ci`, `HOME=/Users/ci`,
  `ACTIONS_RUNNER_SVC=1`), runs `./config.sh` **before** copying `.path`/`.env` and
  `bin/runsvc.sh`, and installs a daily 04:30 disk prune daemon (`gaffer.prune`).

## Consequences

- Compromising a PR checkout cannot forge a `review` commit status, leak App keys, or
  soften review rules.
- Headless Mac runners survive reboots, find Homebrew tools under `launchd`, and avoid
  filling disk with runner caches.
- Private repos get fast, zero-minute-cost local multi-provider reviews; public repos
  stay isolated on GitHub-hosted runners.
