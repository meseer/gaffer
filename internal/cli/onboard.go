package cli

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/meseer/gaffer/internal/gh"
	"github.com/meseer/gaffer/internal/ghapp"
	"github.com/meseer/gaffer/internal/macos"
	"github.com/meseer/gaffer/internal/plugins"
	"github.com/meseer/gaffer/internal/term"
)

func (a *App) runOnboard(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("onboard", flag.ContinueOnError)
	fs.SetOutput(a.Err)
	dir := fs.String("dir", ".", "Local repository checkout directory (for workflow scaffolding)")
	ref := fs.String("ref", "v0", "gaffer workflow ref to pin (e.g. v0 or v0.1.0-rc1)")
	ciUser := fs.String("ci-user", macos.DefaultCIUser, "Headless macOS runner user")
	skipRunner := fs.Bool("skip-runner", false, "Skip macOS LaunchDaemon runner registration")
	skipWorkflows := fs.Bool("skip-workflows", false, "Skip scaffolding .github/workflows/*")
	localOnly := fs.Bool("local", false, "Write scaffolded workflows into --dir without opening a GitHub PR")
	noPruneSchedule := fs.Bool("no-prune-schedule", false, "Do not auto-install the daily 04:30 disk prune LaunchDaemon")
	noPlugins := fs.Bool("no-plugins", false, "Do not auto-install Claude Code / Antigravity status plugins")
	withConfig := fs.Bool("with-config", false, "Also create starter .github/gaffer.yml")
	yes := fs.Bool("yes", false, "Accept default answers without prompting")
	dryRun := fs.Bool("dry-run", false, "Preview all actions without changing files or system state")
	if err := parseFlagsAnyOrder(fs, args); err != nil {
		return err
	}

	repo, err := a.resolveRepoFromDir(ctx, *dir, fs.Args())
	if err != nil {
		return err
	}

	// F3: when writing workflows into --dir, ensure --dir's git origin agrees with the target repo.
	client := gh.Client{Exec: a.Exec}
	if !*skipWorkflows && len(fs.Args()) == 1 {
		if dirRepo, err := client.DetectRepoFromGit(ctx, *dir); err == nil && !strings.EqualFold(dirRepo, repo) {
			return fmt.Errorf(
				"directory %q points to %s, not %s (pass --dir <matching checkout> or --skip-workflows)",
				*dir, dirRepo, repo,
			)
		}
	}

	reader := bufio.NewReader(a.In)
	confirm := func(prompt string, defaultYes bool) bool {
		if *yes {
			return defaultYes
		}
		hint := "[y/N]"
		if defaultYes {
			hint = "[Y/n]"
		}
		fmt.Fprintf(a.Out, "%s %s ", prompt, hint)
		line, err := reader.ReadString('\n')
		if err != nil && line == "" {
			return false
		}
		ans := strings.TrimSpace(strings.ToLower(line))
		if ans == "" {
			return defaultYes
		}
		return ans == "y" || ans == "yes"
	}

	st := term.ForWriter(a.Out)
	fmt.Fprintf(a.Out, "%s\n\n", st.Bold("=== Onboarding "+repo+" to gaffer ==="))

	if !*skipWorkflows {
		enableOpts := EnableOptions{
			Dir:          *dir,
			Ref:          *ref,
			Modules:      []string{"review"},
			WithRetry:    true,
			WithConfig:   *withConfig,
			WithAgentsMD: true,
			DryRun:       *dryRun,
		}
		repoRoot, prRepo, canPR := a.detectPRTarget(ctx, client, *dir)
		if !*localOnly && canPR && strings.EqualFold(prRepo, repo) {
			if confirm("1. Open a PR scaffolding thin review workflows & AGENTS.md on "+repo+"?", true) {
				if *dryRun {
					if err := a.Enable(enableOpts); err != nil {
						return err
					}
					fmt.Fprintf(a.Out, "%s Would open a GitHub PR on %s from a clean temporary worktree\n", st.Dim("[dry-run]"), repo)
				} else if err := a.enableViaPR(ctx, client, repoRoot, repo, enableOpts, false); err != nil {
					return err
				}
				fmt.Fprintln(a.Out)
			}
		} else if confirm("1. Scaffold thin review workflows & AGENTS.md in "+*dir+"?", true) {
			if err := a.Enable(enableOpts); err != nil {
				return err
			}
			fmt.Fprintln(a.Out)
		}
	}

	if !*skipRunner {
		if confirm("2. Register headless macOS LaunchDaemon runner under "+*ciUser+"?", true) {
			mgr := a.newManager()
			if err := mgr.Add(ctx, macos.AddOptions{
				Repo:            repo,
				CIUser:          *ciUser,
				NoPruneSchedule: *noPruneSchedule,
				DryRun:          *dryRun,
				Out:             a.Out,
			}); err != nil {
				return err
			}
			fmt.Fprintln(a.Out)
		}
	}

	if !*noPlugins {
		if confirm("3. Install zero-token runner status plugins (Claude Code / Antigravity)?", true) {
			if err := plugins.Install(plugins.Options{
				HomeDir:   a.HomeDir,
				Automatic: true,
				DryRun:    *dryRun,
				Out:       a.Out,
				Exec:      a.Exec,
			}); err != nil {
				fmt.Fprintf(a.Out, "%s Status plugins skipped: %v\n", st.Yellow("!"), err)
			}
			fmt.Fprintln(a.Out)
		}
	}

	// Check optional CLAUDE_CODE_OAUTH_TOKEN secret and saved gaffer[bot] review App.
	if secrets, err := client.SecretNames(ctx, repo); err == nil {
		// Auto-apply saved per-account gaffer[bot] review App (respecting confirm / reporting warnings).
		if owner, _, oErr := gh.ValidateRepo(repo); oErr == nil && (!secrets[gafferAppIDSecretName] || !secrets[gafferAppKeySecretName]) {
			store := ghapp.DefaultStore(a.Exec, a.HomeDir)
			creds, ok, lErr := store.Load(ctx, owner)
			if lErr != nil {
				fmt.Fprintf(a.Out, "%s Could not load saved review App from %s: %v\n\n", st.Yellow("!"), store.Description(), lErr)
			} else if ok && confirm("3b. Apply saved review App "+creds.BotLogin()+" to "+repo+"?", true) {
				if *dryRun {
					fmt.Fprintf(a.Out, "%s Would configure saved review App %s on %s\n\n", st.Dim("[dry-run]"), creds.BotLogin(), repo)
				} else if err := applyReviewAppToRepo(ctx, client, repo, creds); err != nil {
					fmt.Fprintf(a.Out, "%s Could not apply saved review App %s to %s: %v\n\n", st.Yellow("!"), creds.BotLogin(), repo, err)
				} else {
					fmt.Fprintf(a.Out, "%s Applied saved review App %s to %s (%s, %s, %s)\n",
						st.Green("✓"), creds.BotLogin(), repo, gafferAppIDSecretName, gafferAppKeySecretName, gafferBotLoginVarName)
					if creds.Slug != "" {
						fmt.Fprintf(a.Out, "   %s If %s is not installed on 'All repositories', add %s at: %s\n",
							st.Dim("Note:"), creds.BotLogin(), repo, ghapp.InstallURL(ghapp.DefaultGitHubHost, creds.Slug))
					}
					fmt.Fprintln(a.Out)
				}
			}
		}

		if !secrets["CLAUDE_CODE_OAUTH_TOKEN"] {
			fmt.Fprintf(a.Out, "%s 4. CLAUDE_CODE_OAUTH_TOKEN is not set on %s.\n", st.Yellow("!"), repo)
			fmt.Fprintf(a.Out, "   %s\n", st.Dim("Private repos on a Mac runner with local 'claude' login work with zero secrets."))
			fmt.Fprintf(a.Out, "   %s\n", st.Dim("For GitHub-hosted Claude Actions (or public repos), run: gaffer auth claude "+repo))
			if !*dryRun && !*yes && confirm("   Run 'gaffer auth claude "+repo+"' now?", false) {
				if err := a.runAuthClaude(ctx, []string{repo}); err != nil {
					return err
				}
			}
			fmt.Fprintln(a.Out)
		} else {
			fmt.Fprintf(a.Out, "%s 4. CLAUDE_CODE_OAUTH_TOKEN is already configured on %s.\n\n", st.Green("✓"), repo)
		}
	}

	if *dryRun {
		return nil
	}

	fmt.Fprintf(a.Out, "%s\n", st.Bold("=== Running doctor check ==="))
	return a.runDoctor(ctx, []string{"--dir", *dir, "--ci-user", *ciUser, repo})
}
