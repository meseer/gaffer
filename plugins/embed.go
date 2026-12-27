package plugins

import "embed"

// Assets embeds the runtime files for gaffer's zero-token Claude Code and
// Antigravity runner status plugins so `gaffer plugins install` works even when
// installed via Homebrew with no local git clone of meseer/gaffer.
//
//go:embed all:claude-runner/.claude-plugin claude-runner/hooks/hooks.json claude-runner/hooks/register.tsx claude-runner/types/index.d.ts
//go:embed agy-runner/plugin.json agy-runner/hooks.json agy-runner/scripts/runner_hook.py agy-runner/scripts/statusline.py
var Assets embed.FS
