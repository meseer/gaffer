# Weekly Architecture Steward

The `gaffer` steward runs once a week (starting Monday 15:00 UTC) to read all PRs merged since the last report together, deep-read one rotating area of the codebase, track codebase metrics and review calibration trends, optionally inspect Cloudflare usage headroom/regressions, and publish a concise health report + tracked `Debt` issues.

## How it works

Three phases keep the AI session strictly read-only:

1. **Due (`actions/steward-due`) & Gather (`actions/steward-gather`):**
   - Scheduled every 3 hours (`17 */3 * * *`) so dropped GitHub cron ticks or usage limits never lose the week. `due.py` runs only if this week's report is not out yet, no active `usage-limit-<unix>` cooldown is pending, and fewer than 3 non-limit runs failed this week.
   - `gather.py` collects `metrics.json` (generic `git ls-files` metrics, or custom `.github/steward/metrics.py` if present), `previous.json`, `prs.json` (merged PRs + latest review findings), `debt.json`, `area.json`, and optional `usage.json` (Cloudflare GraphQL analytics).
2. **Analyse (`Antigravity` → `Claude Actions`):**
   - Runs read-only over the repo at `main` and `.steward-context/`. `antigravity` runs on the Mac runner with `contents: read`, `persist-credentials: false`, and zero secrets; `claude` runs read-only via `anthropics/claude-code-action` if `CLAUDE_CODE_OAUTH_TOKEN` is configured.
3. **Publish (`actions/steward-publish`):**
   - Validates kebab-case debt keys, caps new issues at 5/week, protects in-progress issues from cancellation, holds `next_refactor` until 2 earlier reports exist, blocks `usage` issues from becoming `next_refactor`, substitutes `{{debt:key}}` links, and publishes the report.

## Trackers (zero-config GitHub Issues + optional Linear)

- **GitHub Issues (zero-config default):** When `LINEAR_STEWARD_CLIENT_ID` / `LINEAR_STEWARD_CLIENT_SECRET` are not set, `steward` posts weekly reports as comments on one `[Steward] Weekly codebase health reports` issue (`steward-report` label) and tracks debt items as GitHub Issues (`debt`, `next-refactor`, `usage-regression`). Zero external secrets required!
- **Linear (opt-in):** Set `LINEAR_STEWARD_CLIENT_ID` and `LINEAR_STEWARD_CLIENT_SECRET` secrets and configure `steward.linear_team` (e.g. `PIT`) in `.github/gaffer.yml` to publish reports as updates on the Linear `Codebase health` project and file `Debt` issues there.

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
