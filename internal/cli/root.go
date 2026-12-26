package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/meseer/gaffer/internal/executil"
	"github.com/meseer/gaffer/internal/ghapp"
	"github.com/meseer/gaffer/internal/macos"
)

// App holds injectable I/O and command execution for the CLI.
type App struct {
	Version          string
	Exec             executil.Runner
	In               io.Reader
	Out              io.Writer
	Err              io.Writer
	LaunchDaemonsDir string // optional override for tests
	HomeDir          string // optional override for tests
	CreateAppFunc    func(ctx context.Context, spec ghapp.ManifestSpec, opts ghapp.CreateOptions) (ghapp.AppCredentials, error)
}

func NewApp(version string) *App {
	return &App{
		Version: version,
		Exec:    executil.OSRunner{},
		In:      os.Stdin,
		Out:     os.Stdout,
		Err:     os.Stderr,
	}
}

func (a *App) newManager() macos.Manager {
	mgr := macos.NewManager(a.Exec)
	if a.LaunchDaemonsDir != "" {
		mgr.LaunchDaemonsDir = a.LaunchDaemonsDir
	}
	return mgr
}

func (a *App) Run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		a.printUsage()
		return nil
	}
	switch args[0] {
	case "onboard":
		return a.runOnboard(ctx, args[1:])
	case "enable":
		return a.runEnable(ctx, args[1:])
	case "runner":
		return a.runRunner(ctx, args[1:])
	case "plugins":
		return a.runPlugins(ctx, args[1:])
	case "auth":
		return a.runAuth(ctx, args[1:])
	case "doctor":
		return a.runDoctor(ctx, args[1:])
	case "version", "--version", "-v":
		fmt.Fprintf(a.Out, "gaffer %s\n", a.Version)
		return nil
	case "help", "--help", "-h":
		a.printUsage()
		return nil
	default:
		a.printUsage()
		return fmt.Errorf("unknown command %q", args[0])
	}
}

// parseFlagsAnyOrder allows flags to appear before or after positional arguments
// (preventing Go's flag.FlagSet from silently ignoring trailing flags like --dry-run).
func parseFlagsAnyOrder(fs *flag.FlagSet, args []string) error {
	type boolFlag interface {
		IsBoolFlag() bool
	}
	var flagArgs, posArgs []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			posArgs = append(posArgs, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			posArgs = append(posArgs, arg)
			continue
		}
		flagArgs = append(flagArgs, arg)
		trimmed := strings.TrimLeft(arg, "-")
		if strings.Contains(trimmed, "=") {
			continue
		}
		f := fs.Lookup(trimmed)
		if f == nil {
			// Unknown flag; pass through so fs.Parse reports the standard error.
			continue
		}
		if bf, ok := f.Value.(boolFlag); ok && bf.IsBoolFlag() {
			continue
		}
		if i+1 < len(args) {
			i++
			flagArgs = append(flagArgs, args[i])
		}
	}
	reordered := append(flagArgs, posArgs...)
	return fs.Parse(reordered)
}

func (a *App) printUsage() {
	fmt.Fprint(a.Out, `gaffer - shared agent automation & adversarial PR review CLI

Usage:
  gaffer <command> [flags]

Commands:
  onboard [owner/repo]     Guided setup: scaffold workflows, register Mac runner, check secrets
  enable <modules>         Scaffold workflows & config (review, steward, dependabot)
  runner <subcommand>      Manage headless macOS runners (add, list, status, remove, prune)
  plugins <subcommand>     Manage zero-token TUI status plugins (install, status, uninstall)
  auth <provider>          Configure credentials (app, claude, dependabot)
  doctor [owner/repo]      Check gh auth, ci user, runners, disk space, and repo config
  version                  Print CLI version

Run 'gaffer <command> --help' for command-specific flags.
`)
}
