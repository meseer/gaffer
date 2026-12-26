# Antigravity runner status plugin (`gaffer-runner`)

Zero-token CI runner status plugin for Antigravity (`agy`).

- **`SessionStart`**: displays a compact one-line runner & disk status summary inline.
- **`PreInvocation` (`invocationNum == 0`)**: completely silent when healthy; shows a debounced warning banner inline only if any runner goes offline or free disk drops below 5 GB.
- **0 model tokens**: emits `metadata.user_markdown` with `systemMessage: ""`, so Antigravity renders the banner to you while sending nothing to the model.

## Install

1. Install `gaffer` on `PATH` (`go build -o /opt/homebrew/bin/gaffer ./cmd/gaffer`, or download a release tarball once tagged).
2. Symlink or copy this folder into `~/.gemini/config/plugins/gaffer-runner` (or register it in `~/.gemini/config/plugins.json`):

   ```bash
   mkdir -p ~/.gemini/config/plugins
   ln -s /Users/<you>/projects/gaffer/plugins/agy-runner ~/.gemini/config/plugins/gaffer-runner
   ```
