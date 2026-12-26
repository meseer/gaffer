# Adversarial PR Review

`gaffer` reviews every PR with a model from a **different provider** than the one that wrote it, using only the diff, the repository at head, and the trusted rules/docs from `main`.

## How a round runs

1. **Prepare (`actions/review-prepare`):**
   - Checks out trusted docs and any optional `.github/review/*` files from the caller repository's `default_branch` (`main`), so a PR cannot soften its own review rules.
   - Collects `pr.json`, `files.txt`, `commits.json`, `diff.patch`, `review-round.diff` (incremental diff since the last review round), `thread.md`, `round.txt`, and `tier.txt`.
   - Detects which AI provider authored the PR (`modules/providers/author.py`, inspecting `Co-Authored-By:` trailers and commit authors). When `exclude_author_provider` is `true` (default), removes that provider from the candidate list whenever another provider is available.
   - Picks models/efforts for the PR's risk tier from `modules/providers/models.json`.
   - Sets the `review` commit status to `pending`.

2. **Reviewer (`Antigravity` → `Codex` → `Claude Actions`):**
   - **Antigravity (`agy`):** Runs on a self-hosted macOS ARM64 runner inside `--sandbox` with `persist-credentials: false`, zero GitHub token, and a `PreToolUse` read-only gate (`modules/review/agy_gate.py`) written outside the workspace.
   - **Codex:** Runs on a self-hosted macOS ARM64 runner from a clean temp directory over a `git archive HEAD` snapshot (no `.git` metadata or PR hooks), with read-only permissions and `network.enabled=false`.
   - **Claude Actions:** Runs via `anthropics/claude-code-action` on `ubuntu-latest` (or `CLAUDE_RUNNER`) with read-only `--allowedTools` / `--disallowedTools`. If `CLAUDE_CODE_OAUTH_TOKEN` is unset, it skips cleanly.

3. **Verdict (`actions/review-verdict`):**
   - Posts one structured Markdown comment as `github-actions[bot]` with hidden round metadata (`<!-- gaffer-review -->`, head SHA, base64 findings payload).
   - Sets the `review` commit status: `success` when no `blocking`, `issue`, or `question` finding is open; `failure` when any is open; `pending` (with provider cooldown timestamps) if providers hit usage limits; `error` if no provider produced a verdict.

## Default risk tiers & models

When a caller repo has no `.github/review/tier.sh`, `modules/review/default-tier.sh` classifies paths:

| Tier | Default paths | Antigravity | Codex | Claude |
|---|---|---|---|---|
| `high` | `.github/*`, `actions/*`, migrations/`*.sql`, OpenAPI/TypeSpec/`contract/*`, `wrangler*`, Docker/Terraform, `*auth*`/`*crypto*`/`*token*`/`*session*`, deploy/admin scripts, app manifests | `gemini-4-neon-high` | `gpt-6.3-astra` (medium) | `opus` (high, 80 turns) |
| `normal` | Everything else | `gemini-4-neon-medium` | `gpt-6.2-sol` (high) | `opus` (medium, 50 turns) |
| `light` | `*.md`, `docs/*`, tests (`test/*`, `*.test.*`, `*.spec.*`), `measure/*` | `gemini-helium-high` | `gpt-6.2-sol` (medium) | `opus` (medium, 25 turns) |

## Self-review

`gaffer` dogfoods itself via `.github/workflows/self-review.yml`, which calls `meseer/gaffer/.github/workflows/review.yml@v1` (pinned to the released `v1` tag, never the PR's unreviewed edits).

## Releasing a new `v1`

Because cross-repo reusable workflows reference composite actions by ref (`@v1`), move the `v1` tag on `main` after merging changes to `gaffer`:

```bash
git checkout main && git pull
git tag -f v1 && git push -f origin v1
```
