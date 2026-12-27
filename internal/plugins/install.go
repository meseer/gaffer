package plugins

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/meseer/gaffer/internal/executil"
	"github.com/meseer/gaffer/internal/term"
	embeddedplugins "github.com/meseer/gaffer/plugins"
)

const (
	ClaudePluginDirName = "claude-runner"
	AgyPluginDirName    = "agy-runner"
	AgyPluginLinkName   = "gaffer-runner"
)

// Options controls where TUI status plugins are installed and which clients to configure.
type Options struct {
	HomeDir       string // default: os.UserHomeDir()
	OnlyClaude    bool
	OnlyAgy       bool
	Automatic     bool // true when called automatically from `runner add` or `onboard`
	ReplaceLegacy bool // allow replacing legacy tools/ci-runner/mod even without runners.json
	DryRun        bool
	Out           io.Writer
	Exec          executil.Runner
}

// StatusReport summarizes local TUI status plugin installation state.
type StatusReport struct {
	DataDir                    string
	ClaudeDetected             bool
	ClaudeInstalled            bool
	ClaudeLegacyKept           bool
	AgyDetected                bool
	AgyInstalled               bool
	AgyHookInstalled           bool
	AgyStatusLineActive        bool
	AgyCustomStatusLine        bool
	AgyCustomStatusLineEnabled bool
}

func resolveHome(home string) (string, error) {
	if home != "" {
		return home, nil
	}
	return os.UserHomeDir()
}

func dataDirFor(home string) string {
	return filepath.Join(home, ".local", "share", "gaffer", "plugins")
}

func claudeSettingsPath(home string) string {
	return filepath.Join(home, ".claude", "settings.json")
}

func agySettingsPath(home string) string {
	return filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
}

func agyPluginPath(home string) string {
	return filepath.Join(home, ".gemini", "config", "plugins", AgyPluginLinkName)
}

func agyStatusLineScriptPath(agyDest string) string {
	return filepath.Join(agyDest, "scripts", "statusline.py")
}

func runnersConfigPath(home string) string {
	return filepath.Join(home, ".config", "gaffer", "runners.json")
}

func hasConfiguredRunners(home string) bool {
	raw, err := os.ReadFile(runnersConfigPath(home))
	if err != nil {
		return false
	}
	var entries []map[string]any
	if err := json.Unmarshal(raw, &entries); err != nil {
		return false
	}
	return len(entries) > 0
}

func findLegacyClaudePlugin(settingsPath string) string {
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return ""
	}
	envMap, _ := m["env"].(map[string]any)
	dirs, _ := envMap["CLAUDE_CODE_PLUGIN_DIRS"].(string)
	for _, part := range strings.Split(dirs, ":") {
		p := strings.TrimSpace(part)
		if isLegacyCIRunnerPluginPath(p) {
			return p
		}
	}
	return ""
}

func findCustomAgyStatusLine(settingsPath, scriptPath string) string {
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return ""
	}
	sl, _ := m["statusLine"].(map[string]any)
	if sl == nil {
		return ""
	}
	cmd, _ := sl["command"].(string)
	cmd = strings.TrimSpace(cmd)
	if cmd == "" || isGafferAgyStatusLineCommand(cmd, scriptPath) {
		return ""
	}
	return cmd
}

func isDisabledGafferAgyStatusLine(settingsPath, scriptPath string) bool {
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		return false
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return false
	}
	sl, _ := m["statusLine"].(map[string]any)
	if sl == nil {
		return false
	}
	cmd, _ := sl["command"].(string)
	cmd = strings.TrimSpace(cmd)
	if !isGafferAgyStatusLineCommand(cmd, scriptPath) {
		return false
	}
	enabled, _ := sl["enabled"].(bool)
	return !enabled
}

func hasClient(home, dirName, binName string, execRunner executil.Runner) bool {
	if _, err := os.Stat(filepath.Join(home, dirName)); err == nil {
		return true
	}
	if execRunner != nil {
		if _, err := execRunner.LookPath(binName); err == nil {
			return true
		}
	}
	return false
}

