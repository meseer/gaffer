# Dependabot Auto-Merge Module

`gaffer`'s Dependabot module squash-merges Dependabot's minor and patch PRs (including `0.x` minor bumps by default, since every PR passes `review` and all CI checks) once green. Major version bumps (`1.x → 2.0`, `0.x → 1.0`) and any PR with human commits always wait for a human. Set `dependabot.zero_minor_auto_merge: false` in `.github/gaffer.yml` (or pass `allow_zero_minor: 'false'` to the reusable workflow) if your repo prefers holding `0.x` minor bumps for a human.

## Quick start

```bash
gaffer enable dependabot
gaffer auth dependabot
```

1. `gaffer enable dependabot` scans the repository (`go.mod`, `package.json`, `build.gradle*`, `Cargo.toml`, `pyproject.toml`, `.github/workflows/`, `actions/*`) to auto-generate a grouped, 5-day-cooldown `.github/dependabot.yml` (if missing) **and** writes `.github/workflows/dependabot-merge.yml` with your existing CI workflow names pre-populated in `on.workflow_run.workflows`. Pass `--merge-only` if you only want `dependabot-merge.yml`.
2. `gaffer auth dependabot` launches a 1-click per-repo GitHub App Manifest (single-repo blast radius, never expires, zero copy/paste), or pass `--pat` to open a pre-filled fine-grained PAT URL.

## Safety invariants

Every open Dependabot PR is re-evaluated from scratch on each run (`modules/dependabot/merge.py`). A PR merges **only** when all of these hold:

1. Same-repository PR (`isCrossRepository == false` — fork PRs are always refused), opened by `app/dependabot`, non-draft, open, targeting `base_branch` (default: repository default branch), and `mergeable == MERGEABLE`.
2. Every commit on the PR is authored exclusively by `dependabot[bot]` (if a person pushes a fix, they merge it themselves).
3. Every update line (`Updates ... from X to Y` / `Bumps ... from X to Y`) parses as a strict version pair (commit hashes, range prefixes like `^1.0`, and non-semver labels like `release-3` are rejected even alongside readable bumps), and every bump is minor or patch (`update-type: version-update:semver-major` and `0.x → 1.0` are always held; `0.x → 0.y` minor bumps auto-merge by default when `review` passes, or are held when `dependabot.zero_minor_auto_merge: false` is set in `.github/gaffer.yml` or `allow_zero_minor: 'false'` is passed to the workflow).
4. The required commit status context (`review` by default) is `SUCCESS`, and every other status context and check run on the head commit completed green (`SUCCESS`, `SKIPPED`, or `NEUTRAL`).
5. Squash-merged with `--match-head-commit <headRefOid>`, so a commit pushed mid-run is never merged unreviewed.
6. The reusable workflow runs on isolated GitHub-hosted `ubuntu-latest` by default (unless `DEPENDABOT_MERGE_RUNNER` is explicitly set), never checks out PR code, reads PR state with a read-only `GITHUB_TOKEN`, and uses `MERGE_TOKEN` only for the `gh pr merge` call.

## Merge credentials (per-repo App recommended, or per-repo PAT)

`GITHUB_TOKEN` cannot merge PRs that modify `.github/workflows/*` (every GitHub Actions bump) and merges made with `GITHUB_TOKEN` do not trigger `push` workflows on `main`. Configure **either**:

- **`DEPENDABOT_APP_ID` + `DEPENDABOT_APP_PRIVATE_KEY` (recommended via `gaffer auth dependabot`)** — a dedicated **per-repo** merge-only GitHub App (`Contents`, `Pull requests`, and `Workflows` write), installed **only** on this single repository. Single-repo blast radius, never expires, and `gaffer auth dependabot` creates and uploads its PEM in memory without ever touching disk or clipboard. Do **not** grant `Contents: write` or `Workflows: write` to the shared `gaffer[bot]` review App (`GAFFER_APP_*`).
- **`DEPENDABOT_MERGE_TOKEN` (optional via `gaffer auth dependabot --pat`)** — a fine-grained PAT scoped to **this single repository** with **Contents**, **Pull requests**, and **Workflows** set to Read and write, stored in both **Actions** secrets and **Dependabot** secrets.

## Extra bot-branch rules (optional)

Repositories with automated bot PRs beyond Dependabot (for example, a seed-sync workflow writing specific SQL files) can pass an `extra_rules` JSON array to `dependabot-merge.yml`:

```yaml
jobs:
  merge:
    uses: meseer/gaffer/.github/workflows/dependabot-merge.yml@v0
    with:
      extra_rules: |
        [
          {
            "branch": "seed-sync/team-names",
            "pr_author": "meseer",
            "commit_author": "github-actions[bot]",
            "allowed_files": [
              "backend/migrations/seed_team_names.sql",
              "backend/migrations/seed_venue_overrides.sql"
            ],
            "body": "Automated seed sync merged once review and checks were green."
          }
        ]
```

Each extra rule enforces same-repository origin (`isCrossRepository == false`), an exact head branch match (never equal to `base_branch`), optional `pr_author` match, exclusive commit authorship by `commit_author`, and changed files strictly within `allowed_files` — plus the same green `review`, CI checks, and `--match-head-commit` guarantees.
