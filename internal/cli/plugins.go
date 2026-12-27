package cli

import (
	"context"
	"flag"
	"fmt"

	"github.com/meseer/gaffer/internal/plugins"
	"github.com/meseer/gaffer/internal/term"
)

func (a *App) runPlugins(_ context.Context, args []string) error {
	if len(args) == 0 {
		a.printPluginsUsage()
		return nil
	}
	switch args[0] {
	case "install":
		fs := flag.NewFlagSet("plugins install", flag.ContinueOnError)
		fs.SetOutput(a.Err)
		onlyClaude := fs.Bool("claude", false, "Install only the Claude Code status plugin")
		onlyAgy := fs.Bool("agy", false, "Install only the Antigravity status plugin")
		replaceLegacy := fs.Bool("replace-legacy", false, "Replace legacy tools/ci-runner/mod even without ~/.config/gaffer/runners.json")
		dryRun := fs.Bool("dry-run", false, "Preview plugin installation without changing files")
		if err := parseFlagsAnyOrder(fs, args[1:]); err != nil {
			return err
		}
		if *onlyClaude && *onlyAgy {
			*onlyClaude, *onlyAgy = false, false
		}
		return plugins.Install(plugins.Options{
			HomeDir:       a.HomeDir,
			OnlyClaude:    *onlyClaude,
			OnlyAgy:       *onlyAgy,
			ReplaceLegacy: *replaceLegacy,
			DryRun:        *dryRun,
			Out:           a.Out,
			Exec:          a.Exec,
		})

	case "uninstall", "remove":
		fs := flag.NewFlagSet("plugins uninstall", flag.ContinueOnError)
		fs.SetOutput(a.Err)
		dryRun := fs.Bool("dry-run", false, "Preview plugin removal without changing files")
		if err := parseFlagsAnyOrder(fs, args[1:]); err != nil {
			return err
		}
		return plugins.Uninstall(plugins.Options{
			HomeDir: a.HomeDir,
			DryRun:  *dryRun,
			Out:     a.Out,
			Exec:    a.Exec,
		})

	case "status":
		rep, err := plugins.Status(plugins.Options{HomeDir: a.HomeDir, Exec: a.Exec})
		if err != nil {
			return err
		}
		st := term.ForWriter(a.Out)
		printLine := func(name string, detected, installed bool) {
			if installed {
				fmt.Fprintf(a.Out, "%s %-22s installed\n", st.Green("✓"), name)
			} else if detected {
				fmt.Fprintf(a.Out, "%s %-22s %s\n", st.Yellow("!"), name, st.Dim("not installed (run `gaffer plugins install`)"))
			} else {
				fmt.Fprintf(a.Out, "%s %-22s %s\n", st.Dim("-"), name, st.Dim("client not detected"))
			}
		}
		printLine("Claude Code plugin", rep.ClaudeDetected, rep.ClaudeInstalled)
		if rep.AgyInstalled {
			note := "installed (CLI statusLine enabled)"
			if rep.AgyCustomStatusLine {
				note = "installed (custom statusLine kept)"
			}
			fmt.Fprintf(a.Out, "%s %-22s %s\n", st.Green("✓"), "Antigravity plugin", note)
		} else if rep.AgyHookInstalled && rep.AgyCustomStatusLine {
			fmt.Fprintf(a.Out, "%s %-22s %s\n", st.Yellow("!"), "Antigravity plugin", st.Dim("custom statusLine present but disabled (enable in ~/.gemini/antigravity-cli/settings.json)"))
		} else if rep.AgyHookInstalled {
			fmt.Fprintf(a.Out, "%s %-22s %s\n", st.Yellow("!"), "Antigravity plugin", st.Dim("CLI statusLine not enabled (run `gaffer plugins install --agy`)"))
		} else {
			printLine("Antigravity plugin", rep.AgyDetected, false)
		}
		fmt.Fprintf(a.Out, "%s %-22s %s\n", st.Dim("-"), "Codex / tmux", st.Dim("use `gaffer runner status --short` (see docs/status.md)"))
		return nil

	case "help", "--help", "-h":
		a.printPluginsUsage()
		return nil

	default:
		a.printPluginsUsage()
		return fmt.Errorf("unknown plugins subcommand %q", args[0])
	}
}

func (a *App) printPluginsUsage() {
	fmt.Fprint(a.Out, `Manage zero-token CI runner status plugins for Claude Code and Antigravity.

Usage:
  gaffer plugins install [flags]     Install/update embedded status plugins (--claude, --agy, --dry-run)
  gaffer plugins status              Show installed status plugins
  gaffer plugins uninstall [flags]   Remove gaffer status plugins cleanly
`)
}