// Install extracts embedded status plugins and wires up Claude Code and/or Antigravity.
func Install(opts Options) error {
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	st := term.ForWriter(out)
	home, err := resolveHome(opts.HomeDir)
	if err != nil {
		return fmt.Errorf("resolve home directory: %w", err)
	}

	wantClaude := opts.OnlyClaude || (!opts.OnlyAgy && hasClient(home, ".claude", "claude", opts.Exec))
	wantAgy := opts.OnlyAgy || (!opts.OnlyClaude && hasClient(home, ".gemini", "agy", opts.Exec))

	if !wantClaude && !wantAgy {
		fmt.Fprintf(out, "%s Neither Claude Code (~/.claude) nor Antigravity (~/.gemini) detected; pass --claude or --agy to install explicitly.\n", st.Dim("info"))
		return nil
	}

	baseDir := dataDirFor(home)
	claudeDest := filepath.Join(baseDir, ClaudePluginDirName)
	agyDest := filepath.Join(baseDir, AgyPluginDirName)

	if wantClaude {
		settingsPath := claudeSettingsPath(home)
		legacy := findLegacyClaudePlugin(settingsPath)
		if legacy != "" && (opts.Automatic || (!opts.ReplaceLegacy && !hasConfiguredRunners(home))) {
			fmt.Fprintf(out, "%s Kept existing legacy Claude plugin (%s) in %s so non-gaffer runners stay visible.\n",
				st.Yellow("!"), legacy, settingsPath)
			fmt.Fprintf(out, "  %s To switch to gaffer's multi-runner band:\n", st.Dim("How to switch:"))
			fmt.Fprintf(out, "    1. Add non-gaffer runners to %s (see docs/status.md)\n", runnersConfigPath(home))
			fmt.Fprintf(out, "    2. Run `gaffer plugins install --claude` (or `--replace-legacy` if no legacy runners remain)\n")
		} else if opts.DryRun {
			fmt.Fprintf(out, "%s Would extract Claude status plugin to %s and update %s\n", st.Dim("[dry-run]"), claudeDest, settingsPath)
		} else {
			if err := extractSubtree(ClaudePluginDirName, claudeDest); err != nil {
				return fmt.Errorf("extract claude-runner plugin: %w", err)
			}
			replacedLegacy, err := updateClaudeSettings(settingsPath, claudeDest, false)
			if err != nil {
				return fmt.Errorf("update %s: %w", settingsPath, err)
			}
			fmt.Fprintf(out, "%s Claude Code status plugin installed (%s)\n", st.Green("✓"), claudeDest)
			if replacedLegacy != "" {
				fmt.Fprintf(out, "  %s Replaced legacy %s in CLAUDE_CODE_PLUGIN_DIRS\n", st.Yellow("!"), replacedLegacy)
			}
			fmt.Fprintf(out, "  %s Restart interactive Claude Code sessions to see the live runner band.\n", st.Dim("Note:"))
		}
	}

	if wantAgy {
		linkPath := agyPluginPath(home)
		agySettings := agySettingsPath(home)
		agyScript := agyStatusLineScriptPath(agyDest)
		if opts.DryRun {
			if custom := findCustomAgyStatusLine(agySettings, agyScript); custom != "" {
				fmt.Fprintf(out, "%s Would extract Antigravity status plugin to %s, link %s, and keep existing custom statusLine (%s) in %s\n",
					st.Dim("[dry-run]"), agyDest, linkPath, custom, agySettings)
			} else if opts.Automatic && isDisabledGafferAgyStatusLine(agySettings, agyScript) {
				fmt.Fprintf(out, "%s Would extract Antigravity status plugin to %s, link %s, and keep disabled statusLine in %s\n",
					st.Dim("[dry-run]"), agyDest, linkPath, agySettings)
			} else {
				fmt.Fprintf(out, "%s Would extract Antigravity status plugin to %s, link %s, and enable statusLine in %s\n",
					st.Dim("[dry-run]"), agyDest, linkPath, agySettings)
			}
		} else {
			if err := extractSubtree(AgyPluginDirName, agyDest); err != nil {
				return fmt.Errorf("extract agy-runner plugin: %w", err)
			}
			if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
				return fmt.Errorf("create %s: %w", filepath.Dir(linkPath), err)
			}
			// Replace an existing symlink cleanly; refuse to clobber a hand-created directory.
			if info, err := os.Lstat(linkPath); err == nil {
				if info.Mode()&os.ModeSymlink != 0 {
					_ = os.Remove(linkPath)
				} else {
					return fmt.Errorf("%s already exists as a non-symlink directory; remove it by hand (e.g. rm -rf %s) and re-run", linkPath, linkPath)
				}
			}
			if err := os.Symlink(agyDest, linkPath); err != nil {
				return fmt.Errorf("symlink %s -> %s: %w", linkPath, agyDest, err)
			}
			res, err := updateAgySettings(agySettings, agyScript, false, opts.Automatic)
			if err != nil {
				return fmt.Errorf("update %s: %w", agySettings, err)
			}
			fmt.Fprintf(out, "%s Antigravity status plugin installed (%s -> %s)\n", st.Green("✓"), linkPath, agyDest)
			if res.PreservedCustom != "" {
				fmt.Fprintf(out, "  %s Kept existing custom statusLine (%s) in %s.\n", st.Yellow("!"), res.PreservedCustom, agySettings)
				fmt.Fprintf(out, "  %s Include `gaffer runner status --short` in your statusLine script to show CI runners alongside it.\n", st.Dim("Tip:"))
			} else if res.KeptDisabled {
				fmt.Fprintf(out, "  %s Kept disabled Antigravity CLI statusLine in %s.\n", st.Yellow("!"), agySettings)
				fmt.Fprintf(out, "  %s Run `gaffer plugins install --agy` to re-enable it.\n", st.Dim("Tip:"))
			} else if res.Enabled {
				fmt.Fprintf(out, "%s Antigravity CLI statusLine enabled in %s\n", st.Green("✓"), agySettings)
				fmt.Fprintf(out, "  %s Restart interactive agy sessions to see the live runner bar.\n", st.Dim("Note:"))
			}
		}
	}

	fmt.Fprintf(out, "  %s For Codex or any shell/tmux status bar, use: gaffer runner status --short\n", st.Dim("Tip:"))
	return nil
}

