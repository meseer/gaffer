# gaffer

Shared agent automation and adversarial PR review workflows for `meseer/*` repositories.

## Capabilities

| Module | Status | What it does |
|---|---|---|
| `modules/providers/` | Active | Shared model tier mapping (`models.json`), quota reset parsing (`limit.py`, `codex_quota.py`), and PR author-provider detection (`author.py`) |
| `modules/review/` | Active | Adversarial PR review across Antigravity (`agy`), Codex, and Claude Code Actions, with structured findings, risk tiers, and quota cooldown retries |
| `modules/linear/` | Planned | Shared Linear issue scheduler, claiming, handoffs, and multi-provider build orchestration |
| `modules/steward/` | Planned | Weekly codebase health steward |

## Quick start (caller repository)

Add `.github/workflows/review.yml` (~20 lines) to any private repository under `meseer`:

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

No other files are required. See [docs/adopting.md](docs/adopting.md) for runner setup and optional per-repo overrides, and [docs/review.md](docs/review.md) for how the review engine works.

## Run tests locally

```bash
python3 -m unittest discover -s modules/review/tests -v
```
