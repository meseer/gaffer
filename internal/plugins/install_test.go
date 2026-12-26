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
  "hookCmd": "a && b < c > d",
  "bigId": 9007199254740993,
  "model": "opus"
}
`
	settingsPath := filepath.Join(claudeDir, "settings.json")
	if err := os.WriteFile(settingsPath, []byte(initialSettings), 0o644); err != nil {
		t.Fatal(err)
	}

	// F1: Automatic install must leave legacy tools/ci-runner/mod untouched and print instructions.
	var autoOut bytes.Buffer
	if err := Install(Options{HomeDir: home, Automatic: true, Out: &autoOut}); err != nil {
		t.Fatalf("Automatic Install failed: %v", err)
	}
	rawAuto, _ := os.ReadFile(settingsPath)
	if !strings.Contains(string(rawAuto), "tools/ci-runner/mod") {
		t.Fatalf("Automatic Install should have preserved legacy plugin, got:\n%s", string(rawAuto))
	}
	if !strings.Contains(autoOut.String(), "runners.json") {
		t.Errorf("Automatic Install should explain how to migrate via runners.json:\n%s", autoOut.String())
	}

	// F1: Explicit install without runners.json also leaves legacy untouched.
	var noCfgOut bytes.Buffer
	if err := Install(Options{HomeDir: home, OnlyClaude: true, Out: &noCfgOut}); err != nil {
		t.Fatalf("Explicit Install without runners.json failed: %v", err)
	}
	rawNoCfg, _ := os.ReadFile(settingsPath)
	if !strings.Contains(string(rawNoCfg), "tools/ci-runner/mod") {
		t.Fatalf("Explicit Install without runners.json should preserve legacy plugin")
	}

	// Once ~/.config/gaffer/runners.json lists a runner, explicit Install swaps legacy cleanly.
	cfgDir := filepath.Join(home, ".config", "gaffer")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "runners.json"), []byte(`[{"repo":"meseer/pitchside","name":"pitchside-ci"}]`), 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := Install(Options{HomeDir: home, Out: &out}); err != nil {
		t.Fatalf("Install failed: %v", err)
	}

	// Verify Claude settings preserved unrelated keys, hookCmd (no \u0026 escaping), bigId, and swapped legacy.
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `\u0026`) || !strings.Contains(string(raw), `"a && b < c > d"`) {
		t.Fatalf("S1: settings.json HTML-escaped hookCmd:\n%s", string(raw))
	}
	if !strings.Contains(string(raw), "9007199254740993") {
		t.Fatalf("S1: settings.json rounded large integer:\n%s", string(raw))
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

func TestUpdateClaudeSettingsPreservesSymlinkAndHandlesNullJSON(t *testing.T) {
	home := t.TempDir()
	dotfilesDir := filepath.Join(home, "dotfiles")
	claudeDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(dotfilesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	realSettings := filepath.Join(dotfilesDir, "settings.json")
	if err := os.WriteFile(realSettings, []byte("null\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkSettings := filepath.Join(claudeDir, "settings.json")
	if err := os.Symlink(realSettings, linkSettings); err != nil {
		t.Fatal(err)
	}

	if _, err := updateClaudeSettings(linkSettings, "/tmp/gaffer/plugins/claude-runner", false); err != nil {
		t.Fatalf("updateClaudeSettings on symlinked null file failed: %v", err)
	}
	info, err := os.Lstat(linkSettings)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("S1: expected %s to remain a symlink after update", linkSettings)
	}
	raw, err := os.ReadFile(realSettings)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "/tmp/gaffer/plugins/claude-runner") {
		t.Fatalf("S1: expected symlink target to be updated, got:\n%s", string(raw))
	}
}
