# Claude Code runner status plugin (`gaffer-runner`)

Zero-token `AbovePrompt` status band for Claude Code showing live health of all self-hosted GitHub Actions runners monitored by `gaffer` (online/busy/offline, active workflow & clickable PR link, queue depth, and free disk space on `/System/Volumes/Data`).

## Install & migrating from `pitchside`'s band

### Recommended (automatic via `gaffer` CLI)

```bash
brew install meseer/tap/gaffer
gaffer plugins install --claude   # or `gaffer plugins install` (also run automatically by `gaffer onboard` / `gaffer runner add`)
```

This extracts the embedded plugin to `~/.local/share/gaffer/plugins/claude-runner`, updates `CLAUDE_CODE_PLUGIN_DIRS` in `~/.claude/settings.json` atomically (preserving unrelated plugins like `tools/agent/mod` and replacing any legacy `tools/ci-runner/mod`), and requires no local git clone of `meseer/gaffer`.

### Manual (from a local clone)

1. Install the `gaffer` CLI on `PATH` (`brew install meseer/tap/gaffer`, or `go build -o /opt/homebrew/bin/gaffer ./cmd/gaffer`).
2. **If you still have a non-gaffer runner (such as `pitchside`'s `ci-runner`), register it in `~/.config/gaffer/runners.json` first** so it stays visible once you add `gaffer` runners for other repos:

   ```json
   [
     { "repo": "meseer/pitchside", "name": "ci-runner" }
   ]
   ```

3. Update `CLAUDE_CODE_PLUGIN_DIRS` in `~/.claude/settings.json`: **append** this folder joined with `:` (preserving existing plugins such as `tools/agent/mod`), and **remove** any older `tools/ci-runner/mod` entry so you don't render two runner bands:

   ```json
   {
     "env": {
       "CLAUDE_CODE_PLUGIN_DIRS": "/Users/<you>/projects/pitchside/tools/agent/mod:/Users/<you>/projects/gaffer/plugins/claude-runner"
     }
   }
   ```

4. Restart interactive Claude Code sessions. Headless sessions ignore the band automatically (`!e.isInteractive`).

Because the plugin calls `gaffer runner status --json`, all open Claude, Antigravity, and terminal sessions share one per-UID 25-second cache (no duplicate GitHub API polling).

## Validate & test locally

> **Note:** GitHub Actions CI cannot run the `claude` CLI, so run both commands locally before pushing changes to `plugins/claude-runner/`:

```bash
claude plugin validate plugins/claude-runner
claude plugin test plugins/claude-runner
```
