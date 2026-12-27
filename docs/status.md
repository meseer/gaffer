# Zero-Token CI Runner Status (Claude, Antigravity, Codex & Terminal)

`gaffer runner status` monitors all self-hosted GitHub Actions runners on your Mac (online/busy/offline, active workflow/job/PR, queue depth, and free disk space on `/System/Volumes/Data`) using a shared 25-second per-UID cache so multiple open agent sessions never duplicate GitHub API calls.

## Including legacy (non-gaffer) runners

All `gaffer`-managed LaunchDaemons (`/Library/LaunchDaemons/gaffer.runner.*.plist`) are discovered automatically. To include pre-existing runners (such as `pitchside`'s `ci-runner`), add `~/.config/gaffer/runners.json`:

```json
[
  { "repo": "meseer/pitchside", "name": "ci-runner" }
]
```

## CLI modes

```bash
gaffer runner status              # Summary line + table of all runners
gaffer runner status --short      # Compact one-liner (tmux / SwiftBar / shell prompt)
gaffer runner status --json       # Structured JSON (used by Claude & Antigravity plugins)
gaffer runner status --watch      # Live ANSI-colored terminal pane (30s refresh)
```

## Using with each AI coding agent (all 0 tokens)

| Agent | Integration | How it works |
|---|---|---|
| **Claude Code** | [`plugins/claude-runner/`](../plugins/claude-runner/README.md) | Live turquoise/yellow/red `AbovePrompt` band with clickable PR links and offline/low-disk toasts. Polls `gaffer runner status --json` every 30s (0 model tokens). |
| **Antigravity (`agy`)** | [`plugins/agy-runner/`](../plugins/agy-runner/README.md) | Live CLI `statusLine` (`stack_with_default: true` in `~/.gemini/antigravity-cli/settings.json`, enabled automatically by `gaffer plugins install --agy`) plus `SessionStart`/`PreInvocation` hooks (`metadata.user_markdown` with `systemMessage: ""`) for the desktop App (0 model tokens). |
| **Codex CLI (and universal live bar)** | `tmux` / Zellij / SwiftBar / `gaffer runner status --watch` | Codex does not expose custom UI plugin bands; run `gaffer runner status --short` in your tmux status bar or `gaffer runner status --watch` in a split pane for identical always-visible live status across Codex, Agy, and Claude. |

### tmux status bar example

```tmux
set -g status-interval 30
set -g status-right '#(gaffer runner status --short) | %H:%M'
```

### SwiftBar / xbar macOS menu bar example

Save as `gaffer-runner.30s.sh` (`chmod +x`):

```bash
#!/usr/bin/env bash
export PATH="/opt/homebrew/bin:$PATH"
line=$(gaffer runner status --short 2>/dev/null || echo "⚠ runner: gaffer unavailable")
echo "$line"
echo "---"
echo "Open terminal watch | bash=gaffer param1=runner param2=status param3=--watch terminal=true"
```
