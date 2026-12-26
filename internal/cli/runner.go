package cli

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/meseer/gaffer/internal/gh"
	"github.com/meseer/gaffer/internal/macos"
)

func (a *App) runRunner(ctx context.Context, args []string) error {
	if len(args) == 0 {
		a.printRunnerUsage()
		return nil
	}
	mgr := a.newManager()

	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("runner add", flag.ContinueOnError)
		fs.SetOutput(a.Err)
		ciUser := fs.String("ci-user", macos.DefaultCIUser, "Headless macOS user running the daemon")
		name := fs.String("name", "", "Runner name (default: <repo>-ci)")
		source := fs.String("source-runner", "", "Existing runner dir to copy .path/.env from (default: <ci-home>/actions-runner)")
		allowPublic := fs.Bool("allow-public", false, "Allow attaching a self-hosted runner to a public repository")
		noSetVar := fs.Bool("no-set-review-runner", false, "Do not set the REVIEW_RUNNER repository variable")
		dryRun := fs.Bool("dry-run", false, "Show planned actions and plist without modifying the system")
		if err := parseFlagsAnyOrder(fs, args[1:]); err != nil {
			return err
		}
		repo, err := a.resolveRepoFromDir(ctx, ".", fs.Args())
		if err != nil {
			return err
		}
		var setVar *bool
		if *noSetVar {
			v := false
			setVar = &v
		}
		return mgr.Add(ctx, macos.AddOptions{
			Repo:            repo,
			CIUser:          *ciUser,
			RunnerName:      *name,
			SourceRunnerDir: *source,
			SetReviewRunner: setVar,
			AllowPublic:     *allowPublic,
			DryRun:          *dryRun,
			Out:             a.Out,
		})

	case "list", "ls":
		if len(args) > 1 {
			return fmt.Errorf("runner list takes no arguments (got: %s)", strings.Join(args[1:], " "))
		}
		runners, err := mgr.List(ctx)
		if err != nil {
			return err
		}
		if len(runners) == 0 {
			fmt.Fprintln(a.Out, "No gaffer-managed LaunchDaemon runners found.")
			return nil
		}
		tw := tabwriter.NewWriter(a.Out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "LABEL\tREPO\tDAEMON\tGITHUB")
		for _, r := range runners {
			daemon := "stopped"
			if r.DaemonUp {
				daemon = "loaded"
			}
			ghState := "unknown"
			if r.GitHub != nil {
				ghState = r.GitHub.Status
				if r.GitHub.Busy {
					ghState += " (busy)"
				}
			}
			repo := r.Repo
			if repo == "" {
				repo = "-"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.Label, repo, daemon, ghState)
		}
		return tw.Flush()

	case "remove", "rm":
		fs := flag.NewFlagSet("runner remove", flag.ContinueOnError)
		fs.SetOutput(a.Err)
		ciUser := fs.String("ci-user", macos.DefaultCIUser, "Headless macOS user")
		dryRun := fs.Bool("dry-run", false, "Print planned removal without executing")
		if err := parseFlagsAnyOrder(fs, args[1:]); err != nil {
			return err
		}
		repo, err := a.resolveRepoFromDir(ctx, ".", fs.Args())
		if err != nil {
			return err
		}
		return mgr.Remove(ctx, macos.RemoveOptions{
			Repo:   repo,
			CIUser: *ciUser,
			DryRun: *dryRun,
			Out:    a.Out,
		})

	case "status":
		return a.runRunnerStatus(ctx, args[1:])

	case "prune":
		fs := flag.NewFlagSet("runner prune", flag.ContinueOnError)
		fs.SetOutput(a.Err)
		ciUser := fs.String("ci-user", macos.DefaultCIUser, "Headless macOS user")
		days := fs.Int("days", 14, "Delete _diag logs older than N days")
		dryRun := fs.Bool("dry-run", false, "Print planned prune without deleting files")
		if err := parseFlagsAnyOrder(fs, args[1:]); err != nil {
			return err
		}
		if len(fs.Args()) > 0 {
			return fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
		}
		return mgr.Prune(ctx, macos.PruneOptions{
			CIUser: *ciUser,
			Days:   *days,
			DryRun: *dryRun,
			Out:    a.Out,
		})

	case "help", "--help", "-h":
		a.printRunnerUsage()
		return nil

	default:
		a.printRunnerUsage()
		return fmt.Errorf("unknown runner subcommand %q", args[0])
	}
}

func (a *App) printRunnerUsage() {
	fmt.Fprint(a.Out, `Manage headless macOS LaunchDaemon runners under the ci user.

Usage:
  gaffer runner add [flags] [owner/repo]      Register and bootstrap a LaunchDaemon runner
  gaffer runner list                          List gaffer-managed runners and GitHub status
  gaffer runner status [flags] [owner/repo]   Show live runner health (--json, --short, --watch)
  gaffer runner remove [flags] [owner/repo]   Unregister and delete a runner
  gaffer runner prune [flags]                 Prune old _diag logs
`)
}

func (a *App) resolveRepoFromDir(ctx context.Context, dir string, positional []string) (string, error) {
	if len(positional) > 1 {
		return "", fmt.Errorf("unexpected extra arguments: %s", strings.Join(positional[1:], " "))
	}
	if len(positional) == 1 {
		if _, _, err := gh.ValidateRepo(positional[0]); err != nil {
			return "", err
		}
		return positional[0], nil
	}
	if dir == "" {
		dir = "."
	}
	client := gh.Client{Exec: a.Exec}
	repo, err := client.DetectRepoFromGit(ctx, dir)
	if err != nil {
		return "", fmt.Errorf("specify owner/repo or run from inside a GitHub repository checkout: %w", err)
	}
	return repo, nil
}
