# Gaffer — Agent & Maintainer Instructions

`gaffer` is a shared SDLC automation framework: reusable GitHub Actions workflows
(`review`, `steward`, `dependabot`), zero-dependency Python/Bash engines (`modules/`),
zero-token TUI runner status plugins (`plugins/`), and a single-binary Go onboarding
CLI (`cmd/gaffer`, `internal/`).

Every AI coding agent works from these `AGENTS.md` files. Claude Code reads `CLAUDE.md`,
so every `CLAUDE.md` holds only `@AGENTS.md` (enforced in `test_workflows.py`). Keep
every `AGENTS.md` under 24,000 bytes so Antigravity never truncates it; move long
reference material into `docs/` and link it.

Read the scoped instructions before changing a subsystem:
- [`internal/AGENTS.md`](internal/AGENTS.md) — Go CLI, GitHub App manifest/Keychain, macOS LaunchDaemon runners, auto-PR scaffolding.
- [`modules/AGENTS.md`](modules/AGENTS.md) — Python 3.9 stdlib-only engines, Bash wrappers, JSON schemas, security gates.

Core engineering references beside this file:
- [`docs/architecture.md`](docs/architecture.md) — component map, layer & security boundaries, "Where does it go?" table.
- [`docs/standards.md`](docs/standards.md) — numbered engineering standards (`GEN-*`, `SEC-*`, `ORCH-*`, `COMPAT-*`, `CLI-*`, `MOD-*`) with lessons learned.
- [`docs/adr/`](docs/adr/README.md) — Architecture Decision Records explaining *why* contested choices were made.

User-facing guides:
- [`docs/onboarding.md`](docs/onboarding.md) — setting up a Mac runner and onboarding private or public repositories.
- [`docs/user-guide.md`](docs/user-guide.md) — day-to-day usage, `.github/gaffer.yml`, avatars, runners, Dependabot, upgrades.

---

## Core tenets

1. **Simplicity & minimal onboarding friction:** Every capability works out of the box
   with sensible defaults, zero required config files, and zero leftover manual steps.
   Customization and opt-outs exist when needed, never as a prerequisite.
2. **Safe defaults & strict read-only AI boundaries:** Model jobs run read-only over the
   checkout with zero write tokens or App private keys; deterministic non-AI steps own
   all GitHub/Linear writes, formatting, and safety checks. Self-hosted runners are
   unconditionally refused on public repositories.
3. **Smooth autonomous workflows:** Every workflow and CLI command is idempotent,
   re-entrant, zero-token in ambient surfaces (status bars, watchers), and fails visibly
   with the exact next command.

## Standing rules

- **Never break callers pinned to `@v0`.** New workflow inputs, secrets, and
  `.github/gaffer.yml` keys must be optional with safe defaults (`COMPAT-1`).
- **Keep `.github/gaffer.yml` validation in sync.** `modules/gaffer_yml.py` (Python) and
  `internal/cli/doctor.go` (Go) should accept and reject the same strict schema; change
  both together and add matching test cases in both suites (currently the avatar slug
  catalog is cross-language test-pinned in `test_workflows.py`; `COMPAT-3`).
- **Python 3.9 stdlib-only under `modules/` and `plugins/`.** Every `.py` file declares
  `from __future__ import annotations`, imports only stdlib, and passes `/usr/bin/python3`
  (macOS system Python 3.9) (`MOD-1`).
- **Zero third-party Go modules.** `go.mod` stays stdlib-only so `gaffer` compiles
  anywhere as a single static binary (`CLI-1`).
- **Update docs & ADRs in the same PR.** When a change alters architecture, flags,
  workflow contracts, or settles a non-obvious design trade-off, update the relevant doc
  and add/update an ADR in `docs/adr/` (`GEN-7`).
- **Leave touched code better than you found it**, and leave unrelated code alone
  (`GEN-8`).

## Pull request review & shipping

Every PR on `meseer/gaffer` is reviewed automatically by the released `@v0` engine via
`.github/workflows/self-review.yml` (`review` commit status).

1. **Work on a branch or git worktree**, never directly on `main`.
2. **Signal the authoring provider** so `gaffer` routes the review adversarially to a
   different provider: use a provider branch prefix (`claude/...`, `agy/...`,
   `codex/...`), a hidden marker in the PR body (`<!-- author: claude -->`,
   `<!-- author: antigravity -->`), or a `Co-Authored-By:` trailer (`Co-Authored-By:`
   trailers are explicitly allowed in this repo).
3. **Verify locally before opening or pushing:**
   ```bash
   go vet ./... && go test -count=1 -race ./...
   /usr/bin/python3 -m unittest discover -s modules/review/tests -v
   /usr/bin/python3 -m unittest discover -s modules/steward/tests -v
   /usr/bin/python3 -m unittest discover -s modules/dependabot/tests -v
   /usr/bin/python3 -m unittest discover -s plugins/agy-runner/tests -v
   bash -n modules/review/*.sh scripts/*.sh
   jq -e . modules/review/schema.json >/dev/null
   ruby -ryaml -e 'Dir.glob("{.github/workflows/*.yml,actions/*/action.yml}").each { |f| YAML.safe_load(File.read(f), aliases: true) }'
   ```
4. **Wait for `review`, CI, and CodeQL to finish** before merging or declaring a PR done.
   Never merge while `review` is red (`failure`/`error`) or `pending`.
5. **Address every open finding** (`blocking`, `issue`, `question`) and reply in **one PR
   comment** covering each finding ID (`F1`, `F2`, …) with what changed (or why you
   disagree) so the next review round has full context. Never start an agent reply with
   `**Decision:**` (reserved for the repository owner).
6. **Releasing:** Tag releases via `scripts/release.sh v0.X.Y --move-major --push` (which
   pins every internal `meseer/gaffer/actions/*` ref on a detached tag commit) and update
   `meseer/homebrew-tap` (`Formula/gaffer.rb`) from `SHA256SUMS.txt` whenever Go CLI or
   embedded plugin code changed.
