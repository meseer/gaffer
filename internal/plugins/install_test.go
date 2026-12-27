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
	statusLineScript := filepath.Join(target, "scripts", "statusline.py")
	slInfo, err := os.Stat(statusLineScript)
	if err != nil {
		t.Fatalf("missing extracted Agy statusline script: %v", err)
	}
	if slInfo.Mode()&0o111 == 0 {
		t.Errorf("expected %s to be executable, mode=%v", statusLineScript, slInfo.Mode())
	}

	// Verify Agy CLI settings.json has statusLine configured and enabled.
	agySettings := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
	agyRaw, err := os.ReadFile(agySettings)
	if err != nil {
		t.Fatalf("expected Agy settings.json at %s: %v", agySettings, err)
	}
	var agyGot map[string]any
	if err := json.Unmarshal(agyRaw, &agyGot); err != nil {
		t.Fatalf("Agy settings.json invalid JSON: %v", err)
	}
	sl, _ := agyGot["statusLine"].(map[string]any)
	if sl == nil || sl["type"] != "command" || sl["enabled"] != true || sl["stack_with_default"] != true || sl["command"] != shellQuoteIfNeeded(statusLineScript) {
		t.Fatalf("unexpected Agy statusLine after Install: %#v", sl)
	}

	// Verify Status reports both installed and Agy statusLine active.
	rep, err := Status(Options{HomeDir: home})
	if err != nil || !rep.ClaudeInstalled || !rep.AgyInstalled || !rep.AgyStatusLineActive {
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
	agyRaw2, _ := os.ReadFile(agySettings)
	var agyGot2 map[string]any
	_ = json.Unmarshal(agyRaw2, &agyGot2)
	if _, stillHas := agyGot2["statusLine"]; stillHas {
		t.Fatalf("Uninstall did not clear gaffer statusLine from Agy settings.json: %#v", agyGot2)
	}
}

