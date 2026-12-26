package plugins

import (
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
	HomeDir     string // default: os.UserHomeDir()
	OnlyClaude  bool
	OnlyAgy     bool
	DryRun      bool
	Out         io.Writer
	Exec        executil.Runner
}

// StatusReport summarizes local TUI status plugin installation state.
type StatusReport struct {
	DataDir         string
	ClaudeDetected  bool
	ClaudeInstalled bool
	AgyDetected     bool
	AgyInstalled    bool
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

func agyPluginPath(home string) string {
	return filepath.Join(home, ".gemini", "config", "plugins", AgyPluginLinkName)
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
		if opts.DryRun {
			fmt.Fprintf(out, "%s Would extract Claude status plugin to %s and update %s\n", st.Dim("[dry-run]"), claudeDest, claudeSettingsPath(home))
		} else {
			if err := extractSubtree(ClaudePluginDirName, claudeDest); err != nil {
				return fmt.Errorf("extract claude-runner plugin: %w", err)
			}
			replacedLegacy, err := updateClaudeSettings(claudeSettingsPath(home), claudeDest, false)
			if err != nil {
				return fmt.Errorf("update %s: %w", claudeSettingsPath(home), err)
			}
			fmt.Fprintf(out, "%s Claude Code status plugin installed (%s)\n", st.Green("✓"), claudeDest)
			if replacedLegacy != "" {
				fmt.Fprintf(out, "  %s Replaced legacy %s in CLAUDE_CODE_PLUGIN_DIRS\n", st.Yellow("!"), replacedLegacy)
				fmt.Fprintf(out, "  %s Add any non-gaffer runners to ~/.config/gaffer/runners.json so they stay visible too.\n", st.Dim("Tip:"))
			}
			fmt.Fprintf(out, "  %s Restart interactive Claude Code sessions to see the live runner band.\n", st.Dim("Note:"))
		}
	}

	if wantAgy {
		linkPath := agyPluginPath(home)
		if opts.DryRun {
			fmt.Fprintf(out, "%s Would extract Antigravity status plugin to %s and link %s\n", st.Dim("[dry-run]"), agyDest, linkPath)
		} else {
			if err := extractSubtree(AgyPluginDirName, agyDest); err != nil {
				return fmt.Errorf("extract agy-runner plugin: %w", err)
			}
			if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
				return fmt.Errorf("create %s: %w", filepath.Dir(linkPath), err)
			}
			// Replace an existing symlink (or old gaffer-managed copy) cleanly.
			if info, err := os.Lstat(linkPath); err == nil {
				if info.Mode()&os.ModeSymlink != 0 {
					_ = os.Remove(linkPath)
				} else {
					return fmt.Errorf("%s already exists as a non-symlink directory; remove it first or run 'gaffer plugins uninstall'", linkPath)
				}
			}
			if err := os.Symlink(agyDest, linkPath); err != nil {
				return fmt.Errorf("symlink %s -> %s: %w", linkPath, agyDest, err)
			}
			fmt.Fprintf(out, "%s Antigravity status plugin installed (%s -> %s)\n", st.Green("✓"), linkPath, agyDest)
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
	settingsPath := claudeSettingsPath(home)
	linkPath := agyPluginPath(home)

	if opts.DryRun {
		fmt.Fprintf(out, "%s Would remove gaffer plugin from %s, unlink %s, and delete %s\n", st.Dim("[dry-run]"), settingsPath, linkPath, baseDir)
		return nil
	}

	if _, err := os.Stat(settingsPath); err == nil {
		if _, err := updateClaudeSettings(settingsPath, claudeDest, true); err != nil {
			return fmt.Errorf("update %s: %w", settingsPath, err)
		}
		fmt.Fprintf(out, "%s Removed gaffer-runner from %s\n", st.Green("✓"), settingsPath)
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
	if target, err := os.Readlink(agyPluginPath(home)); err == nil {
		if _, statErr := os.Stat(target); statErr == nil {
			rep.AgyInstalled = true
		}
	} else if info, err := os.Stat(agyPluginPath(home)); err == nil && info.IsDir() {
		rep.AgyInstalled = true
	}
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

// updateClaudeSettings preserves all existing settings in ~/.claude/settings.json and
// updates env.CLAUDE_CODE_PLUGIN_DIRS atomically. Returns any legacy ci-runner path replaced.
func updateClaudeSettings(settingsPath, pluginDir string, removeOnly bool) (string, error) {
	settings := map[string]any{}
	fileMode := fs.FileMode(0o600)
	if info, err := os.Stat(settingsPath); err == nil {
		fileMode = info.Mode().Perm()
	}
	if raw, err := os.ReadFile(settingsPath); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &settings); err != nil {
			return "", fmt.Errorf("parse JSON in %s: %w", settingsPath, err)
		}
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

	if err := os.MkdirAll(filepath.Dir(settingsPath), 0o755); err != nil {
		return "", err
	}
	encoded, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return "", err
	}
	encoded = append(encoded, '\n')

	tmp, err := os.CreateTemp(filepath.Dir(settingsPath), "settings-*.json.tmp")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(encoded); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return "", err
	}
	if err := os.Chmod(tmpPath, fileMode); err != nil {
		os.Remove(tmpPath)
		return "", err
	}
	if err := os.Rename(tmpPath, settingsPath); err != nil {
		os.Remove(tmpPath)
		return "", err
	}
	return replacedLegacy, nil
}