// Uninstall removes gaffer's TUI status plugin registrations and extracted files.
func Uninstall(opts Options) error {
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	st := term.ForWriter(out)
	home, err := resolveHome(opts.HomeDir)
	if err != nil {
		return err
	}
	baseDir := dataDirFor(home)
	claudeDest := filepath.Join(baseDir, ClaudePluginDirName)
	agyDest := filepath.Join(baseDir, AgyPluginDirName)
	settingsPath := claudeSettingsPath(home)
	agySettings := agySettingsPath(home)
	agyScript := agyStatusLineScriptPath(agyDest)
	linkPath := agyPluginPath(home)

	if opts.DryRun {
		fmt.Fprintf(out, "%s Would remove gaffer plugin from %s, clear gaffer statusLine in %s, unlink %s, and delete %s\n",
			st.Dim("[dry-run]"), settingsPath, agySettings, linkPath, baseDir)
		return nil
	}

	if _, err := os.Stat(settingsPath); err == nil {
		if _, err := updateClaudeSettings(settingsPath, claudeDest, true); err != nil {
			return fmt.Errorf("update %s: %w", settingsPath, err)
		}
		fmt.Fprintf(out, "%s Removed gaffer-runner from %s\n", st.Green("✓"), settingsPath)
	}
	if _, err := os.Stat(agySettings); err == nil {
		res, err := updateAgySettings(agySettings, agyScript, true, false)
		if err != nil {
			return fmt.Errorf("update %s: %w", agySettings, err)
		}
		if res.Removed {
			fmt.Fprintf(out, "%s Removed gaffer statusLine from %s\n", st.Green("✓"), agySettings)
		}
	}
	if info, err := os.Lstat(linkPath); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if err := os.Remove(linkPath); err != nil {
			return fmt.Errorf("remove %s: %w", linkPath, err)
		}
		fmt.Fprintf(out, "%s Removed %s\n", st.Green("✓"), linkPath)
	}
	if err := os.RemoveAll(baseDir); err != nil {
		return fmt.Errorf("remove %s: %w", baseDir, err)
	}
	return nil
}

