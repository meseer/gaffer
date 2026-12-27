# ADR-0003: Zero-dependency Go CLI and zero-token ambient TUI status plugins

*Status: accepted — shipped in PR #2, #3, #7, #11 (`cmd/gaffer`, `internal/`, `plugins/`).*

## Context

Onboarding a new repository previously meant copying 3+ YAML files, manually downloading
`actions-runner`, writing LaunchDaemon XML plists, copying `.path` in the exact right
order, and configuring secrets by hand. Meanwhile, monitoring self-hosted runners from
Claude Code, Antigravity, and Codex needed to work without spending LLM tokens or
requiring a local clone of `meseer/gaffer`.

We evaluated Python, Node/TypeScript, Rust, and Go for the CLI:
- Python and Node suffer from version/venv/runtime drift across Macs and Linux hosts.
- Rust adds heavy compile times and cross-compilation friction for small CLI tooling.
- **Go** compiles to a single static binary per OS/arch with zero runtime dependencies,
  ships effortlessly via Homebrew (`meseer/homebrew-tap`), embeds all workflow templates
  and TUI plugins via `embed.FS`, and supports clean subprocess mocking (`executil.Runner`)
  with built-in `-race` testing.

## Decision

- Build `gaffer` in **Go using standard library only** (`go.mod` has zero external
  dependencies). Cross-compile `darwin/arm64`, `darwin/amd64`, and `linux/amd64` release
  tarballs + `SHA256SUMS.txt` on every semver tag via `.github/workflows/release-cli.yml`,
  distributed via `brew install meseer/tap/gaffer`.
- Embed all workflow/plist templates (`internal/templates/`) and TUI status plugins
  (`plugins/embed.go`) directly inside the binary so `gaffer` works with no repo clone.
- Power all TUI status integrations from one fast, zero-token command
  (`gaffer runner status --json|--short|--watch`) backed by a shared 25-second per-UID
  cache so multiple open agent terminals never duplicate GitHub API calls:
  - **Claude Code:** `AbovePrompt` status band polling `gaffer runner status --json`
    (zero model tokens).
  - **Antigravity:** CLI `statusLine` script (`plugins/agy-runner/scripts/statusline.py`,
    enabled with `stack_with_default: true` in `~/.gemini/antigravity-cli/settings.json`
    since `agy` CLI TUI does not render `metadata.user_markdown`) plus `SessionStart` +
    debounced `PreInvocation` hooks emitting `metadata.user_markdown` with
    `systemMessage: ""` for the desktop App (zero model tokens).
  - **Codex / universal:** `tmux` / SwiftBar / `--watch` using `--short`.
- Keep forge (`internal/gh`, `modules/steward/sources/`) and tracker
  (`modules/steward/trackers/`) behind clean package boundaries so non-GitHub forges
  (e.g. GitLab) and additional trackers can be added without rewriting core logic.

## Consequences

- `brew install meseer/tap/gaffer` installs the CLI, all templates, and all TUI status
  plugins in one shot with zero runtime dependencies.
- Ambient runner monitoring consumes zero LLM tokens and negligible GitHub API quota.
- Keeping `go.mod` dependency-free means small hand-written parsers (such as
  `ValidateGafferYML`) must be kept aligned with `modules/gaffer_yml.py` in both test
  suites (`COMPAT-3`; today only the avatar slug list is pinned cross-language in
  `test_workflows.py`, with shared parser fixtures as a future improvement).
