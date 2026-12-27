# Weekly Architecture Steward

The `gaffer` steward runs once a week (starting Monday 15:00 UTC) to read all PRs merged since the last report together, deep-read one rotating area of the codebase, track codebase metrics and review calibration trends, optionally inspect Cloudflare usage headroom/regressions, and publish a concise health report + tracked `Debt` issues.

## How it works

Three phases keep the AI session strictly read-only:

1. **Due (`actions/steward-due`) & Gather (`actions/steward-gather`):**
   - Scheduled every 3 hours (`17 */3 * * *`) so dropped GitHub cron ticks or usage limits never lose the week. `due.py` runs only if this week's report is not out yet, no active `usage-limit-<unix>` cooldown is pending, and fewer than 3 non-limit runs failed this week.
   - `gather.py` collects `metrics.json` (generic `git ls-files` metrics, or custom `.github/steward/metrics.py` if present), `previous.json`, `prs.json` (merged PRs + latest review findings), `debt.json`, `area.json`, and optional `usage.json` (Cloudflare GraphQL analytics).
2. **Analyse (`Antigravity` → `Claude Actions`):**
   - Runs read-only over the repo at `main` and `.steward-context/`. `antigravity` runs on the Mac runner with `contents: read`, `persist-credentials: false`, and zero secrets; `claude` runs read-only, directly with the `claude` CLI on a self-hosted runner (signed in by `gaffer auth claude`) or via `anthropics/claude-code-action` with `CLAUDE_CODE_OAUTH_TOKEN` on a GitHub-hosted one.
3. **Publish (`actions/steward-publish`):**
   - Validates kebab-case debt keys, caps new issues at 5/week, protects in-progress issues from cancellation, holds `next_refactor` until 2 earlier reports exist, blocks `usage` issues from becoming `next_refactor`, substitutes `{{debt:key}}` links, and publishes the report.

## Trackers (zero-config GitHub Issues + optional Linear)

- **GitHub Issues (zero-config default):** When `LINEAR_STEWARD_CLIENT_ID` / `LINEAR_STEWARD_CLIENT_SECRET` are not set, `steward` posts weekly reports as comments on one `[Steward] Weekly codebase health reports` issue (`steward-report` label; reopens it if closed so history is preserved) and tracks debt items as GitHub Issues (`debt`, `next-refactor`, `usage-regression`, creating only missing labels without overwriting existing repo label colors/descriptions). Only comments written by `github-actions[bot]` are trusted for report history and debt keys. Any open debt issue with an assignee is treated as in-progress (`started`) and will not be automatically closed by the steward. Zero external secrets required!
- **Linear (opt-in):** Set `LINEAR_STEWARD_CLIENT_ID` and `LINEAR_STEWARD_CLIENT_SECRET` secrets and configure `steward.linear_team` (e.g. `PIT`) in `.github/gaffer.yml` to publish reports as updates on the Linear project (`steward.linear_project`, default `Codebase health`) and file `Debt` issues there.
  - **Required Linear metadata** (validated before any write during publish):
    - Project: `Codebase health` (or your configured `steward.linear_project`)
    - States on the team: `Backlog`, `Canceled`
    - Labels (workspace or team): `Debt`, `Next refactor`, `Improvement`, `Bug`, `Backend`

## Runner & GitHub Actions minutes

The steward schedule ticks every 3 hours (`17 */3 * * *`, 8×/day) so dropped cron ticks or rate-limit cooldowns don't lose a week. Without a self-hosted runner, GitHub runs `Due` on a hosted runner and bills at least 1 minute per tick (~240 minutes/month per private repo). Set `REVIEW_RUNNER` or `STEWARD_RUNNER` (for example via `gaffer runner add`) before enabling `steward` on private repos so the `Due` gate runs on your self-hosted runner at zero hosted-minute cost.

## Enabling in a repository

```bash
gaffer enable steward
# Or both review and steward together:
gaffer enable review,steward
```

Optional overrides live in `.github/gaffer.yml`:

```yaml
steward:
  tracker: auto              # auto | github | linear
  backend: auto              # auto | antigravity | claude
  linear_team: PIT           # required only for linear tracker
  linear_project: Codebase health
  review_marker: gaffer-review-data
  cloudflare_account: ""     # optional: enables Cloudflare usage.json
  cloudflare_api_script: ""  # optional: Worker script representing API traffic
  areas:
    - "Core API: src/"
    - "Client: client/"
    - "Tooling & docs: .github/, scripts/, docs/"
```

Caller repos can also provide optional `.github/steward/instructions.md` (appended to `gaffer`'s base prompt), `.github/steward/prompt.md` (full replacement), or `.github/steward/metrics.py` (custom JSON metrics hook).

## Migrating from `pitchside`

When switching a repo that already runs `pitchside`'s original steward over to `gaffer`:

1. **Replace or remove `.github/steward/prompt.md`:** `gaffer` treats `.github/steward/prompt.md` as a full prompt replacement, and `pitchside`'s copy references old paths (such as `config/steward/`) rather than `.steward-context/`. Move repo-specific guidance into `.github/steward/instructions.md` instead.
2. **Set `steward.review_marker: pitchside-review-data`:** Add this in `.github/gaffer.yml` (until PR reviews also migrate to `gaffer`'s default `gaffer-review-data` marker) so historical review findings on merged PRs are read.
3. **Issue assignment:** `pitchside`'s original steward assigned newly filed Linear issues to one owner; `gaffer` leaves newly filed issues unassigned.
4. **Disable the old workflow simultaneously:** Remove or disable `pitchside`'s existing `steward.yml` in the same PR that enables `gaffer`'s steward workflow so two stewards do not publish duplicate weekly reports.
