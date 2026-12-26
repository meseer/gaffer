# Dependabot Auto-Merge Module

`gaffer`'s Dependabot module squash-merges Dependabot's minor and patch PRs once `review` and every other CI check on the head commit are green. Major version bumps (including `0.x` minor bumps) and any PR with human commits always wait for a human.

## Quick start

```bash
gaffer enable dependabot
```

This creates `.github/workflows/dependabot-merge.yml`. Add your repository's CI workflow names (for example `CI`, `Backend`, `Android`) to `on.workflow_run.workflows` so merges trigger immediately after CI finishes (the 6-hour schedule also catches any dropped trigger).

## Safety invariants

Every open Dependabot PR is re-evaluated from scratch on each run (`modules/dependabot/merge.py`). A PR merges **only** when all of these hold:

1. Opened by `app/dependabot`, non-draft, open, targeting `base_branch` (default: repository default branch), and `mergeable == MERGEABLE`.
2. Every commit on the PR is authored exclusively by `dependabot[bot]` (if a person pushes a fix, they merge it themselves).
3. Every version change in the commit messages is a minor or patch bump (`0.x` minor counts as major; `update-type: version-update:semver-major` is held; messages with no readable version pair are rejected).
4. The required commit status context (`review` by default) is `SUCCESS`, and every other status context and check run on the head commit completed green (`SUCCESS`, `SKIPPED`, or `NEUTRAL`).
5. Squash-merged with `--match-head-commit <headRefOid>`, so a commit pushed mid-run is never merged unreviewed.
6. The reusable workflow never checks out PR code; it reads PR state with a read-only `GITHUB_TOKEN` and uses `MERGE_TOKEN` only for the `gh pr merge` call.

## Merge token (PAT or GitHub App)

`GITHUB_TOKEN` cannot merge PRs that modify `.github/workflows/*` (every GitHub Actions bump) and merges made with `GITHUB_TOKEN` do not trigger `push` workflows on `main`. Configure **either**:

- **`DEPENDABOT_MERGE_TOKEN`** — a fine-grained PAT scoped to this repository with **Contents**, **Pull requests**, and **Workflows** set to Read and write. Store it in both **Actions** secrets and **Dependabot** secrets.
- **`GAFFER_APP_ID` + `GAFFER_APP_PRIVATE_KEY`** — an existing `gaffer[bot]` GitHub App installation that has **Contents**, **Pull requests**, and **Workflows** set to Read and write (see [docs/github-app.md](github-app.md)). `dependabot-merge.yml` mints a short-lived least-privilege token with those three permissions when `DEPENDABOT_MERGE_TOKEN` is unset.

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
            "commit_author": "github-actions[bot]",
            "allowed_files": [
              "backend/migrations/seed_team_names.sql",
              "backend/migrations/seed_venue_overrides.sql"
            ],
            "body": "Automated seed sync merged once review and checks were green."
          }
        ]
```

Each extra rule enforces an exact head branch match (never equal to `base_branch`), exclusive commit authorship by `commit_author`, and changed files strictly within `allowed_files` — plus the same green `review`, CI checks, and `--match-head-commit` guarantees.
