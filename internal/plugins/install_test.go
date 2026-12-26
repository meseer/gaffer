package plugins

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallReplacesLegacyClaudePluginPreservesOtherSettingsAndLinksAgy(t *testing.T) {
	home := t.TempDir()
	claudeDir := filepath.Join(home, ".claude")
	geminiDir := filepath.Join(home, ".gemini")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(geminiDir, 0o755); err != nil {
		t.Fatal(err)
	}

	initialSettings := `{
  "env": {
    "CLAUDE_CODE_PLUGIN_DIRS": "/Users/me/projects/pitchside/tools/agent/mod:/Users/me/projects/pitchside/tools/ci-runner/mod",
    "CLAUDE_CODE_TMUX_TRUECOLOR": "1"
  },
  "model": "opus"
}
`
	settingsPath := filepath.Join(claudeDir, "settings.json")
	if err := os.WriteFile(settingsPath, []byte(initialSettings), 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := Install(Options{HomeDir: home, Out: &out}); err != nil {
		t.Fatalf("Install failed: %v", err)
	}

	// Verify Claude settings preserved unrelated keys & tools/agent/mod, and swapped tools/ci-runner/mod.
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("settings.json is invalid JSON: %v", err)
	}
	if got["model"] != "opus" {
		t.Fatalf("expected model=opus preserved, got %v", got["model"])
	}
	envMap := got["env"].(map[string]any)
	if envMap["CLAUDE_CODE_TMUX_TRUECOLOR"] != "1" {
		t.Fatalf("expected other env vars preserved")
	}
	wantClaudeDir := filepath.Join(home, ".local", "share", "gaffer", "plugins", ClaudePluginDirName)
	wantDirs := "/Users/me/projects/pitchside/tools/agent/mod:" + wantClaudeDir
	if envMap["CLAUDE_CODE_PLUGIN_DIRS"] != wantDirs {
		t.Fatalf("CLAUDE_CODE_PLUGIN_DIRS = %q, want %q", envMap["CLAUDE_CODE_PLUGIN_DIRS"], wantDirs)
	}
	if !strings.Contains(out.String(), "Replaced legacy") {
		t.Errorf("expected legacy replacement notice in output:\n%s", out.String())
	}

	// Verify extracted files exist and Agy hook script is executable.
	for _, rel := range []string{
		filepath.Join(wantClaudeDir, ".claude-plugin", "plugin.json"),
		filepath.Join(wantClaudeDir, "hooks", "register.tsx"),
		filepath.Join(wantClaudeDir, "types", "index.d.ts"),
	} {
		if _, err := os.Stat(rel); err != nil {
			t.Errorf("missing extracted Claude file %s: %v", rel, err)
		}
	}
	agyLink := filepath.Join(home, ".gemini", "config", "plugins", AgyPluginLinkName)
	target, err := os.Readlink(agyLink)
	if err != nil {
		t.Fatalf("expected Agy symlink at %s: %v", agyLink, err)
	}
	hookScript := filepath.Join(target, "scripts", "runner_hook.py")
	info, err := os.Stat(hookScript)
	if err != nil {
		t.Fatalf("missing extracted Agy hook script: %v", err)
	}
	if info.Mode()&0o111 == 0 {
		t.Errorf("expected %s to be executable, mode=%v", hookScript, info.Mode())
	}

	// Verify Status reports both installed.
	rep, err := Status(Options{HomeDir: home})
	if err != nil || !rep.ClaudeInstalled || !rep.AgyInstalled {
		t.Fatalf("unexpected Status after Install: %+v (err=%v)", rep, err)
	}

	// Verify Uninstall removes only gaffer's entry and preserves tools/agent/mod.
	if err := Uninstall(Options{HomeDir: home, Out: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Uninstall failed: %v", err)
	}
	raw2, _ := os.ReadFile(settingsPath)
	var got2 map[string]any
	_ = json.Unmarshal(raw2, &got2)
	if got2["env"].(map[string]any)["CLAUDE_CODE_PLUGIN_DIRS"] != "/Users/me/projects/pitchside/tools/agent/mod" {
		t.Fatalf("Uninstall did not preserve unrelated plugin: %v", got2["env"])
	}
	if _, err := os.Lstat(agyLink); !os.IsNotExist(err) {
		t.Fatalf("Uninstall did not remove Agy symlink")
	}
}