func TestAgyInstallEnablesDisabledStatusLinePreservesSettingsAndCustomCommands(t *testing.T) {
	home := t.TempDir()
	agyCLIDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(agyCLIDir, 0o755); err != nil {
		t.Fatal(err)
	}
	agySettings := filepath.Join(agyCLIDir, "settings.json")
	initial := `{
  "colorScheme": "dark",
  "permissions": {
    "allow": ["command(a && b < c)"]
  },
  "bigId": 9007199254740993,
  "statusLine": {
    "type": "",
    "command": "",
    "enabled": false
  }
}
`
	if err := os.WriteFile(agySettings, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	// Dry-run makes zero mutations.
	var dryOut bytes.Buffer
	if err := Install(Options{HomeDir: home, OnlyAgy: true, DryRun: true, Out: &dryOut}); err != nil {
		t.Fatalf("DryRun Install failed: %v", err)
	}
	afterDry, _ := os.ReadFile(agySettings)
	if string(afterDry) != initial {
		t.Fatalf("DryRun modified %s:\n%s", agySettings, string(afterDry))
	}

	// Real install enables statusLine and preserves unrelated settings, HTML chars, big ints, and 0600 perms.
	var out bytes.Buffer
	if err := Install(Options{HomeDir: home, OnlyAgy: true, Out: &out}); err != nil {
		t.Fatalf("Install --agy failed: %v", err)
	}
	info, err := os.Stat(agySettings)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("expected 0600 perms preserved on %s, got %o", agySettings, info.Mode().Perm())
	}
	raw, _ := os.ReadFile(agySettings)
	if strings.Contains(string(raw), `\u0026`) || !strings.Contains(string(raw), `"command(a && b < c)"`) {
		t.Fatalf("Agy settings.json HTML-escaped permissions:\n%s", string(raw))
	}
	if !strings.Contains(string(raw), "9007199254740993") {
		t.Fatalf("Agy settings.json rounded large int:\n%s", string(raw))
	}

	// If user disables gaffer's statusLine and adds padding, Status reports not active and re-install re-enables while keeping padding.
	var cur map[string]any
	_ = json.Unmarshal(raw, &cur)
	sl := cur["statusLine"].(map[string]any)
	sl["enabled"] = false
	sl["padding"] = 1
	disabledBytes, _ := json.MarshalIndent(cur, "", "  ")
	if err := os.WriteFile(agySettings, disabledBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	repDisabled, err := Status(Options{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if !repDisabled.AgyHookInstalled || repDisabled.AgyStatusLineActive || repDisabled.AgyInstalled {
		t.Fatalf("expected AgyHookInstalled=true, AgyStatusLineActive=false, AgyInstalled=false when disabled; got %+v", repDisabled)
	}

	// F2: Automatic install must leave a deliberately disabled gaffer statusLine off.
	var autoDisabledOut bytes.Buffer
	if err := Install(Options{HomeDir: home, OnlyAgy: true, Automatic: true, Out: &autoDisabledOut}); err != nil {
		t.Fatalf("Automatic re-install failed: %v", err)
	}
	if !strings.Contains(autoDisabledOut.String(), "Kept disabled Antigravity CLI statusLine") {
		t.Errorf("expected kept-disabled notice on automatic install:\n%s", autoDisabledOut.String())
	}
	rawAfterAuto, _ := os.ReadFile(agySettings)
	var afterAuto map[string]any
	_ = json.Unmarshal(rawAfterAuto, &afterAuto)
	if afterAuto["statusLine"].(map[string]any)["enabled"] != false {
		t.Fatalf("F2: Automatic install turned deliberately disabled statusLine back on: %#v", afterAuto["statusLine"])
	}

	// Explicit install re-enables statusLine and preserves user padding=1.
	if err := Install(Options{HomeDir: home, OnlyAgy: true, Out: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Re-install failed: %v", err)
	}
	rawRe, _ := os.ReadFile(agySettings)
	var reGot map[string]any
	_ = json.Unmarshal(rawRe, &reGot)
	reSL := reGot["statusLine"].(map[string]any)
	if reSL["enabled"] != true || reSL["padding"] != float64(1) || reSL["stack_with_default"] != true {
		t.Fatalf("expected re-install to re-enable statusLine and keep padding=1, got %#v", reSL)
	}

	// F3: A disabled custom statusLine must not be reported as a healthy/active install.
	disabledCustom := `{"colorScheme":"dark","statusLine":{"type":"command","command":"~/my-status.sh","enabled":false}}`
	if err := os.WriteFile(agySettings, []byte(disabledCustom), 0o600); err != nil {
		t.Fatal(err)
	}
	repDisabledCustom, err := Status(Options{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if !repDisabledCustom.AgyHookInstalled || !repDisabledCustom.AgyCustomStatusLine || repDisabledCustom.AgyCustomStatusLineEnabled || repDisabledCustom.AgyInstalled {
		t.Fatalf("F3: expected disabled custom statusLine not to be marked installed; got %+v", repDisabledCustom)
	}

	// Custom non-gaffer statusLine must never be clobbered on Install or Uninstall.
	custom := `{"colorScheme":"dark","statusLine":{"type":"command","command":"~/my-status.sh","enabled":true}}`
	if err := os.WriteFile(agySettings, []byte(custom), 0o600); err != nil {
		t.Fatal(err)
	}
	var customOut bytes.Buffer
	if err := Install(Options{HomeDir: home, OnlyAgy: true, Out: &customOut}); err != nil {
		t.Fatalf("Install with custom statusLine failed: %v", err)
	}
	if !strings.Contains(customOut.String(), "Kept existing custom statusLine") {
		t.Errorf("expected custom statusLine preservation notice:\n%s", customOut.String())
	}
	rawCustom, _ := os.ReadFile(agySettings)
	if !strings.Contains(string(rawCustom), "~/my-status.sh") {
		t.Fatalf("Install overwrote custom statusLine:\n%s", string(rawCustom))
	}
	repCustom, err := Status(Options{HomeDir: home})
	if err != nil || !repCustom.AgyInstalled || !repCustom.AgyCustomStatusLine || !repCustom.AgyCustomStatusLineEnabled {
		t.Fatalf("expected AgyInstalled=true, AgyCustomStatusLine=true, AgyCustomStatusLineEnabled=true; got %+v (err=%v)", repCustom, err)
	}
	if err := Uninstall(Options{HomeDir: home, Out: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Uninstall with custom statusLine failed: %v", err)
	}
	rawAfterUninstall, _ := os.ReadFile(agySettings)
	if !strings.Contains(string(rawAfterUninstall), "~/my-status.sh") {
		t.Fatalf("Uninstall clobbered custom statusLine:\n%s", string(rawAfterUninstall))
	}
}

func TestAgyInstallPreservesCompoundStatusLineCommandsContainingGaffer(t *testing.T) {
	home := t.TempDir()
	agyCLIDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(agyCLIDir, 0o755); err != nil {
		t.Fatal(err)
	}
	agySettings := filepath.Join(agyCLIDir, "settings.json")
	canonicalScript := agyStatusLineScriptPath(filepath.Join(dataDirFor(home), AgyPluginDirName))

	// F1: Any compound command combining a user script/pipe with gaffer must be treated as custom.
	compoundCommands := []string{
		"~/my-status.sh; gaffer runner status --short",
		"~/my-status.sh && " + canonicalScript,
		"gaffer runner status --short | sed 's/idle/ok/'",
		"$(gaffer runner status --short)",
	}
	for _, cmd := range compoundCommands {
		if isGafferAgyStatusLineCommand(cmd, canonicalScript) {
			t.Fatalf("F1: compound command %q must not be classified as gaffer-owned", cmd)
		}
		payload, _ := json.Marshal(map[string]any{
			"statusLine": map[string]any{
				"type":    "command",
				"command": cmd,
				"enabled": true,
			},
		})
		if err := os.WriteFile(agySettings, payload, 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := Install(Options{HomeDir: home, OnlyAgy: true, Out: &out}); err != nil {
			t.Fatalf("Install failed for %q: %v", cmd, err)
		}
		if !strings.Contains(out.String(), "Kept existing custom statusLine") {
			t.Errorf("F1: expected custom notice for %q:\n%s", cmd, out.String())
		}
		rawAfterInstall, _ := os.ReadFile(agySettings)
		var gotInstall map[string]any
		_ = json.Unmarshal(rawAfterInstall, &gotInstall)
		if gotInstall["statusLine"].(map[string]any)["command"] != cmd {
			t.Fatalf("F1: Install overwrote compound command %q -> %#v", cmd, gotInstall["statusLine"])
		}
		if err := Uninstall(Options{HomeDir: home, Out: &bytes.Buffer{}}); err != nil {
			t.Fatalf("Uninstall failed for %q: %v", cmd, err)
		}
		rawAfterUninstall, _ := os.ReadFile(agySettings)
		var gotUninstall map[string]any
		_ = json.Unmarshal(rawAfterUninstall, &gotUninstall)
		if gotUninstall["statusLine"] == nil || gotUninstall["statusLine"].(map[string]any)["command"] != cmd {
			t.Fatalf("F1: Uninstall destroyed compound command %q -> %#v", cmd, gotUninstall["statusLine"])
		}
	}

	// Plain `gaffer runner status --short` (no shell chaining) is still recognized as gaffer-owned.
	if !isGafferAgyStatusLineCommand("gaffer runner status --short --cache-ttl 30s", canonicalScript) {
		t.Fatalf("expected plain gaffer runner status invocation to be recognized as gaffer-owned")
	}
}

func TestAgyInstallHandlesSpacesInHomeAndSymlinkedSettings(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "Jane Doe")
	dotfiles := filepath.Join(base, "dotfiles")
	agyCLIDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(dotfiles, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(agyCLIDir, 0o755); err != nil {
		t.Fatal(err)
	}
	realSettings := filepath.Join(dotfiles, "agy-settings.json")
	if err := os.WriteFile(realSettings, []byte("null\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkSettings := filepath.Join(agyCLIDir, "settings.json")
	if err := os.Symlink(realSettings, linkSettings); err != nil {
		t.Fatal(err)
	}

	if err := Install(Options{HomeDir: home, OnlyAgy: true, Out: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Install with spaces + symlink failed: %v", err)
	}
	info, err := os.Lstat(linkSettings)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected %s to remain a symlink", linkSettings)
	}
	raw, _ := os.ReadFile(realSettings)
	var got map[string]any
	_ = json.Unmarshal(raw, &got)
	sl := got["statusLine"].(map[string]any)
	cmd, _ := sl["command"].(string)
	if !strings.HasPrefix(cmd, "'") || !strings.HasSuffix(cmd, "'") {
		t.Fatalf("expected path with space to be single-quoted, got %q", cmd)
	}
	rep, err := Status(Options{HomeDir: home})
	if err != nil || !rep.AgyInstalled || !rep.AgyStatusLineActive {
		t.Fatalf("expected quoted command to pass Status, got %+v (err=%v)", rep, err)
	}
	if err := Uninstall(Options{HomeDir: home, Out: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Uninstall with spaces + symlink failed: %v", err)
	}
	raw2, _ := os.ReadFile(realSettings)
	var got2 map[string]any
	_ = json.Unmarshal(raw2, &got2)
	if _, ok := got2["statusLine"]; ok {
		t.Fatalf("expected quoted gaffer statusLine to be removed on Uninstall, got %#v", got2)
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
