# gaffer

Shared agent automation and adversarial PR review workflows for `meseer/*` repositories.

## Capabilities

| Module | Status | What it does |
|---|---|---|
| `modules/providers/` | Active | Shared model tier mapping (`models.json`), quota reset parsing (`limit.py`, `codex_quota.py`), and PR author-provider detection (`author.py`) |
| `modules/review/` | Active | Adversarial PR review across Antigravity (`agy`), Claude Code Actions, and opt-in Codex, with structured findings, risk tiers, and quota cooldown retries |
| `modules/steward/` | Planned | Weekly codebase health steward |
| `modules/linear/` | Planned | Shared Linear issue scheduler, claiming, handoffs, and multi-provider build orchestration |

## Quick start (caller repository)

Add `.github/workflows/review.yml` (~25 lines) to a repository:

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
    secrets:
      CLAUDE_CODE_OAUTH_TOKEN: ${{ secrets.CLAUDE_CODE_OAUTH_TOKEN }}
```

No other files are required. See [docs/adopting.md](docs/adopting.md) for runner setup and optional per-repo overrides, and [docs/review.md](docs/review.md) for how the review engine works.

## Run tests locally

```bash
python3 -m unittest discover -s modules/review/tests -v
```
