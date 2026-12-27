# Engineering Standards

What every change to `gaffer` is held to. Each standard has a stable ID so PR review
findings cite concrete rules rather than `NONE`. Where `gaffer` already paid for a lesson
during PRs #1–#21, it is recorded under **Seen here**.

Standards apply to new and modified code. Leave touched code better than you found it
(`GEN-8`); leave unrelated code alone.

---

## GEN — General engineering

*Applies to:* every change.

- **GEN-1 Correct on every input.** Handle empty, single, many, missing, malformed, and
  boundary inputs explicitly. Failure behavior is chosen, not inherited.
- **GEN-2 Tested.** New logic ships with a test that fails without it; every bug fix ships
  with a regression test. Tests assert behavior, run offline, and pass with `-race` (Go).
- **GEN-3 Simple & necessary.** No speculative abstractions without two real callers; no
  dead code or unused flags.
- **GEN-4 In the right place.** Follow the layer and ownership tables in
  [`docs/architecture.md`](architecture.md). One source of truth per rule; if two runtimes
  (Python and Go) must enforce the same schema, pin them with a cross-check test.
  *Seen here:* avatar catalog parity test in `test_workflows.py` (#17).
- **GEN-5 General, not repo-specific.** Never hardcode a single caller repo name, user
  login, or workflow name inside reusable engine code. Repo-specific rules belong in
  `.github/gaffer.yml` or `.github/review/*`. *Seen here:* `default-tier.sh` vs
  `self-review.yml` `high_risk_globs` (#1).
- **GEN-6 Failures are visible and actionable.** Never silently swallow an error into a
  misleading success state. Error messages name the exact failure cause and the next
  command to fix it. *Seen here:* review failure comments naming Dependabot/fork secret
  withholding (#14); Dependabot secret mirroring warnings (#15, #20 F4).
- **GEN-7 Documented for the next reader.** Update `AGENTS.md`, `docs/architecture.md`,
  `docs/cli.md`, `docs/onboarding.md`, `docs/user-guide.md`, or add an ADR in `docs/adr/`
  in the same PR when behavior or design changes.
- **GEN-8 Leave touched code better.** Fix local defects in functions you already open
  without widening the PR into unrelated refactors.
- **GEN-9 Reviewable.** One clear purpose per PR; PR description states what changes for
  users and how it was verified. Signal authoring provider (branch prefix, hidden marker,
  or `Co-Authored-By:` trailer) so `gaffer` routes adversarial review properly.

---

## SEC — Security & isolation boundaries

*Applies to:* `.github/workflows/`, `actions/`, `modules/review/*_gate.py`,
`modules/dependabot/`, `internal/ghapp/`, `internal/macos/`, `internal/cli/auth.go`.

- **SEC-1 Strict read-only AI boundary.** AI jobs (`antigravity`, `claude`, `codex`,
  `fallback_*`) must never receive write GitHub tokens, `GAFFER_APP_PRIVATE_KEY`,
  `DEPENDABOT_APP_*`, or `secrets: inherit`. Use `persist-credentials: false`, strip
  `.claude/` from untrusted PR checkouts, and keep `PreToolUse` gates outside the
  workspace (`ADR-0002`). *Seen here:* #1, #9, #10.
- **SEC-2 Trust boundaries on GitHub data.**
  - Review rules, prompts, schemas, and `.github/gaffer.yml` are always checked out from
    the caller's `default_branch` (`main`), never from PR head.
  - Hidden review/steward markers are trusted only from `github-actions[bot]`, configured
    `GAFFER_BOT_LOGIN`, or the repository owner — never from arbitrary commenters.
  - Inline comments are attributed to `"reviewer"` only when **both** the author is
    trusted and the comment belongs to a marker-bearing review. *Seen here:* #17.
- **SEC-3 Never attach a self-hosted runner to a public repository.** Even with workflow
  approval enabled, a single approved fork PR can execute arbitrary commands under `ci`
  and read logins shared by private runners. `gaffer runner add` must refuse public repos
  unconditionally; self-hosted workflow jobs must guard `same_repo == 'true'`.
  *Seen here:* #11 F3 (`ADR-0002`).
- **SEC-4 Least-privilege App & token separation.** Keep the shared review App
  (`GAFFER_APP_*`) read-only on `Contents` and without `Workflows` permission. Use a
  separate per-repo merge App (`DEPENDABOT_APP_*`) for Dependabot auto-merge, keep its
  private key in memory only (never written to disk), and pre-select only the target repo
  on installation (`ADR-0004`). *Seen here:* #12 S1, #16, #17.
- **SEC-5 Secret hygiene in CLI & logs.** Pass secrets via stdin (never CLI argv), mask
  captured OAuth tokens before terminal output (including PTY-wrapped continuations),
  store local login/key files `0600` (`security -i` stdin `-X` on macOS Keychain), and
  SHA-pin third-party GitHub Actions (`actions/create-github-app-token`, `codeql-action`,
  etc.). *Seen here:* #9 S1–S3, #10, #16.
- **SEC-6 Fail-closed merge automation.** `modules/dependabot/merge.py` must reject fork
  PRs (`isCrossRepository`), human commits, raw commit-SHA bumps, range prefixes,
  non-semver versions, and major bumps (plus `0.x -> 0.y` minor bumps when
  `dependabot.zero_minor_auto_merge: false` is configured), and always merge with
  `--match-head-commit`. *Seen here:* #12 F2–F3.

---

## ORCH — Autonomous orchestration & idempotency

*Applies to:* `modules/review/`, `modules/steward/`, `modules/dependabot/`,
`internal/cli/{onboard,enable}.go`. *Inspired by:* Symphony, Cyrus, and Composio
orchestration principles.

- **ORCH-1 Deterministic control plane, reasoning harness only for judgment.** Code owns
  routing, tiering, cooldowns, diff-hunk validation, Markdown rendering, and all external
  writes. Models emit structured JSON and never invent formatting or execute writes
  (`ADR-0005`). *Seen here:* Gemini raw ```` ```text ```` blocks before `render.py` (#17).
- **ORCH-2 Workspace isolation & zero-touch user checkouts.** Scaffolding commands
  (`gaffer enable`, `gaffer onboard`) operate in a detached temporary `git worktree` off
  `origin/<default-branch>`, filter `.gitignore`d files via `git check-ignore --stdin -z`,
  and always clean up the worktree so the user's branch and WIP stay untouched
  (`ADR-0007`). *Seen here:* #18 F1.
- **ORCH-3 Safe re-entrancy & idempotency.** Repeating any CLI command or workflow run
  must never create duplicate PRs, duplicate inline review threads, duplicate labels, or
  duplicate steward issues:
  - `enableViaPR` reuses an existing open PR on `gaffer/enable-<modules>` (#18 F2).
  - `render.py` suppresses duplicate inline threads for finding IDs already in
    `prior-inline-ids.txt` (#17 F5).
  - `post.sh` aborts cleanly if PR head moved since the round started.
  - `steward/publish.py` validates all tracker metadata before performing any write (#12 F4).
- **ORCH-4 Bounded retries & explicit failure states.** Rate-limit retries are capped by
  explicit cooldown timestamps and retry limits (`quota.py`, `due.py`). If recording a
  cooldown itself fails, the verdict failure step must still run (`!cancelled()`).
  *Seen here:* #1 F2, #12 F1.

---

## COMPAT — Caller & upgrade compatibility

*Applies to:* `.github/workflows/*.yml`, `actions/*/action.yml`, `modules/gaffer_yml.py`,
`modules/review/{schema.json,context.sh,render.py,post.sh}`, `modules/steward/sources/`.

- **COMPAT-1 `@v0` workflows only grow.** New inputs and secrets on reusable workflows and
  composite actions must be optional with safe defaults so existing callers keep working
  without editing their workflow files. Every release tag built by `scripts/release.sh`
  must pin every internal `meseer/gaffer/actions/*` ref across **all** workflows.
  *Seen here:* #12 F1.
- **COMPAT-2 Custom repo prompts keep their contract.** Callers with a custom
  `.github/review/prompt.md` must keep `comment` rendered verbatim even when models also
  populate new structured fields in the default `schema.json`. *Seen here:* #17 F3.
- **COMPAT-3 Config schema parity across Python and Go.** `modules/gaffer_yml.py` and
  `internal/cli/doctor.go` (`ValidateGafferYML`) must accept and reject the exact same
  `.github/gaffer.yml` keys, types, and enum values, with line-numbered errors.
- **COMPAT-4 Read both legacy issue comments and PR Reviews.** Every consumer of review
  history or hidden `<!-- gaffer-review-data: ... -->` payloads (`context.sh`,
  `review-prepare`, `steward/sources/github.py`) must read both `issues/{n}/comments` and
  submitted `pulls/{n}/reviews`, sorted chronologically. *Seen here:* #17 F1.

---

## CLI — Ergonomics & unattended safety

*Applies to:* `cmd/gaffer/`, `internal/`. *Inspired by:* Warp and Gaffer zero-friction tenets.

- **CLI-1 Zero third-party Go dependencies & self-contained binary.** `go.mod` stays
  stdlib-only; templates and TUI plugins are embedded via `embed.FS` so `brew install
  meseer/tap/gaffer` works with no git clone (`ADR-0003`).
- **CLI-2 Flags accepted in any order + safe `--dry-run`.** Every command uses
  `parseFlagsAnyOrder` and supports `--dry-run` with zero mutations (no files, no `sudo`,
  no secrets, no browser launches). *Seen here:* #2 F1.
- **CLI-3 Interactive vs. unattended safety.**
  - Treat EOF (including `/dev/null` and Ctrl-D) as **No**, never Yes (#20 F2).
  - Never launch a browser flow under `--yes` without `--dry-run` (#20 F1).
  - Never overwrite repo-owned files (`AGENTS.md`, `CLAUDE.md`, `.github/gaffer.yml`,
    `.github/dependabot.yml`), even with `--force` (#2 F10).
- **CLI-4 Zero-duplicate, glanceable guidance.** Explain `sudo` commands before running
  them; show in-browser repo-scope instructions with a pauseable countdown before
  redirecting to GitHub App installation; skip prompts for runners, plugins, or secrets
  that are already healthy; keep colors purposeful and disable them on non-TTY /
  `NO_COLOR`. *Seen here:* #8, #17, #20.

---

## MOD — Engine runtime & plugins

*Applies to:* `modules/`, `plugins/`.

- **MOD-1 Python 3.9 stdlib-only.** Every `.py` file under `modules/` and `plugins/`
  declares `from __future__ import annotations`, uses stdlib only, and parses/runs cleanly
  on `/usr/bin/python3` (macOS 3.9). *Seen here:* #12 F4.
- **MOD-2 macOS + Linux shell portability.** Shell scripts pass `bash -n` and avoid
  GNU-only flags (`base64 -w0`, `sed -i ''`).
- **MOD-3 Zero-token ambient plugins.** TUI status plugins (`plugins/claude-runner/`,
  `plugins/agy-runner/`) must never consume LLM tokens (use `statusLine` +
  `metadata.user_markdown` with `systemMessage: ""` on Antigravity; `AbovePrompt` band on
  Claude Code) and must share `gaffer runner status`'s 25s cache so multiple open terminals
  never spam GitHub. *Seen here:* #3, #11.
- **MOD-4 Safe YAML generation & scanning.** Generated `.github/dependabot.yml` scopes
  `groups.actions` to `[minor, patch]`, skips non-PR workflows (`workflow_dispatch`-only,
  `schedule`-only) and custom Dependabot auto-merge workflows, handles quoted
  `"on":`/`'on':` keys and same-indent YAML lists, adopts existing `meseer/gaffer`
  workflows under any filename, and auto-creates missing GitHub labels. *Seen here:* #18 F3, #19.
- **MOD-5 Codex strict JSON Schema compatibility.** OpenAI's strict JSON Schema validator
  requires every declared property to appear in `required`. When adding optional fields to
  `modules/review/schema.json`, keep `actions/review-codex/action.yml`'s dynamic
  `required` expansion working and ensure `render.py` treats empty strings cleanly.
  *Seen here:* #17.
