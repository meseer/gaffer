# User Guide

Day-to-day workflows, configuration, runner operations, and troubleshooting for teams
and solo developers using `gaffer`.

For initial setup, start with the [**Onboarding Guide**](onboarding.md).

---

## 1. How adversarial PR reviews work

Every time you open or push to a PR, `gaffer` runs a review round and sets the `review`
commit status:

- **Adversarial provider routing:** `gaffer` detects which AI provider authored the PR
  from (in priority order) PR labels (`author:claude`), a hidden body marker
  (`<!-- author: antigravity -->`), branch prefix (`claude/...`, `agy/...`, `codex/...`),
  or commit trailers (`Co-Authored-By:`). It tries a **different** provider first and
  demotes the author's provider to last-resort fallback (noting `same-provider review`
  in the footer if fallback ran).
- **Risk tiers:** Touched files are classified as `high`, `normal`, or `light`
  (`docs/review.md`), selecting the matching model and turn budget.
- **Native inline diff comments:** Open findings whose lines fall inside `diff.patch`
  attach directly to those lines as a GitHub Pull Request Review, alongside a summary
  list with clickable `file:line` links. Carried-over findings stay in the review body
  on later rounds so `gaffer` never opens duplicate unresolved threads.
- **Commit status semantics:**
  - `success` — no open `blocking`, `issue`, or `question` findings (`suggestion` never
    holds merge).
  - `failure` — one or more open `blocking`, `issue`, or `question` findings.
  - `pending` — review is running, or all candidate providers are cooling down from a
    quota limit (`review-retry.yml` re-runs automatically once cooldown expires).
  - `error` — review failed to complete (the PR comment explains the exact cause and fix).

### Responding to review findings

1. Fix the issues and push to the PR branch, **or** explain why a finding doesn't apply.
2. Post **one PR conversation comment** covering each finding ID (`F1`, `F2`, …).
   *(Replying directly inside an inline diff thread does not trigger `issue_comment`
   workflows; also, only a top-level comment from the **repository owner's** account
   starts a new review round without a push—other contributors should push a commit to
   trigger re-review.)*
3. **Owner tie-breaker (`**Decision:**`):** If a finding becomes `escalated` on round 2+,
   the repository owner can post a PR comment starting with `**Decision:**` stating the
   call. `gaffer` treats owner decisions as final and marks the finding `resolved`.

---

## 2. Customizing a repository

All customization is optional and always read from `main` (never PR head).

### `.github/gaffer.yml`

Single declarative configuration file validated by both CI and `gaffer doctor`:

```yaml
review:
  # Default is [antigravity, claude]. Add codex to opt in, or [claude] for public repos.
  backends: [antigravity, claude]

  # Optional 22x22 mascot badge in review headers:
  # off (default) | by-model | random |
  # film-owl | film-bot | film-cat | film-lantern |
  # soccer-bulldog | soccer-owl | soccer-bot | soccer-fox
  avatar: off

  # Extra globs promoted to high or demoted to light tier
  high_risk:
    - src/auth/*
    - migrations/*
  light:
    - generated/*

dependabot:
  # Auto-merge 0.x minor bumps (e.g. 0.84.0 -> 0.85.0) once review and all checks pass.
  # Set to false to hold 0.x minor bumps for a human.
  zero_minor_auto_merge: true

steward:
  tracker: auto              # auto (GitHub Issues default; Linear if secrets set) | github | linear
  backend: auto              # auto | antigravity | claude
  linear_team: ""            # required only for Linear
  linear_project: Codebase health
  review_marker: gaffer-review-data
  areas:
    - "Core API: src/"
    - "Docs & tooling: .github/, docs/"
```

### Additional optional repo hooks

- **`.github/review/instructions.md`** — Repo-specific rules appended to `gaffer`'s base
  review prompt (recommended way to add project standards without losing structured
  inline reviews).
