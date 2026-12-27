# gaffer

Shared agent automation, adversarial PR review workflows, weekly architecture steward,
Dependabot auto-merge, and zero-dependency onboarding CLI for `meseer/*` repositories.

## Quick start

```bash
# Install via Homebrew (macOS / Linux):
brew install meseer/tap/gaffer

# From inside any repository checkout (opens 1 clean PR, sets up runner, plugins & Apps):
gaffer onboard
```

See the [**Onboarding Guide**](docs/onboarding.md) for one-time Mac setup and public
repository setup, and the [**User Guide**](docs/user-guide.md) for day-to-day usage.

## Design tenets

- **Simplicity & minimal onboarding friction:** Every capability works out of the box
  with sensible defaults, zero required config files, and zero leftover manual steps.
- **Safe defaults & strict read-only AI boundaries:** Model jobs run read-only over the
  checkout with zero write tokens or App private keys; deterministic non-AI steps own
  all GitHub/Linear writes and formatting.
- **Smooth autonomous workflows:** Idempotent CLI commands and workflows, zero-token
  ambient TUI status widgets, and explicit, actionable failure messages.

## Capabilities

| Module | Status | What it does |
|---|---|---|
| `cmd/gaffer` | Active | Zero-dependency Go CLI (`gaffer onboard`, `enable`, `auth`, `runner`, `plugins`, `doctor`) |
| `plugins/` | Active | Zero-token CI runner status plugins for Claude Code (`plugins/claude-runner/`) and Antigravity (`plugins/agy-runner/`), plus `tmux`/SwiftBar ([`docs/status.md`](docs/status.md)) |
| `modules/providers/` | Active | Shared model tier mapping (`models.json`), quota reset parsing, and PR author-provider detection (`author.py`) |
| `modules/review/` | Active | Adversarial PR review across Antigravity (`agy`), Claude, and opt-in Codex, with deterministic rendering, inline diff comments, `.github/gaffer.yml`, avatars, and quota retries |
| `modules/steward/` | Active | Weekly architecture steward (GitHub Issues default + Linear opt-in, rotating area deep-reads, optional Cloudflare analytics) |
| `modules/dependabot/` | Active | Fail-closed auto-merge for minor/patch Dependabot PRs once `review` and CI pass, plus optional custom bot-branch rules |
| `modules/linear/` | Planned | Shared Linear issue scheduler, claiming, handoffs, and multi-provider build orchestration |

## Documentation

### Using `gaffer`
- [**Onboarding Guide**](docs/onboarding.md) — Mac setup, `gaffer onboard`, public vs. private repos, manual setup
- [**User Guide**](docs/user-guide.md) — PR review rounds, `.github/gaffer.yml`, avatars, runners, troubleshooting
- Reference docs: [CLI](docs/cli.md) · [Review engine](docs/review.md) · [Steward](docs/steward.md) · [Dependabot](docs/dependabot.md) · [GitHub App identity](docs/github-app.md) · [TUI status](docs/status.md)

### Developing & maintaining `gaffer`
- [**`AGENTS.md`**](AGENTS.md) — Standing rules, shipping workflow, and scoped guides ([`internal/AGENTS.md`](internal/AGENTS.md), [`modules/AGENTS.md`](modules/AGENTS.md))
- [**Architecture**](docs/architecture.md) — System map, layer & security boundaries, "Where does it go?" table
- [**Engineering Standards**](docs/standards.md) — Numbered rules (`GEN-*`, `SEC-*`, `ORCH-*`, `COMPAT-*`, `CLI-*`, `MOD-*`) and lessons learned
- [**Architecture Decision Records**](docs/adr/README.md) — ADRs 0001–0007

## Minimal manual workflow (alternative to `gaffer onboard`)

Add `.github/workflows/review.yml` (passing only explicit optional secrets—never `secrets: inherit`):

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
      GAFFER_APP_ID: ${{ secrets.GAFFER_APP_ID }}
      GAFFER_APP_PRIVATE_KEY: ${{ secrets.GAFFER_APP_PRIVATE_KEY }}
```

## Run tests locally

```bash
go vet ./... && go test -count=1 -race ./...
/usr/bin/python3 -m unittest discover -s modules/review/tests -v
/usr/bin/python3 -m unittest discover -s modules/steward/tests -v
/usr/bin/python3 -m unittest discover -s modules/dependabot/tests -v
/usr/bin/python3 -m unittest discover -s plugins/agy-runner/tests -v
```

## License

[MIT](LICENSE)
