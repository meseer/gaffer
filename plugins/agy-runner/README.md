# Antigravity runner status plugin (`gaffer-runner`)

Zero-token CI runner status plugin for Antigravity (`agy`).

- **`SessionStart`**: displays a compact one-line runner & disk status summary inline.
- **`PreInvocation` (`invocationNum == 0`)**: completely silent when healthy; shows a debounced warning banner inline only if any runner goes offline or free disk drops below 5 GB.
- **0 model tokens**: emits `metadata.user_markdown` with `systemMessage: ""`, so Antigravity renders the banner to you while sending nothing to the model.

## Install

### Recommended (automatic via `gaffer` CLI)

```bash
brew install meseer/tap/gaffer
gaffer plugins install --agy   # or `gaffer plugins install` (also run automatically by `gaffer onboard` / `gaffer runner add`)
```

### Manual (from a local clone)

1. Install `gaffer` on `PATH` (`brew install meseer/tap/gaffer`, or `go build -o /opt/homebrew/bin/gaffer ./cmd/gaffer`).
2. Symlink or copy this folder into `~/.gemini/config/plugins/gaffer-runner`:

   ```bash
   mkdir -p ~/.gemini/config/plugins
   ln -s /Users/<you>/projects/gaffer/plugins/agy-runner ~/.gemini/config/plugins/gaffer-runner
   ```
