# Claude Code runner status plugin (`gaffer-runner`)

Zero-token `AbovePrompt` status band for Claude Code showing live health of all self-hosted GitHub Actions runners monitored by `gaffer` (online/busy/offline, active workflow & clickable PR link, queue depth, and free disk space on `/System/Volumes/Data`).

## Install

1. Install the `gaffer` CLI on `PATH` (e.g. `go build -o /opt/homebrew/bin/gaffer ./cmd/gaffer`).
2. Add this folder to `CLAUDE_CODE_PLUGIN_DIRS` in `~/.claude/settings.json`:

   ```json
   {
     "env": {
       "CLAUDE_CODE_PLUGIN_DIRS": "/Users/<you>/projects/gaffer/plugins/claude-runner"
     }
   }
   ```

3. Restart interactive Claude Code sessions. Headless sessions ignore the band automatically (`!e.isInteractive`).

Because the plugin calls `gaffer runner status --json`, all open Claude, Antigravity, and terminal sessions share one 25-second cache file (no duplicate GitHub API polling).

## Validate & test

```bash
claude plugin validate plugins/claude-runner
claude plugin test plugins/claude-runner
```
