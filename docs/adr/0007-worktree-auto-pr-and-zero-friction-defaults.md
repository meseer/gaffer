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
  - *(Amended in PR #26:)* Applies sensible defaults automatically with zero prompts —
    enabling `review`, `steward`, and `dependabot` (`--modules`, `--no-steward`,
    `--no-dependabot` to customize), adopting existing `meseer/gaffer` workflows under
    any filename (opening no PR when nothing needs writing), auto-installing missing TUI
    status plugins (silently preserving legacy Claude plugins), and auto-applying a saved
    `gaffer[bot]` App from Keychain (mirroring to Dependabot secrets). Prompts (with
    single-keypress TTY input) **only** for genuine decisions, `sudo`, or browser auth —
    including `[R] Replace / [k] Keep / [c] Compare with AI` when a dedicated custom
    Dependabot auto-merge workflow already exists (while keeping multi-job CI workflows
    intact). Never launches browsers or deletes custom workflows under `--yes`, and
    treats EOF/`/dev/null` as No.
  - *(Amended:)* Replacing a custom workflow also updates the repository's references to it.
    `meseer/monarch-uploader#369` was red on arrival because a guard test named the deleted
    file. Only this repository's own `workflows/<file>` paths and URLs are rewritten, in tracked
    text files. Bare file names (which can mean `.github/dependabot.yml`), paths in other
    repositories, `uses:` calls (gaffer's workflow has no `workflow_call`) and triggers on the
    old workflow name are listed in the PR under "Check by hand". Changelogs are left alone.
- **Merge-ready Dependabot generation:**
  - `DetectWorkflowNames` parses the `on:` block (handling quoted `"on":`/`'on':` and
    column-0 lists) and includes only workflows triggered by `pull_request`,
    `pull_request_target`, or `push` (skipping dedicated single-job Dependabot auto-merge
    workflows while keeping multi-job CI workflows).
  - `GenerateDependabotYML` scopes `groups.actions` to `update-types: [minor, patch]`
    *(Amended in PR #26: removed `0.x` npm `exclude-patterns` because `merge.py` now
    auto-merges `0.x` minor bumps by default once `review` passes, controllable via
    `dependabot.zero_minor_auto_merge: false` in `.github/gaffer.yml`.)*
  - `ensureDependabotLabels` parses `labels:` from `.github/dependabot.yml` (inline and
    block lists, including same-indent lists) and creates any missing GitHub labels
    automatically, with `gaffer doctor` verifying them.

## Consequences

- Onboarding a fresh private repository to the complete `gaffer` suite (`review` +
  `steward` + `dependabot` + runner + bot identity) takes one `gaffer onboard` command
  and produces one merge-ready PR with zero dirty worktree.
- Repeating `gaffer enable` or `gaffer onboard` after a partial failure is idempotent and
  safe in both interactive terminals and unattended scripts.
