package cli

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/meseer/gaffer/internal/executil"
)

// App holds injectable I/O and command execution for the CLI.
type App struct {
	Version string
	Exec    executil.Runner
	In      io.Reader
	Out     io.Writer
	Err     io.Writer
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

func (a *App) printUsage() {
	fmt.Fprint(a.Out, `gaffer - shared agent automation & adversarial PR review CLI

Usage:
  gaffer <command> [flags]

Commands:
  onboard [owner/repo]     Guided setup: scaffold workflows, register Mac runner, check secrets
  enable <modules>         Scaffold thin caller workflow files (currently: review)
  runner <subcommand>      Manage headless macOS runners (add, list, remove, prune)
  doctor [owner/repo]      Check gh auth, ci user, runners, disk space, and repo config
  version                  Print CLI version

Run 'gaffer <command> --help' for command-specific flags.
`)
}
