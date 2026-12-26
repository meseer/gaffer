# Adopting `gaffer` in a repository

## 1. Zero-config workflow

Add `.github/workflows/review.yml`:

```yaml
name: Review

on:
  pull_request:
    types: [opened, synchronize, reopened, ready_for_review]
  issue_comment:
    types: [created]

concurrency:
  group: >-
    review-${{ github.event.pull_request.number || github.event.issue.number }}-${{
    (github.event_name == 'pull_request' ||
     (github.event.action == 'created' &&
      github.event.comment.user.login == github.repository_owner &&
      !contains(github.event.comment.body, '<!-- gaffer-review'))) && 'round' || github.run_id }}
  cancel-in-progress: true

permissions:
  contents: read
  pull-requests: write
  issues: write
  statuses: write
  id-token: write

jobs:
  review:
    uses: meseer/gaffer/.github/workflows/review.yml@v1
    secrets: inherit
```

Optional: add `.github/workflows/review-retry.yml` to automatically re-run rounds that hit provider quota limits (runs on your self-hosted runner at 0 billed GitHub minutes):

```yaml
name: Review retry

on:
  schedule:
    - cron: '8,23,38,53 * * * *'
  workflow_dispatch:

concurrency:
  group: review-retry
  cancel-in-progress: false

permissions:
  contents: read
  actions: write
  statuses: write
  pull-requests: read

jobs:
  retry:
    uses: meseer/gaffer/.github/workflows/review-retry.yml@v1
```

## 2. Register a self-hosted Mac runner (for Antigravity / Codex)

Under a personal GitHub account, self-hosted runners are registered per repository. On the Mac where `agy` and `codex` are already installed under the `ci` user, create an additional runner directory for the new repo (it automatically reuses `/Users/ci/.local/bin/agy` and `codex` without re-logging in):

```bash
# As the `ci` user on the Mac:
mkdir -p ~/actions-runner-<repo> && cd ~/actions-runner-<repo>
# Unpack actions-runner (or copy from an existing runner tarball)
./config.sh --url https://github.com/meseer/<repo> --token <REGISTRATION_TOKEN> \
  --name <repo>-ci --labels self-hosted,macOS,ARM64,<repo>-ci --unattended
./svc.sh install && ./svc.sh start
```

Get `<REGISTRATION_TOKEN>` via:

```bash
gh api --method POST repos/meseer/<repo>/actions/runners/registration-token --jq .token
```

## 3. Optional repository customization

All customization is optional and read from `main`:

- **`.github/review/instructions.md`** — Extra repo-specific guidance appended to `gaffer`'s base review prompt.
- **`.github/review/prompt.md`** — Full prompt replacement (e.g. for repos like `pitchside` with their own numbered standards doc).
- **`.github/review/tier.sh`** — Custom path → `high`/`normal`/`light` script (or pass `high_risk_globs` / `light_globs` inputs in `review.yml`).
- **Repository variables (no commit needed):**
  - `REVIEW_BACKEND`: `auto` (default), `antigravity`, `codex`, or `claude`.
  - `REVIEW_RUNNER` / `ANTIGRAVITY_RUNNER` / `CODEX_RUNNER` / `CLAUDE_RUNNER` / `REVIEW_RETRY_RUNNER`: JSON runner label arrays.
  - `CODEX_REVIEW_MODEL`: override Codex model across all tiers.
- **Repository secret (optional):**
  - `CLAUDE_CODE_OAUTH_TOKEN`: enables the Claude Code Actions backend (automatically skipped if unset).

## Private vs public caller repositories

While `meseer/gaffer` is private (with `access_level: "user"`), every **private** repository under `meseer` can call it with zero PATs. **Public** repositories (such as `monarch-uploader`) can adopt it once `meseer/gaffer` is made public.
