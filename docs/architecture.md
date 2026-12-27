# Architecture

How `gaffer`'s workflows, actions, engine modules, Go CLI, and TUI plugins fit together,
where new code belongs, and which boundaries must not be crossed. If the code and this
document disagree, fix whichever one is wrong in the same PR.

---

## System overview

`gaffer` separates **deterministic orchestration** (context gathering, routing, rendering,
GitHub/Linear writes, policy checks) from **read-only AI reasoning** (Antigravity, Claude,
Codex):

```text
Caller repo (.github/workflows/*.yml @v0)
   │
   ▼
Reusable workflows (.github/workflows/{review,review-retry,steward,dependabot-merge}.yml)
   │
   ├── Trusted API/Prepare jobs ──▶ actions/{github-token,review-prepare,steward-due,steward-gather}
   │     (read main rules, build diff/context, detect author, check cooldowns)
   │
   ├── Isolated AI Model jobs   ──▶ actions/{review,steward}-{antigravity,claude,codex}
   │     (READ-ONLY checkout at head, ZERO write tokens, ZERO App keys, external PreToolUse gates)
   │
   └── Trusted Write/Verdict    ──▶ actions/{review-verdict,steward-publish,dependabot-merge}
         (render.py diff validation, PR Review API + fallback, commit status, issues/merge)

Local developer Mac
   ├── gaffer CLI (cmd/gaffer + internal/*)
   │     ├── onboard / enable ──▶ detached git worktree ──▶ auto-PR + missing GitHub labels
   │     ├── runner add/prune ──▶ LaunchDaemons under headless `ci` user (/Library/LaunchDaemons)
   │     ├── auth app/dependabot ──▶ 1-click GitHub App Manifest (localhost callback + browser countdown)
   │     ├── auth agy/claude/codex ──▶ 0600 per-Mac login files under ~ci
   │     └── runner status ──▶ 25s per-UID cache ──▶ TUI plugins (Claude Code, Antigravity, tmux)
   └── plugins/{claude-runner,agy-runner} (embedded in CLI binary via plugins/embed.go, 0 LLM tokens)
```

---

## Layer & security boundaries

### 1. Workflow job isolation (`ADR-0002`)

| Job class | Permissions | Secrets received | Checkout |
|---|---|---|---|
| **Prepare / Gather** (`context`, `due`, `gather`) | `contents: read`, `pull-requests: read`, `issues: read`, `statuses: write` (review) / `actions: read` (steward) | `GAFFER_APP_*` (for bot login / status), plus `LINEAR_STEWARD_*` (`due`, `gather`) and `CLOUDFLARE_ANALYTICS_TOKEN` (`gather`) | Sparse checkout of `default_branch` (`main`) for review; full `default_branch` checkout for `steward-gather` — never PR code |
| **AI Reviewers / Analysts** (`antigravity`, `claude`, `codex`, `fallback_*`) | `antigravity`, `codex`, `fallback_local`: `contents: read` only; `claude`, `fallback_claude`: `contents: read`, `id-token: write` (and `pull-requests: read` in `review.yml`), declared statically on any runner | **Never** `GAFFER_APP_PRIVATE_KEY` or `DEPENDABOT_APP_*`; optional `CLAUDE_CODE_OAUTH_TOKEN` on `claude` jobs only; self-hosted runs use `persist-credentials: false` and pass no `github_token` in local mode | PR head (or `git archive HEAD` for Codex), `.claude/` stripped, external `PreToolUse` gates |
| **Verdict / Publish** (`report`, `publish`) | `pull-requests: write`, `issues: write`, `statuses: write` | `GAFFER_APP_*` (downscoped via `actions/github-token`), optional `LINEAR_STEWARD_*` | None (reads artifact `diff.patch` / `prior-inline-ids.txt` only) |
| **Dependabot Merge** (`merge`) | `actions: read`, `contents: read`, `pull-requests: read`, `checks: read`, `statuses: read` | `DEPENDABOT_APP_*` or `DEPENDABOT_MERGE_TOKEN` (used only for `gh pr merge`) | **None** — runs on isolated `ubuntu-latest` by default |

### 2. Go CLI package dependencies (`internal/`)

Dependencies flow strictly downward:

