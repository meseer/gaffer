# ADR-0007: Detached-worktree auto-PR scaffolding and zero-friction defaults

*Status: accepted — shipped in PR #16, #18, #19, #20 (`internal/cli/{enable,onboard,dependabot_gen}.go`).*

## Context

Early versions of `gaffer enable` and `gaffer onboard` wrote workflow and config files
directly into the user's working tree on `main`, enabled only `review` during `onboard`,
left Dependabot labels uncreated, and required 3+ separate commands and 2 separate PRs
to onboard a repo to `review`, `steward`, and `dependabot`.

Live onboarding of `meseer/fistful-api` and `meseer/gaffer` surfaced four concrete
friction points:
1. Branch-protected `main` cannot accept direct pushes, so writing files locally left a
   dirty working tree and manual branch/commit/PR work.
2. Fresh GitHub repositories do not have a `dependencies` label, causing Dependabot to
   post a missing-label warning on every PR.
3. `DetectWorkflowNames` picked up `workflow_dispatch`-only workflows (like `Invite`),
   and `GenerateDependabotYML` bundled `0.x` npm packages into `groups.npm` even though
   `merge.py` refuses to auto-merge `0.x` minor bumps (poisoning the weekly group PR).
4. Separate `onboard` + `enable` + `auth dependabot` runs caused duplicate prompts and
   prevented `gaffer[bot]` secrets from mirroring to Dependabot on the first pass.

## Decision

- **Detached temporary `git worktree` auto-PR by default (`--local` opt-out):**
  - When run in a real git repo with a GitHub `origin` remote and authenticated `gh`,
    `gaffer enable` and `gaffer onboard` fetch `origin/<default-branch>`, create a
    temporary detached `git worktree`, write only the generated files there, filter out
    `.gitignore`d paths (`git check-ignore --stdin -z`), reuse an existing open PR on
    `gaffer/enable-<modules>` if one already exists, push and open a single PR, and
    remove the temporary worktree—leaving the user's checkout and WIP completely clean.
- **Guided single-command `gaffer onboard`:**
  - Interactively selects `review`, `steward`, and `dependabot` (all default Yes; `--modules`,
    `--no-steward`, `--no-dependabot` for scripting), opens **one single PR**, skips
    already-healthy steps (public repos, already-online review runners, already-installed
    plugins, already-configured secrets), mirrors saved `gaffer[bot]` secrets to
    Dependabot immediately, and offers per-repo Dependabot merge App + Mac runner login
    setup inline (never launching browsers under `--yes`, and treating EOF/`/dev/null`
    as No).
- **Merge-ready Dependabot generation:**
  - `DetectWorkflowNames` parses the `on:` block (handling quoted `"on":`/`'on':` and
    column-0 lists) and includes only workflows triggered by `pull_request`,
    `pull_request_target`, or `push`.
  - `GenerateDependabotYML` auto-excludes `0.x` dependencies from `package.json` (and
    workspace child packages) via `exclude-patterns` on `groups.npm` and scopes
    `groups.actions` to `update-types: [minor, patch]`.
  - `ensureDependabotLabels` parses `labels:` from `.github/dependabot.yml` (inline and
    block lists, including same-indent lists) and creates any missing GitHub labels
    automatically, with `gaffer doctor` verifying them.

## Consequences

- Onboarding a fresh private repository to the complete `gaffer` suite (`review` +
  `steward` + `dependabot` + runner + bot identity) takes one `gaffer onboard` command
  and produces one merge-ready PR with zero dirty worktree.
- Repeating `gaffer enable` or `gaffer onboard` after a partial failure is idempotent and
  safe in both interactive terminals and unattended scripts.
