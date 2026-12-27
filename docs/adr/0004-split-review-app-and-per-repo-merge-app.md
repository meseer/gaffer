# ADR-0004: Separate per-account review App and per-repo Dependabot merge App

*Status: accepted — shipped in PR #10, #12, #16, #17, #19 (`actions/github-token`, `internal/ghapp/`).*

## Context

Two distinct GitHub identities and permission levels are needed across `gaffer`:

1. **Review & steward identity (`gaffer[bot]`):** Users want PR reviews, commit statuses,
   and steward reports posted under Gaffer's own bot identity instead of
   `github-actions[bot]`. This needs read-only `Contents`, plus write on `Pull requests`,
   `Issues`, `Commit statuses`, and `Actions` (for `review-retry`). It **never** needs
   to push code, merge PRs, or edit workflows.
2. **Dependabot auto-merge (`DEPENDABOT_APP_*`):** GitHub's `GITHUB_TOKEN` cannot merge
   PRs that touch `.github/workflows/*` (every GitHub Actions bump) and merges made by
   `GITHUB_TOKEN` do not trigger `push` workflows on `main`. Merging Dependabot PRs
   therefore requires `Contents: write`, `Pull requests: write`, and `Workflows: write`.

Granting `Contents: write` + `Workflows: write` to an account-wide App would widen the
blast radius of a leaked secret to every repository on the account. Manually creating
GitHub Apps or rotating fine-grained PATs per repo, on the other hand, adds painful setup
friction.

## Decision

- **Split the two Apps strictly:**
  - **Review App (`gaffer auth app`, secrets `GAFFER_APP_ID` + `GAFFER_APP_PRIVATE_KEY`,
    var `GAFFER_BOT_LOGIN`):** Created once per GitHub account via GitHub's 1-click App
    Manifest flow (`contents: read`, no `workflows` permission), stored in macOS Keychain
    (`security -i` stdin `-X`; `0600` file on Linux), installed on **All repositories**,
    and silently reused on every future repo (including auto-mirroring to Dependabot
    secrets when `.github/dependabot.yml` exists).
  - **Dependabot merge App (`gaffer auth dependabot`, secrets `DEPENDABOT_APP_ID` +
    `DEPENDABOT_APP_PRIVATE_KEY`):** Created **per repository** via the 1-click App
    Manifest flow (`contents: write`, `pull_requests: write`, `workflows: write`),
    default-named `<owner>-gaffer-dependabot-<repo>` (or `<owner>-gaffer-dep-<repo>` to
    fit GitHub's 34-char cap), with its PEM kept **in memory only** (never saved to
    Keychain or disk) and the browser redirected to GitHub's
    `installations/new/permissions?suggested_target_id=<owner_id>&repository_ids[]=<repo_id>`
    after a 6-second instruction interstitial so only that single repo is selected.
- Keep fine-grained PAT (`gaffer auth dependabot --pat` with pre-filled URL) as an
  opt-in fallback (`DEPENDABOT_MERGE_TOKEN`).
- In workflows, `actions/github-token` mints short-lived installation tokens via
  SHA-pinned `actions/create-github-app-token`, downscoped per job, and falls back to
  `GITHUB_TOKEN` on failure so review App issues never strand PRs.
- `modules/dependabot/merge.py` runs fail-closed on isolated `ubuntu-latest` with no PR
  checkout, holding fork PRs, human commits, major bumps (`1.x -> 2.0`, `0.x -> 1.0`),
  and raw commit SHAs.
  *(Amended in PR #26: `0.x -> 0.y` minor bumps now auto-merge by default once `review`
  and all CI checks pass, since gaffer already reviews every Dependabot PR; repositories
  can opt back into holding `0.x` minors via `dependabot.zero_minor_auto_merge: false` in
  the default branch's `.github/gaffer.yml` or workflow input `allow_zero_minor: 'false'`.)*

Private repository onboarding sets `DEPENDABOT_MERGE_RUNNER` for the enabled
merge workflow when a self-hosted runner is available. This saves hosted minutes
on scheduled checks. The choice is explicit per workflow because the merge job
has write credentials and a persistent host may also run reviews. Existing
overrides are preserved. The reusable workflow defaults to isolated Ubuntu.

## Consequences

- Every future repo gets `gaffer[bot]` identity with zero browser clicks and zero write
  exposure on `Contents`/`Workflows`.
- Dependabot auto-merge never expires (unlike 1-year PATs) and limits write blast radius
  to a single repository.
- GitHub's App Manifest & REST API have no avatar upload endpoint, so App profile avatars
  remain an optional manual upload linked from the CLI & browser interstitial
  (`assets/avatars/`).