| Package | May import |
|---|---|
| `cmd/gaffer` | `internal/cli` |
| `internal/cli` | `executil`, `gh`, `ghapp`, `macos`, `plugins`, `status`, `templates`, `term` |
| `internal/status` | `executil`, `gh`, `macos`, `term` |
| `internal/macos` | `executil`, `gh`, `templates`, `term` |
| `internal/gh`, `internal/ghapp`, `internal/plugins` | `executil`, `term`, `plugins` (embedded assets) |
| `internal/executil`, `internal/templates`, `internal/term` | Go standard library only |

### 3. Engine modules (`modules/`)

- `modules/gaffer_yml.py` is the single Python parser for `.github/gaffer.yml`, shared by
  both `modules/review/config.py` and `modules/steward/config.py`.
- `modules/providers/` holds provider-agnostic logic shared across review and steward
  (`models.json`, `author.py`, `claude_parse.py`, `limit.py`, `codex_quota.py`).
- `modules/steward/sources/` isolates forge reads (`github.py`) and
  `modules/steward/trackers/` isolates issue-tracker writes (`base.py`, `github.py`,
  `linear.py`) so future forges (e.g. GitLab) or trackers drop in cleanly without
  touching `gather.py` or `publish.py`.

---

## Where does it go?

| You are adding… | Put it in… | Because |
|---|---|---|
| A new CLI command or flag | `internal/cli/` (parsing via `parseFlagsAnyOrder`) | Keeps CLI UX, dry-run, and test doubles uniform |
| A new GitHub API call in the CLI | `internal/gh/gh.go` | Single forge seam; keeps `gh` invocations testable via `executil.Runner` |
| A new `.github/gaffer.yml` option | `modules/gaffer_yml.py`, `modules/<mod>/config.py`, **and** `internal/cli/doctor.go` (`ValidateGafferYML`) | Strict validation must agree between CI and `gaffer doctor` (`COMPAT-3`) |
| A new model tier or provider model | `modules/providers/models.json` | Single source of truth for review & steward tiers |
| A new review output field or formatting tweak | `modules/review/schema.json`, `modules/review/prompt-base.md`, and `modules/review/render.py` | Rendering is deterministic in code; never ask models to hand-format Markdown (`ADR-0005`) |
| A new caller workflow template | `internal/templates/files/*.tmpl` (embedded in Go binary) | Installed CLI users have no clone of `meseer/gaffer` |
| A new TUI status plugin or hook | `plugins/<client>-runner/` (embedded via `plugins/embed.go`) and `internal/plugins/install.go` | Zero-token, self-contained in the Homebrew binary (`ADR-0003`) |
| A workflow contract or security invariant check | `modules/review/tests/test_workflows.py` | Fails CI before a regression reaches `@v0` |
| A non-obvious design trade-off | `docs/adr/NNNN-<slug>.md` + index row in `docs/adr/README.md` | Stops future contributors and agents from re-litigating settled decisions |

---

## Building blocks that already exist

Before writing a new helper, check these first:
- **Subprocess execution (Go):** `executil.Runner` (`internal/executil/exec.go`) — inject stubs in tests; `OSRunner.Output` forces `NO_COLOR=1` so JSON parsing never breaks on ANSI codes.
- **GitHub App token minting (Actions):** `actions/github-token` — SHA-pinned `actions/create-github-app-token`, downscopes permissions per job, and gracefully falls back to `GITHUB_TOKEN` on failure.
- **GitHub App creation & storage (CLI):** `ghapp.CreateViaManifest` (`internal/ghapp/manifest.go`) with CSRF `state`, `suggested_target_id`/`repository_ids[]`, and 6s browser countdown; `ghapp.DefaultStore` (`internal/ghapp/store.go`) using macOS Keychain (`security -i` stdin `-X`) or `0600` file on Linux.
- **Clean-worktree PR creation (CLI):** `App.enableViaPR` + `filterGitIgnored` (`internal/cli/enable.go`).
- **Runner label matching (CLI):** `checkReviewRunnerMatch` (`internal/cli/doctor.go`) — shared by `doctor` and `onboard`.
- **Deterministic review rendering & diff-hunk validation:** `modules/review/render.py` (`parse_diff_right_hunks`, `can_inline`, `render_review`).
- **Multi-page `gh api --paginate` JSON parsing (Python):** `_load_json_array` (`modules/steward/sources/github.py`) and `jq -s 'add // []'` in shell scripts.
- **Release tagging & ref pinning:** `scripts/release.sh` — pins every `meseer/gaffer/actions/*@v0` reference in every `.github/workflows/*.yml` on a detached release commit before tagging.