// Status reports whether the Claude Code and Antigravity status plugins are installed.
func Status(opts Options) (StatusReport, error) {
	home, err := resolveHome(opts.HomeDir)
	if err != nil {
		return StatusReport{}, err
	}
	rep := StatusReport{
		DataDir:        dataDirFor(home),
		ClaudeDetected: hasClient(home, ".claude", "claude", opts.Exec),
		AgyDetected:    hasClient(home, ".gemini", "agy", opts.Exec),
	}
	if raw, err := os.ReadFile(claudeSettingsPath(home)); err == nil {
		var m map[string]any
		if json.Unmarshal(raw, &m) == nil {
			if envMap, ok := m["env"].(map[string]any); ok {
				if dirs, ok := envMap["CLAUDE_CODE_PLUGIN_DIRS"].(string); ok {
					for _, part := range strings.Split(dirs, ":") {
						p := strings.TrimSpace(part)
						if isGafferClaudePluginPath(p, filepath.Join(rep.DataDir, ClaudePluginDirName)) {
							if _, statErr := os.Stat(p); statErr == nil {
								rep.ClaudeInstalled = true
								break
							}
						}
					}
				}
			}
		}
	}
	if !rep.ClaudeInstalled && findLegacyClaudePlugin(claudeSettingsPath(home)) != "" {
		rep.ClaudeLegacyKept = true
	}
	if target, err := os.Readlink(agyPluginPath(home)); err == nil {
		if _, statErr := os.Stat(target); statErr == nil {
			rep.AgyHookInstalled = true
		}
	} else if info, err := os.Stat(agyPluginPath(home)); err == nil && info.IsDir() {
		rep.AgyHookInstalled = true
	}

	agyScript := agyStatusLineScriptPath(filepath.Join(rep.DataDir, AgyPluginDirName))
	if raw, err := os.ReadFile(agySettingsPath(home)); err == nil {
		var m map[string]any
		if json.Unmarshal(raw, &m) == nil {
			if sl, ok := m["statusLine"].(map[string]any); ok {
				cmd, _ := sl["command"].(string)
				cmd = strings.TrimSpace(cmd)
				enabled, _ := sl["enabled"].(bool)
				if cmd != "" {
					if isGafferAgyStatusLineCommand(cmd, agyScript) {
						if enabled && gafferStatusLineCommandExists(cmd) {
							rep.AgyStatusLineActive = true
						}
					} else {
						rep.AgyCustomStatusLine = true
						rep.AgyCustomStatusLineEnabled = enabled
					}
				}
			}
		}
	}
	rep.AgyInstalled = rep.AgyHookInstalled && (rep.AgyStatusLineActive || rep.AgyCustomStatusLineEnabled)
	return rep, nil
}

func extractSubtree(srcRoot, dstRoot string) error {
	parent := filepath.Dir(dstRoot)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	staging, err := os.MkdirTemp(parent, "."+filepath.Base(dstRoot)+".staging-*")
	if err != nil {
		return err
	}
	cleanupStaging := true
	defer func() {
		if cleanupStaging {
			_ = os.RemoveAll(staging)
		}
	}()

	err = fs.WalkDir(embeddedplugins.Assets, srcRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil {
			return err
		}
		target := staging
		if rel != "." {
			target = filepath.Join(staging, rel)
		}
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := embeddedplugins.Assets.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		mode := fs.FileMode(0o644)
		if strings.HasSuffix(target, ".py") || strings.HasSuffix(target, ".sh") {
			mode = 0o755
		}
		return os.WriteFile(target, data, mode)
	})
	if err != nil {
		return err
	}
	if err := os.Chmod(staging, 0o755); err != nil {
		return err
	}

	backup := ""
	if _, statErr := os.Lstat(dstRoot); statErr == nil {
		backup = fmt.Sprintf("%s.backup-%d", dstRoot, os.Getpid())
		_ = os.RemoveAll(backup)
		if err := os.Rename(dstRoot, backup); err != nil {
			return err
		}
	}
	if err := os.Rename(staging, dstRoot); err != nil {
		if backup != "" {
			_ = os.Rename(backup, dstRoot)
		}
		return err
	}
	cleanupStaging = false
	if backup != "" {
		_ = os.RemoveAll(backup)
	}
	return nil
}

func isGafferClaudePluginPath(p, canonical string) bool {
	clean := filepath.Clean(p)
	if clean == filepath.Clean(canonical) {
		return true
	}
	return strings.HasSuffix(clean, filepath.Join("gaffer", "plugins", ClaudePluginDirName))
}

func isLegacyCIRunnerPluginPath(p string) bool {
	clean := filepath.Clean(p)
	return strings.HasSuffix(clean, filepath.Join("tools", "ci-runner", "mod"))
}

