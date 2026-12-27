# `internal/` — Go CLI Instructions

Read root [`AGENTS.md`](../AGENTS.md), [`docs/architecture.md`](../docs/architecture.md),
and [`docs/standards.md`](../docs/standards.md) first.

## Package map

| Package | Owns |
|---|---|
| `internal/cli/` | Command dispatch (`root.go`), `onboard`, `enable`, `dependabot_gen`, `auth`, `runner`, `runner_status`, `plugins`, `doctor` |
| `internal/gh/` | Thin `gh` CLI wrapper (repos, runners, variables, secrets, Dependabot secrets, labels) — the forge seam |
| `internal/ghapp/` | 1-click GitHub App Manifest HTTP flow (`manifest.go`) and credential storage (`store.go`, Keychain / `0600` file) |
| `internal/macos/` | Headless `ci` user LaunchDaemon runner lifecycle (`runner.go`), daily disk prune (`prune.go`), per-Mac reviewer logins (`logins.go`) |
| `internal/plugins/` | Embedded TUI status plugin extractor and atomic settings updater for Claude Code & Antigravity |
| `internal/status/` | Multi-runner status aggregation, 25s per-UID file cache, and terminal/JSON formatting |
| `internal/templates/` | `embed.FS` workflow, config, LaunchDaemon, and prune templates |
| `internal/executil/` | Subprocess `Runner` interface (`OSRunner`) so all CLI logic is unit-testable without real `gh`/`sudo` |
| `internal/term/` | TTY-aware ANSI color helpers (`NO_COLOR` / non-TTY safe) |

## Invariants & sharp edges

- **Zero external dependencies (`CLI-1`):** Standard library only; never add entries to `go.mod`.
- **Flags in any order (`CLI-2`):** Always use `parseFlagsAnyOrder(fs, args)` so trailing flags like `gaffer runner remove owner/repo --dry-run` work.
- **Unattended & EOF safety (`CLI-3`):**
  - Never treat EOF (`err != nil && line == ""`) as Yes — including `/dev/null`, which passes `ModeCharDevice` on Unix (`seen in #20 F2`).
  - Never launch a browser flow under `--yes` without `--dry-run` (`seen in #20 F1`).
  - Pass `ctx` through interactive secret readers so Ctrl-C cancels cleanly (`seen in #15 F3`).
- **Clean-worktree scaffolding (`ORCH-2`):** `enable` and `onboard` auto-PR inside a detached temporary `git worktree` off `origin/<default-branch>`, drop `.gitignore`d files via `git check-ignore --stdin -z` before staging, and reuse an existing open PR on `gaffer/enable-<modules>` instead of opening duplicates (`seen in #18 F1–F2`). A replaced workflow's references are updated in the same PR (`replaced_refs.go`).
- **Secret & App hygiene (`SEC-3`, `SEC-5`):**
  - Explain every `sudo` command before invoking it; pass passwords/tokens via stdin, never argv.
  - Mask `sk-ant-oat01-...` tokens before writing to terminal scrollback.
  - Per-repo Dependabot merge App PEMs stay in memory only and are never persisted to Keychain or disk.
  - `gaffer runner add` refuses public repositories unconditionally.
- **macOS `LaunchDaemon` rules (`ADR-0002`):** Never use `./svc.sh` (it creates a `LaunchAgent`). Run `./config.sh` first, *then* copy `.path`/`.env` and `bin/runsvc.sh`, and set `UserName=ci`, `HOME=/Users/ci`, `ACTIONS_RUNNER_SVC=1` in the plist. Never run `sudo -u ci cp` from a cwd `ci` cannot traverse without `cd /Users/ci`.
- **Test with `-race`:** Always run `go vet ./... && go test -count=1 -race ./...`. Any test that runs `http.Server` or goroutines (like `internal/ghapp`) must synchronize via channels, not shared variables.
