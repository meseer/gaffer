package cli

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/meseer/gaffer/internal/gh"
	"github.com/meseer/gaffer/internal/macos"
	"github.com/meseer/gaffer/internal/plugins"
	"github.com/meseer/gaffer/internal/term"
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
		noPruneSchedule := fs.Bool("no-prune-schedule", false, "Do not auto-install the daily 04:30 disk prune LaunchDaemon")
		noPlugins := fs.Bool("no-plugins", false, "Do not auto-install Claude Code / Antigravity status plugins")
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
		if err := mgr.Add(ctx, macos.AddOptions{
			Repo:            repo,
			CIUser:          *ciUser,
			RunnerName:      *name,
			SourceRunnerDir: *source,
			SetReviewRunner: setVar,
			NoPruneSchedule: *noPruneSchedule,
			AllowPublic:     *allowPublic,
			DryRun:          *dryRun,
			Out:             a.Out,
		}); err != nil {
			return err
		}
		if !*noPlugins {
			fmt.Fprintln(a.Out)
			if err := plugins.Install(plugins.Options{
				HomeDir:   a.HomeDir,
				Automatic: true,
				DryRun:    *dryRun,
				Out:       a.Out,
				Exec:      a.Exec,
			}); err != nil {
				st := term.ForWriter(a.Out)
				fmt.Fprintf(a.Out, "%s Status plugins skipped: %v\n", st.Yellow("!"), err)
			}
		}
		return nil

	case "list", "ls":
		if len(args) > 1 {
			return fmt.Errorf("runner list takes no arguments (got: %s)", strings.Join(args[1:], " "))
		}
		runners, err := mgr.List(ctx)
		if err != nil {
			return err
		}
		st := term.ForWriter(a.Out)
		if len(runners) == 0 {
			fmt.Fprintln(a.Out, st.Dim("No gaffer-managed LaunchDaemon runners found."))
			return nil
		}
		var rows [][]term.Cell
		for _, r := range runners {
			daemonCell := term.Cell{Text: "stopped", Style: st.Red}
			if r.DaemonUp {
				daemonCell = term.Cell{Text: "loaded", Style: st.Green}
			}
			ghCell := term.Cell{Text: "unknown", Style: st.Dim}
			if r.GitHub != nil {
				text := r.GitHub.Status
				style := st.Red
				if r.GitHub.Status == "online" {
					if r.GitHub.Busy {
						text += " (busy)"
						style = st.Yellow
					} else {
						style = st.Green
					}
				}
				ghCell = term.Cell{Text: text, Style: style}
			}
			repo := r.Repo
			if repo == "" {
				repo = "-"
			}
			rows = append(rows, []term.Cell{
				term.Plain(r.Label),
				term.Plain(repo),
				daemonCell,
				ghCell,
			})
		}
		term.WriteTable(a.Out, st, []string{"LABEL", "REPO", "DAEMON", "GITHUB"}, rows)
		return nil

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
		installSched := fs.Bool("install", false, "Install daily 04:30 LaunchDaemon disk prune job (gaffer.prune)")
		uninstallSched := fs.Bool("uninstall", false, "Unload and remove the daily disk prune LaunchDaemon")
		dryRun := fs.Bool("dry-run", false, "Preview prune actions without deleting files or modifying LaunchDaemons")
		if err := parseFlagsAnyOrder(fs, args[1:]); err != nil {
			return err
		}
		if len(fs.Args()) > 0 {
			return fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
		}
		if *installSched && *uninstallSched {
			return fmt.Errorf("cannot pass both --install and --uninstall")
		}
		if *installSched {
			return mgr.InstallPruneSchedule(ctx, macos.PruneScheduleOptions{
				CIUser:   *ciUser,
				DiagDays: *days,
				DryRun:   *dryRun,
				Out:      a.Out,
			})
		}
		if *uninstallSched {
			return mgr.UninstallPruneSchedule(ctx, macos.PruneScheduleOptions{
				CIUser: *ciUser,
				DryRun: *dryRun,
				Out:    a.Out,
			})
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
  gaffer runner prune [flags]                 Prune runner caches/logs now, or --install/--uninstall daily 04:30 LaunchDaemon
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