- **`.github/review/prompt.md`** — Full prompt replacement (automatically keeps the
  model's `comment` verbatim without overriding custom sections).
- **`.github/review/tier.sh`** — Custom path → `high`/`normal`/`light` script.
- **`.github/steward/instructions.md` / `metrics.py`** — Extra steward guidance or custom
  JSON metrics hook.
- **Repository variables (no commit required):** `REVIEW_BACKEND` (`auto` | `antigravity`
  | `claude` | `codex`), `REVIEW_RUNNER`, `ANTIGRAVITY_RUNNER`, `CLAUDE_RUNNER`,
  `CODEX_RUNNER`, `STEWARD_RUNNER`, `DEPENDABOT_MERGE_RUNNER`, `CODEX_REVIEW_MODEL`.

---

## 3. Managing runners, logins, and TUI status

### Everyday runner commands

```bash
gaffer runner status              # Live status + queue depth + free disk space (25s shared cache)
gaffer runner status --watch      # Auto-refreshing live terminal pane
gaffer runner list                # All managed LaunchDaemons + GitHub status (no sudo needed)
gaffer runner prune               # Reclaim disk space immediately (auto-runs daily at 04:30)
gaffer runner remove <owner/repo> # Unload daemon, unregister on GitHub, remove local dir
```

### Refreshing per-Mac provider logins

```bash
gaffer auth agy       # Refresh Antigravity login under ci
gaffer auth claude    # Refresh Claude 1-year token under ci
gaffer auth codex     # Refresh Codex login under ci
```

### Zero-token TUI status widgets

- **Claude Code:** Live `AbovePrompt` status band (`gaffer plugins install --claude`, or
  `--replace-legacy` if upgrading from pitchside's legacy `tools/ci-runner/mod`). Restart
  Claude Code after installing.
- **Antigravity (`agy`):** Live CLI `statusLine` bar (`stack_with_default: true` in
  `~/.gemini/antigravity-cli/settings.json`, enabled automatically by
  `gaffer plugins install --agy`), plus `SessionStart` / `PreInvocation` hooks for the
  desktop App. Restart `agy` after installing.
- **Codex / tmux / SwiftBar:** Wire `gaffer runner status --short` (see
  [`docs/status.md`](status.md)).

---

## 4. Adding modules later

Add or refresh any module on an already-onboarded repo without dirtying your checkout:

```bash
gaffer enable steward                   # Opens a clean PR adding steward.yml
gaffer enable dependabot                # Opens PR with dependabot.yml + dependabot-merge.yml, creates labels, offers auth
gaffer enable --force review            # Refreshes review.yml/review-retry.yml to latest template (never overwrites AGENTS.md/gaffer.yml)
gaffer enable --local dependabot        # Writes files into working tree without opening a PR
```

---

## 5. Dependabot auto-merge & weekly steward

- **Dependabot auto-merge ([`docs/dependabot.md`](dependabot.md)):** Automatically
  squash-merges grouped minor/patch Dependabot PRs (including `0.x` minor bumps by
  default; opt out via `dependabot.zero_minor_auto_merge: false` in `.github/gaffer.yml`)
  once `review` and all CI checks pass. Intentionally **holds** major bumps (`1.x → 2.0`,
  `0.x → 1.0`), raw commit-SHA bumps, fork PRs, and PRs with human commits.
- **Weekly architecture steward ([`docs/steward.md`](steward.md)):** Runs once a week
  (Monday 15:00 UTC onward), reads merged PRs + their review findings, deep-reads one
  rotating codebase area, and posts a health report + up to 5 tracked `Debt` issues on
  GitHub Issues (zero-config) or Linear (opt-in).

---

## 6. Upgrading & rolling back

- **Upgrade the CLI:** `brew update && brew upgrade gaffer`
- **Workflow updates:** Callers pinned to `@v0` automatically pick up compatible `v0.x.y`
  improvements. To test a specific release before moving `@v0`, pin `@v0.x.y` or
  `@v0.x.y-rc1` in your caller workflow.
- **Rolling back:** Pin an earlier tag in your caller workflow (e.g. `@v0.5.0`), or for
  `meseer/gaffer` maintainers move the floating tag back per
  [`docs/review.md`](review.md#releasing-and-testing-candidates):
  `git tag -f v0 <older-tag>^{commit} && git push -f origin refs/tags/v0`.

---

## 7. Troubleshooting

| Symptom | Cause & fix |
|---|---|
| `gaffer doctor` fails or runner is offline | Run `gaffer doctor <owner/repo>` for exact check failures; inspect `/Users/ci/runners/<repo>/stderr.log`. |
| Dependabot PR says `claude=no token (Dependabot PR has no Actions secrets)` | On public repos (or hosted Claude), mirror the secret: `gaffer auth claude --dependabot <owner/repo>`. |
| Dependabot PR posts as `github-actions[bot]` instead of `gaffer[bot]` | Mirror the review App to Dependabot secrets (0 clicks): `gaffer auth app --dependabot <owner/repo>`. |
| Dependabot posts "labels don't exist" warning | Run `gaffer enable dependabot` (creates any missing labels in `.github/dependabot.yml`) or verify via `gaffer doctor`. |
| Replying to an inline review comment didn't re-run review | Post one top-level PR comment summarizing your replies (`F1`, `F2`, …) from the **repository owner's** account (inline replies don't trigger `issue_comment`, and comments from non-owners require a push to start a new round). |
| Claude Code doesn't show the gaffer runner bar | Run `gaffer plugins status`; if legacy pitchside plugin is kept, run `gaffer plugins install --claude --replace-legacy` and restart Claude Code. |
| Antigravity CLI doesn't show the runner bar | Run `gaffer plugins status`; if `CLI statusLine not enabled`, run `gaffer plugins install --agy` and restart `agy` (or check `/statusline` in `agy`). |
| Dependabot PR passed all checks but didn't auto-merge | Check if it's a major bump (or `0.x` minor bump with `dependabot.zero_minor_auto_merge: false`), raw SHA bump, has a human commit, or lacks `DEPENDABOT_APP_*` (`gaffer auth dependabot`). |