func shellQuoteIfNeeded(p string) string {
	if p == "" {
		return "''"
	}
	safe := true
	for _, r := range p {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '/' || r == '.' || r == '_' || r == '-') {
			safe = false
			break
		}
	}
	if safe {
		return p
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

// splitShellTokens splits a simple shell command into argv tokens while respecting
// single and double quotes. It returns ok=false if the command contains unclosed
// quotes or any unquoted shell control/chaining/redirection/expansion metacharacters
// (so compound commands like `~/my-status.sh; gaffer runner status --short` are
// never misclassified as gaffer-owned).
func splitShellTokens(cmd string) ([]string, bool) {
	var tokens []string
	var cur strings.Builder
	inToken := false
	inSingle := false
	inDouble := false

	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if inSingle {
			if c == '\'' {
				inSingle = false
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		if inDouble {
			switch c {
			case '"':
				inDouble = false
			case '\\':
				if i+1 >= len(cmd) {
					return nil, false
				}
				i++
				cur.WriteByte(cmd[i])
			case '$', '`':
				return nil, false
			default:
				cur.WriteByte(c)
			}
			continue
		}

		switch c {
		case ' ', '\t':
			if inToken {
				tokens = append(tokens, cur.String())
				cur.Reset()
				inToken = false
			}
		case '\'':
			inSingle = true
			inToken = true
		case '"':
			inDouble = true
			inToken = true
		case '\\':
			if i+1 >= len(cmd) {
				return nil, false
			}
			i++
			cur.WriteByte(cmd[i])
			inToken = true
		case ';', '&', '|', '>', '<', '`', '$', '(', ')', '\n', '\r':
			return nil, false
		default:
			cur.WriteByte(c)
			inToken = true
		}
	}
	if inSingle || inDouble {
		return nil, false
	}
	if inToken {
		tokens = append(tokens, cur.String())
	}
	return tokens, true
}

func isGafferAgyStatusLineCommand(cmd, canonicalScript string) bool {
	tokens, ok := splitShellTokens(strings.TrimSpace(cmd))
	if !ok || len(tokens) == 0 {
		return false
	}
	if len(tokens) == 1 {
		clean := filepath.Clean(tokens[0])
		if canonicalScript != "" && clean == filepath.Clean(canonicalScript) {
			return true
		}
		gafferSuffix := filepath.Join("gaffer", "plugins", AgyPluginDirName, "scripts", "statusline.py")
		pluginSuffix := filepath.Join("plugins", AgyPluginDirName, "scripts", "statusline.py")
		return clean == gafferSuffix ||
			strings.HasSuffix(clean, string(filepath.Separator)+gafferSuffix) ||
			clean == pluginSuffix ||
			strings.HasSuffix(clean, string(filepath.Separator)+pluginSuffix)
	}
	return len(tokens) >= 3 &&
		filepath.Base(tokens[0]) == "gaffer" &&
		tokens[1] == "runner" &&
		tokens[2] == "status"
}

func gafferStatusLineCommandExists(cmd string) bool {
	tokens, ok := splitShellTokens(strings.TrimSpace(cmd))
	if !ok || len(tokens) == 0 {
		return false
	}
	if len(tokens) >= 3 && filepath.Base(tokens[0]) == "gaffer" && tokens[1] == "runner" && tokens[2] == "status" {
		return true
	}
	if len(tokens) != 1 {
		return false
	}
	info, err := os.Stat(tokens[0])
	return err == nil && !info.IsDir()
}

func readSettingsJSON(settingsPath string) (map[string]any, string, fs.FileMode, error) {
	targetPath := settingsPath
	if resolved, err := filepath.EvalSymlinks(settingsPath); err == nil {
		targetPath = resolved
	}
	settings := map[string]any{}
	fileMode := fs.FileMode(0o600)
	if info, err := os.Stat(targetPath); err == nil {
		fileMode = info.Mode().Perm()
	}
	if raw, err := os.ReadFile(targetPath); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&settings); err != nil {
			return nil, "", 0, fmt.Errorf("parse JSON in %s: %w", settingsPath, err)
		}
		if settings == nil {
			settings = map[string]any{}
		}
	}
	return settings, targetPath, fileMode, nil
}

func writeSettingsJSONAtomic(targetPath string, fileMode fs.FileMode, settings map[string]any) error {
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(settings); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(targetPath), "settings-*.json.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(tmpPath, fileMode); err != nil {
		os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		os.Remove(tmpPath)
		return err
	}
	return nil
}

type agyStatusLineUpdate struct {
	Enabled         bool
	Removed         bool
	KeptDisabled    bool
	PreservedCustom string
}

