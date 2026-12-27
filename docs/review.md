# Adversarial PR Review

`gaffer` prefers a reviewer from a **different provider** than the one that authored a PR, using only the diff, the repository at head, and the trusted rules/docs from `main`.

## How a round runs

1. **Prepare (`actions/review-prepare`):**
   - Checks out trusted docs and any optional `.github/review/*` files from the caller repository's `default_branch` (`main`), so a PR cannot soften its own review rules.
   - Collects `pr.json`, `files.txt`, `commits.json`, `diff.patch`, `review-round.diff` (incremental diff since the last review round), `thread.md`, `round.txt`, and `tier.txt`.
   - Detects which AI provider authored the PR (`modules/providers/author.py`), checking explicit non-credit signals first:
     1. PR labels (`author:antigravity`, `provider:claude`, `agent:codex`, etc.)
     2. Hidden HTML marker in the PR body (`<!-- author: antigravity -->` or `<!-- gaffer-author: claude -->`)
     3. Branch prefix (`claude/...`, `agy/...`, `antigravity/...`, `codex/...`)
     4. Commit trailers (`Co-Authored-By:`, `Authored-By:`, `Generated-By:`) and commit author metadata
   - When `exclude_author_provider` is `true` (default) and an author provider is detected, `gaffer` **demotes** that provider to last-resort fallback rather than dropping it: cross-provider reviewers always try first, and the author's provider only runs if every cross-provider reviewer is unavailable or out of quota.
   - Picks models/efforts for the PR's risk tier from `modules/providers/models.json`.
   - Sets the `review` commit status to `pending`.

2. **Reviewer (default `["antigravity", "claude"]`; Codex is opt-in):**
   - **Antigravity (`agy`):** Runs on a self-hosted macOS ARM64 runner (same-repo PRs only) inside `--sandbox` with `persist-credentials: false`, zero GitHub token, and a `PreToolUse` read-only gate (`modules/review/agy_gate.py`) written outside the workspace.
   - **Claude (`claude` CLI or Claude Actions):**
     - **Self-hosted runner (same-repo PRs only):** runs `claude -p` directly, like `agy` and Codex, signed in from a file on the Mac (`gaffer auth claude`; the `CLAUDE_CODE_OAUTH_TOKEN` secret is the fallback), with `persist-credentials: false`, no GitHub token, `.claude/` removed from the PR checkout, and `--permission-mode dontAsk --setting-sources user --strict-mcp-config --disable-slash-commands --no-session-persistence`. The CLI must be installed for the runner user; its version is whatever is installed.
     - **GitHub-hosted runner, or a self-hosted one without the CLI:** runs via `anthropics/claude-code-action`, which installs Claude Code and signs in with `CLAUDE_CODE_OAUTH_TOKEN` (`gaffer auth claude <owner/repo>`), with the same read-only `--allowedTools` / `--disallowedTools`.
     - With neither the secret nor a self-hosted `claude` CLI, Claude skips cleanly (`no token`).
   - **Codex (opt-in via `backends: '["antigravity","claude","codex"]'`):** Runs on a self-hosted macOS ARM64 runner (same-repo PRs only) from a clean temp directory over a `git archive HEAD` snapshot (no `.git` metadata or PR hooks), with read-only permissions and `network.enabled=false`.
   - **Same-provider fallback:** If all cross-provider reviewers fail, lack tokens, or hit usage limits, the demoted author provider runs as a last resort so PRs aren't stranded, and `Verdict` marks the comment footer explicitly as `same-provider review (author: <provider>)`. When no author signal is present, the default order runs and the footer notes `author: unknown`.

3. **Verdict (`actions/review-verdict`):**
   - Renders every model's structured JSON deterministically via `modules/review/render.py` so reviews from Antigravity, Claude, and Codex share identical, crisp Markdown with clickable `file:line` links.
   - Posts a native GitHub Pull Request Review (`POST /repos/{repo}/pulls/{n}/reviews`) attaching open findings inline to their exact diff lines whenever those lines appear in `diff.patch` (falling back cleanly to an expanded issue comment if the PR Review API rejects a payload).
   - Embeds hidden round metadata (`<!-- gaffer-review -->`, head SHA, base64 findings payload) and optionally renders a 22×22 Gaffer mascot badge when `review.avatar` is configured in `.github/gaffer.yml` (`off`, `by-model`, `random`, or any of the 8 mascots in `assets/avatars/`).
   - Sets the `review` commit status: `success` when no `blocking`, `issue`, or `question` finding is open; `failure` when any is open; `pending` (with provider cooldown timestamps) if providers hit usage limits; `error` if no provider produced a verdict (including if recording cooldowns itself fails).

## Default risk tiers & models

When a caller repo has no `.github/review/tier.sh`, `modules/review/default-tier.sh` classifies paths (with caller `high_risk_globs` evaluated first):

| Tier | Default paths | Antigravity | Claude | Codex (opt-in) |
|---|---|---|---|---|
| `high` | Caller `high_risk_globs`, `.github/*`, `actions/*`, migrations/`*.sql`, OpenAPI/TypeSpec/`contract/*`, `wrangler*`, `_headers`, Docker/Terraform, `*auth*`/`*crypto*`/`*token*`/`*session*`/`*passkey*`/`*credential*`, `key`/`lock`/`rls`/`sign-in`/`log-in`/`jwt`/`csrf`/`cors`/`csp`/`sso`, deploy/admin/release scripts, app manifests | `gemini-4-neon-high` | `opus` (high, 80 turns) | `gpt-6.3-astra` (medium) |
| `normal` | Everything else | `gemini-4-neon-medium` | `opus` (medium, 50 turns) | `gpt-6.2-sol` (high) |
| `light` | `*.md`, `docs/*`, tests (`test/*`, `*.test.*`, `*.spec.*`), `measure/*` | `gemini-helium-high` | `opus` (medium, 25 turns) | `gpt-6.2-sol` (medium) |

## Self-review

`gaffer` dogfoods itself via `.github/workflows/self-review.yml`, which calls `meseer/gaffer/.github/workflows/review.yml@v0` with `high_risk_globs: modules/*` (so edits to `modules/review/prompt-base.md` and engine scripts are always reviewed at `high` tier by the released `@v0` engine, never the PR's unreviewed edits).

## Releasing and testing candidates

Use `scripts/release.sh` to cut an immutable release tag whose internal `meseer/gaffer/actions/*` refs all point to that exact tag, so changes can be tested end-to-end on one repo before moving `v0`:

```bash
# 1. Cut and push a testable release candidate:
scripts/release.sh v0.1.0-rc1 --push
# Point one caller repo at @v0.1.0-rc1 to verify end-to-end.

# 2. Once verified, promote and move the floating v0 tag:
scripts/release.sh v0.1.0 --move-major --push

# Rollback (if ever needed):
git tag -f v0 v0.1.0^{commit} && git push -f origin refs/tags/v0
```

## Migrating from `pitchside`

`gaffer` is being proven end-to-end on `meseer/fistful-api` first while `pitchside` keeps its existing workflow untouched. Before switching `pitchside` over to `gaffer`, we will decide whether to port `pitchside`'s Claude Cloud fallback as an optional backend in `gaffer` or retire Cloud fallback once Antigravity + Claude Actions cover `pitchside` reliably.
