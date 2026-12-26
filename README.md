# gaffer

Shared agent automation, adversarial PR review workflows, and onboarding CLI for `meseer/*` repositories.

## Design tenets

- **Minimal onboarding friction, maximum sensible defaults:** Every capability works out of the box with zero required config files or external secrets; customization and opt-outs exist when you need them.
- **Strict read-only AI boundaries:** Model jobs run read-only over the checkout with zero write tokens or app secrets; trusted non-AI steps handle all GitHub/Linear writes.
- **Zero-token ambient ergonomics:** Status bars, plugins, and PR watchers consume zero LLM tokens.

## Capabilities

| Module | Status | What it does |
|---|---|---|
| `cmd/gaffer` | Active | Zero-dependency Go CLI for guided repo onboarding (`gaffer onboard`, `enable`, `runner add\|list\|status\|remove\|prune`, `doctor`) |
| `plugins/` | Active | Zero-token CI runner status plugins for Claude Code (`plugins/claude-runner/`) and Antigravity (`plugins/agy-runner/`), plus universal `tmux`/SwiftBar status (`docs/status.md`) |
| `modules/providers/` | Active | Shared model tier mapping (`models.json`), quota reset parsing (`limit.py`, `codex_quota.py`), and PR author-provider detection (`author.py`) |
| `modules/review/` | Active | Adversarial PR review across Antigravity (`agy`), Claude Code Actions, and opt-in Codex, with `.github/gaffer.yml` support, structured findings, risk tiers, and quota cooldown retries |
| `modules/steward/` | Active | Weekly architecture steward (GitHub Issues default + Linear opt-in, Antigravity/Claude analysis, optional Cloudflare usage analytics; see [docs/steward.md](docs/steward.md)) |
| `modules/dependabot/` | Active | Safe auto-merge for minor/patch Dependabot PRs once `review` and all CI checks are green, plus optional custom bot-branch rules (see [docs/dependabot.md](docs/dependabot.md)) |
| `modules/linear/` | Planned | Shared Linear issue scheduler, claiming, handoffs, and multi-provider build orchestration |

## Quick start

### Option 1: Single-command onboarding via `gaffer` CLI (recommended)

```bash
# Install via Homebrew (macOS / Linux):
brew install meseer/tap/gaffer

# Or build from source:
go build -o /opt/homebrew/bin/gaffer ./cmd/gaffer

# From inside any repository checkout:
gaffer onboard
```

### Option 2: Manual workflow file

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
    uses: meseer/gaffer/.github/workflows/review.yml@v0
    secrets:
      CLAUDE_CODE_OAUTH_TOKEN: ${{ secrets.CLAUDE_CODE_OAUTH_TOKEN }}
```

No other files are required; optional per-repo overrides live in `.github/gaffer.yml`. See [docs/cli.md](docs/cli.md), [docs/adopting.md](docs/adopting.md), [docs/review.md](docs/review.md), [docs/steward.md](docs/steward.md), [docs/dependabot.md](docs/dependabot.md), and [docs/github-app.md](docs/github-app.md) (optional `gaffer[bot]` identity).

## Run tests locally

```bash
python3 -m unittest discover -s modules/review/tests -v
python3 -m unittest discover -s modules/steward/tests -v
python3 -m unittest discover -s modules/dependabot/tests -v
python3 -m unittest discover -s plugins/agy-runner/tests -v
go test -race ./...
```

## License

[MIT](LICENSE)