// updateAgySettings preserves all existing settings in ~/.gemini/antigravity-cli/settings.json
// and configures/enables statusLine atomically. If a user already configured an unrelated custom
// statusLine command, it is left untouched on both install and uninstall. During automatic
// installs (e.g. from `gaffer runner add`), a deliberately disabled gaffer statusLine is left off.
func updateAgySettings(settingsPath, scriptPath string, removeOnly, automatic bool) (agyStatusLineUpdate, error) {
	settings, targetPath, fileMode, err := readSettingsJSON(settingsPath)
	if err != nil {
		return agyStatusLineUpdate{}, err
	}

	sl, _ := settings["statusLine"].(map[string]any)
	existingCmd := ""
	if sl != nil {
		existingCmd, _ = sl["command"].(string)
		existingCmd = strings.TrimSpace(existingCmd)
	}

	if removeOnly {
		if existingCmd == "" || !isGafferAgyStatusLineCommand(existingCmd, scriptPath) {
			return agyStatusLineUpdate{PreservedCustom: existingCmd}, nil
		}
		delete(settings, "statusLine")
		if err := writeSettingsJSONAtomic(targetPath, fileMode, settings); err != nil {
			return agyStatusLineUpdate{}, err
		}
		return agyStatusLineUpdate{Removed: true}, nil
	}

	if existingCmd != "" && !isGafferAgyStatusLineCommand(existingCmd, scriptPath) {
		return agyStatusLineUpdate{PreservedCustom: existingCmd}, nil
	}

	if automatic && sl != nil && existingCmd != "" {
		if enabled, _ := sl["enabled"].(bool); !enabled {
			return agyStatusLineUpdate{KeptDisabled: true}, nil
		}
	}

	updated := map[string]any{}
	if sl != nil && existingCmd != "" {
		for k, v := range sl {
			updated[k] = v
		}
	}
	updated["type"] = "command"
	updated["command"] = shellQuoteIfNeeded(scriptPath)
	updated["enabled"] = true
	if _, hasStack := updated["stack_with_default"]; !hasStack {
		updated["stack_with_default"] = true
	}
	settings["statusLine"] = updated

	if err := writeSettingsJSONAtomic(targetPath, fileMode, settings); err != nil {
		return agyStatusLineUpdate{}, err
	}
	return agyStatusLineUpdate{Enabled: true}, nil
}

// updateClaudeSettings preserves all existing settings in ~/.claude/settings.json and
// updates env.CLAUDE_CODE_PLUGIN_DIRS atomically. If settingsPath is a symlink (e.g. into
// a dotfiles repo), the symlink target is updated in place so the link is preserved.
func updateClaudeSettings(settingsPath, pluginDir string, removeOnly bool) (string, error) {
	settings, targetPath, fileMode, err := readSettingsJSON(settingsPath)
	if err != nil {
		return "", err
	}

	envMap, _ := settings["env"].(map[string]any)
	if envMap == nil {
		if removeOnly {
			return "", nil
		}
		envMap = map[string]any{}
		settings["env"] = envMap
	}

	existingRaw, _ := envMap["CLAUDE_CODE_PLUGIN_DIRS"].(string)
	var kept []string
	seen := map[string]bool{}
	replacedLegacy := ""
	inserted := false

	for _, part := range strings.Split(existingRaw, ":") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		if isGafferClaudePluginPath(p, pluginDir) {
			if !removeOnly && !inserted {
				kept = append(kept, pluginDir)
				seen[pluginDir] = true
				inserted = true
			}
			continue
		}
		if !removeOnly && isLegacyCIRunnerPluginPath(p) {
			replacedLegacy = p
			if !inserted {
				kept = append(kept, pluginDir)
				seen[pluginDir] = true
				inserted = true
			}
			continue
		}
		if !seen[p] {
			kept = append(kept, p)
			seen[p] = true
		}
	}

	if !removeOnly && !inserted {
		kept = append(kept, pluginDir)
	}

	if len(kept) == 0 {
		delete(envMap, "CLAUDE_CODE_PLUGIN_DIRS")
		if len(envMap) == 0 {
			delete(settings, "env")
		}
	} else {
		envMap["CLAUDE_CODE_PLUGIN_DIRS"] = strings.Join(kept, ":")
	}

	if err := writeSettingsJSONAtomic(targetPath, fileMode, settings); err != nil {
		return "", err
	}
	return replacedLegacy, nil
}
