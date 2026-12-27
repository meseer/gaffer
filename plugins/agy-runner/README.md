# Antigravity runner status plugin (`gaffer-runner`)

Zero-token CI runner status plugin for Antigravity (`agy` CLI and desktop App).

- **Antigravity CLI (`agy`) `statusLine`:** `gaffer plugins install --agy` configures and enables `statusLine` (`stack_with_default: true`) in `~/.gemini/antigravity-cli/settings.json` running `scripts/statusline.py`, giving an always-visible live runner & disk status bar at 0 model tokens (existing custom `statusLine` commands are preserved untouched).
- **Desktop App hooks (`SessionStart` / `PreInvocation`):** emits `metadata.user_markdown` with `systemMessage: ""` for an inline session banner and debounced offline/low-disk alerts at 0 model tokens.

## Install

### Recommended (automatic via `gaffer` CLI)

```bash
brew install meseer/tap/gaffer
gaffer plugins install --agy   # or `gaffer plugins install` (also run automatically by `gaffer onboard` / `gaffer runner add`)
```

Restart interactive `agy` sessions to see the live status bar.

### Manual (from a local clone)

1. Install `gaffer` on `PATH` (`brew install meseer/tap/gaffer`, or `go build -o /opt/homebrew/bin/gaffer ./cmd/gaffer`).
2. Symlink or copy this folder into `~/.gemini/config/plugins/gaffer-runner`:

   ```bash
   mkdir -p ~/.gemini/config/plugins
   ln -s /Users/<you>/projects/gaffer/plugins/agy-runner ~/.gemini/config/plugins/gaffer-runner
   ```
3. Enable `statusLine` in `~/.gemini/antigravity-cli/settings.json`:

   ```json
   "statusLine": {
     "type": "command",
     "command": "/Users/<you>/projects/gaffer/plugins/agy-runner/scripts/statusline.py",
     "enabled": true,
     "stack_with_default": true
   }
   ```
