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
	modulesFlag := fs.String("modules", "", "Comma-separated modules to enable (review,steward,dependabot); omit to choose interactively")
	noSteward := fs.Bool("no-steward", false, "Skip weekly architecture steward module")
	noDependabot := fs.Bool("no-dependabot", false, "Skip Dependabot grouped updates & auto-merge module")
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

	// Parse explicit --modules early so invalid names fail before any network/prompt work.
	explicitModules := strings.TrimSpace(*modulesFlag) != ""
	var presetModules []string
	if explicitModules {
		seen := map[string]bool{}
		for _, part := range strings.Split(*modulesFlag, ",") {
			m := strings.TrimSpace(strings.ToLower(part))
			if m == "" || seen[m] {
				continue
			}
			switch m {
			case "review", "steward", "dependabot":
				seen[m] = true
				presetModules = append(presetModules, m)
			default:
				return fmt.Errorf("unknown module %q in --modules (available: review, steward, dependabot)", m)
			}
		}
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

	// Gather lightweight repo metadata upfront so later steps avoid redundant or impossible prompts.
	repoInfo, repoInfoErr := client.Repo(ctx, repo)
	isPublic := repoInfoErr == nil && !repoInfo.Private

	// Step 1: Module selection (deferred PR creation until after runner & credentials are ready
	// so the onboarding PR's very first Review run has the runner, App identity, and logins).
	var modules []string
	hasReview := false
	hasSteward := false
	hasDependabot := false
	if !*skipWorkflows {
		if explicitModules {
			modules = presetModules
		} else {
			if !*yes {
				fmt.Fprintf(a.Out, "%s\n", st.Bold("1. Modules to enable"))
			}
			if confirm("   Adversarial PR review?", true) {
				modules = append(modules, "review")
			}
			if !*noSteward && confirm("   Weekly architecture steward?", true) {
				modules = append(modules, "steward")
			}
			if !*noDependabot && confirm("   Dependabot grouped updates & auto-merge?", true) {
				modules = append(modules, "dependabot")
			}
			fmt.Fprintln(a.Out)
		}
		for _, m := range modules {
			switch m {
			case "review":
				hasReview = true
			case "steward":
				hasSteward = true
			case "dependabot":
				hasDependabot = true
			}
		}
	}

	// Step 2: Self-hosted macOS LaunchDaemon runner (private repos) or GitHub-hosted backend defaults (public repos).
	runnerAvailable := false
	runnerAdded := false // Add also points REVIEW_RUNNER at the new runner
	if isPublic {
		if !*skipRunner {
			fmt.Fprintf(a.Out, "%s 2. Public repository: skipping self-hosted runner (use GitHub-hosted Claude Actions instead).\n", st.Yellow("!"))
		}
		// Ensure public repos default to Claude on GitHub-hosted runners before opening the onboarding PR,
		// so Prepare, review-retry, and steward do not queue on a nonexistent self-hosted Mac runner.
		type publicVar struct {
			name string
			val  string
		}
		wantVars := []publicVar{{name: "REVIEW_BACKEND", val: "claude"}}
		if hasReview {
			wantVars = append(wantVars, publicVar{name: "REVIEW_RETRY_RUNNER", val: `"ubuntu-latest"`})
		}
		if hasSteward {
			wantVars = append(wantVars, publicVar{name: "STEWARD_BACKEND", val: "claude"})
		}
		varCmd := func(v publicVar) string {
			return fmt.Sprintf("gh variable set %s --body '%s' --repo %s", v.name, v.val, repo)
		}
		vars, vErr := client.Variables(ctx, repo)
		if vErr != nil {
			fmt.Fprintf(a.Out, "%s Could not inspect repository variables on %s (%v); set public-repo defaults manually before merging:\n",
				st.Yellow("!"), repo, vErr)
			for _, v := range wantVars {
				fmt.Fprintf(a.Out, "   %s\n", varCmd(v))
			}
		} else {
			for _, v := range wantVars {
				if strings.TrimSpace(vars[v.name]) != "" {
					continue
				}
				if *dryRun {
					fmt.Fprintf(a.Out, "%s Would set %s=%s on %s\n", st.Dim("[dry-run]"), v.name, v.val, repo)
					continue
				}
				if err := client.SetVariable(ctx, repo, v.name, v.val); err != nil {
					fmt.Fprintf(a.Out, "%s Could not set %s=%s on %s (%v); run: %s\n",
						st.Yellow("!"), v.name, v.val, repo, err, varCmd(v))
					continue
				}
				fmt.Fprintf(a.Out, "%s Set %s=%s on %s\n", st.Green("✓"), v.name, v.val, repo)
			}
		}
		fmt.Fprintln(a.Out)
	} else if !*skipRunner {
		alreadyOnline := false
		var existingNames []string
		if runners, rErr := client.Runners(ctx, repo); rErr == nil {
			// F3: only consider a runner ready for reviews if it matches REVIEW_RUNNER (when set)
			// or the default macOS ARM64 review labels (when unset).
			wantSpec := `["self-hosted","macOS","ARM64"]`
			if vars, vErr := client.Variables(ctx, repo); vErr == nil {
				if v := strings.TrimSpace(vars["REVIEW_RUNNER"]); v != "" {
					wantSpec = v
				}
			}
			if checkReviewRunnerMatch("REVIEW_RUNNER", wantSpec, runners) == nil {
				alreadyOnline = true
				for _, r := range runners {
					if r.Status == "online" {
						existingNames = append(existingNames, r.Name)
					}
				}
			}
		}
		if alreadyOnline {
			runnerAvailable = true
			fmt.Fprintf(a.Out, "%s 2. Self-hosted review runner already online on %s (%s)\n\n",
				st.Green("✓"), repo, strings.Join(existingNames, ", "))
		} else if confirm("2. Register headless macOS LaunchDaemon runner under "+*ciUser+"?", true) {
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
			runnerAvailable = true
			runnerAdded = true
			fmt.Fprintln(a.Out)
		}
	}

	// Step 3: Zero-token TUI status plugins (only prompt if a detected client is still missing its plugin).
	if !*noPlugins {
		rep, repErr := plugins.Status(plugins.Options{HomeDir: a.HomeDir, Exec: a.Exec})
		needsClaude := repErr != nil || (rep.ClaudeDetected && !rep.ClaudeInstalled)
		agyHooksWithCustom := rep.AgyHookInstalled && rep.AgyCustomStatusLine
		needsAgy := repErr != nil || (rep.AgyDetected && !rep.AgyInstalled && !agyHooksWithCustom)
		if repErr == nil && !needsClaude && !needsAgy && (rep.ClaudeDetected || rep.AgyDetected) {
			if agyHooksWithCustom && !rep.AgyCustomStatusLineEnabled {
				fmt.Fprintf(a.Out, "%s 3. Antigravity hooks installed (custom statusLine in ~/.gemini/antigravity-cli/settings.json is disabled)\n\n", st.Yellow("!"))
			} else {
				fmt.Fprintf(a.Out, "%s 3. TUI runner status plugins already installed\n\n", st.Green("✓"))
			}
		} else if confirm("3. Install zero-token runner status plugins (Claude Code / Antigravity)?", true) {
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

	// Step 4: Repository credentials (review App, per-repo Dependabot merge App, optional Claude OAuth token).
	if secrets, err := client.SecretNames(ctx, repo); err == nil {
		depSecrets, depSecErr := client.DependabotSecretNames(ctx, repo)
		wantDependabotSecrets := hasDependabot || repoHasDependabot(ctx, client, *dir, repo)

		// 4a. Saved per-account gaffer[bot] review App (zero browser clicks).
		if owner, _, oErr := gh.ValidateRepo(repo); oErr == nil {
			hasActionsApp := secrets[gafferAppIDSecretName] && secrets[gafferAppKeySecretName]
			hasDepApp := depSecErr == nil && depSecrets[gafferAppIDSecretName] && depSecrets[gafferAppKeySecretName]
			if hasActionsApp && (!wantDependabotSecrets || hasDepApp) {
				fmt.Fprintf(a.Out, "%s 4a. Review App (gaffer[bot]) already configured on %s\n\n", st.Green("✓"), repo)
			} else {
				store := ghapp.DefaultStore(a.Exec, a.HomeDir)
				creds, ok, lErr := store.Load(ctx, owner)
				if lErr != nil {
					fmt.Fprintf(a.Out, "%s Could not load saved review App from %s: %v\n\n", st.Yellow("!"), store.Description(), lErr)
				} else if ok {
					scopeNote := ""
					if wantDependabotSecrets {
						scopeNote = " (Actions + Dependabot)"
					}
					if confirm("4a. Apply saved review App "+creds.BotLogin()+" to "+repo+scopeNote+"?", true) {
						if *dryRun {
							fmt.Fprintf(a.Out, "%s Would configure saved review App %s on %s%s\n\n", st.Dim("[dry-run]"), creds.BotLogin(), repo, scopeNote)
						} else {
							if err := applyReviewAppToRepo(ctx, client, repo, creds); err != nil {
								fmt.Fprintf(a.Out, "%s Could not apply saved review App %s to %s: %v\n\n", st.Yellow("!"), creds.BotLogin(), repo, err)
							} else {
								mirrored := false
								if wantDependabotSecrets {
									if mErr := mirrorReviewAppToDependabot(ctx, client, repo, creds); mErr != nil {
										fmt.Fprintf(a.Out, "%s Could not mirror %s to Dependabot secrets on %s: %v\n", st.Yellow("!"), creds.BotLogin(), repo, mErr)
									} else {
										mirrored = true
									}
								}
								suffix := ""
								if mirrored {
									suffix = "; Actions + Dependabot"
								}
								fmt.Fprintf(a.Out, "%s Applied saved review App %s to %s (%s, %s, %s%s)\n",
									st.Green("✓"), creds.BotLogin(), repo, gafferAppIDSecretName, gafferAppKeySecretName, gafferBotLoginVarName, suffix)
								if creds.Slug != "" {
									fmt.Fprintf(a.Out, "   %s If %s is not installed on 'All repositories', add %s at: %s\n",
										st.Dim("Note:"), creds.BotLogin(), repo, ghapp.InstallURL(ghapp.DefaultGitHubHost, creds.Slug))
								}
								fmt.Fprintln(a.Out)
							}
						}
					}
				}
			}
		}

		// 4b. Per-repo Dependabot auto-merge App (only when Dependabot is enabled or configured).
		if wantDependabotSecrets {
			hasMergeCreds := hasDependabotMergeApp(secrets) ||
				(secrets[dependabotMergeSecretName] && depSecErr == nil && depSecrets[dependabotMergeSecretName])
			if hasMergeCreds {
				fmt.Fprintf(a.Out, "%s 4b. Dependabot auto-merge credentials already configured on %s\n\n", st.Green("✓"), repo)
			} else if *yes && !*dryRun {
				// F1: --yes is unattended; never block waiting for a browser click.
				fmt.Fprintf(a.Out, "%s 4b. Dependabot auto-merge credentials not configured yet — run interactively: gaffer auth dependabot %s\n\n",
					st.Yellow("!"), repo)
			} else if confirm("4b. Configure 1-click per-repo Dependabot merge App for "+repo+" now?", true) {
				depArgs := []string{"--dir", *dir}
				if *dryRun {
					depArgs = append(depArgs, "--dry-run")
				}
				depArgs = append(depArgs, repo)
				if err := a.runAuthDependabot(ctx, depArgs); err != nil {
					if ctx.Err() != nil {
						return err
					}
					fmt.Fprintf(a.Out, "%s Dependabot merge App setup did not complete (%v). Re-run later: gaffer auth dependabot %s\n",
						st.Yellow("!"), err, repo)
				}
				fmt.Fprintln(a.Out)
			}
		}

		// 4c. Reviewer logins: files on the Mac for reviewers that run there. Claude can also run
		// on a GitHub-hosted runner, which can only sign in with CLAUDE_CODE_OAUTH_TOKEN.
		claudeOnMac := false
		if runnerAvailable && !isPublic {
			vars, _ := client.Variables(ctx, repo)
			claudeOnMac = claudeRunsSelfHosted(vars) || (runnerAdded && strings.TrimSpace(vars["CLAUDE_RUNNER"]) == "")
			if err := a.onboardRunnerLogins(ctx, *ciUser, claudeOnMac, *yes, *dryRun, confirm); err != nil {
				return err
			}
		}
		if claudeOnMac {
			// Signed in from the Mac; no repository secret needed.
		} else if !secrets[claudeOAuthSecretName] {
			tokenCmd := "gaffer auth claude " + repo
			fmt.Fprintf(a.Out, "%s 4c. %s is not set on %s.\n", st.Yellow("!"), claudeOAuthSecretName, repo)
			fmt.Fprintf(a.Out, "   %s\n", st.Dim("Claude reviews on GitHub-hosted runners sign in to your Claude subscription with this token."))
			if *dryRun {
				fmt.Fprintf(a.Out, "%s Would offer to run: %s\n", st.Dim("[dry-run]"), tokenCmd)
			} else if *yes {
				// --yes is unattended; never block waiting for a browser login.
				fmt.Fprintf(a.Out, "   Run interactively: %s\n", tokenCmd)
			} else if confirm("   Create a Claude token in your browser and store it on "+repo+" now?", true) {
				claudeArgs := []string{"--dir", *dir}
				if wantDependabotSecrets {
					claudeArgs = append(claudeArgs, "--dependabot")
				}
				claudeArgs = append(claudeArgs, repo)
				if err := a.runAuthClaude(ctx, claudeArgs); err != nil {
					if ctx.Err() != nil {
						return err
					}
					fmt.Fprintf(a.Out, "%s Claude token setup did not complete (%v). Re-run later: %s\n", st.Yellow("!"), err, tokenCmd)
				}
			}
			fmt.Fprintln(a.Out)
		} else if wantDependabotSecrets && depSecErr == nil && !depSecrets[claudeOAuthSecretName] {
			// F4: warn when Actions has the token but Dependabot secrets does not.
			fmt.Fprintf(a.Out, "%s 4c. %s is set for Actions only; mirror it so Dependabot PRs get Claude reviews: gaffer auth claude --dependabot %s\n\n",
				st.Yellow("!"), claudeOAuthSecretName, repo)
		} else {
			fmt.Fprintf(a.Out, "%s 4c. %s is already configured on %s.\n\n", st.Green("✓"), claudeOAuthSecretName, repo)
		}
	}

	// Step 5: Single-PR workflow scaffolding (runs after runner, variables, credentials, and logins
	// are ready so the onboarding PR's first Review run succeeds without missing runners or tokens).
	if !*skipWorkflows && len(modules) > 0 {
		modLabel := strings.Join(modules, ", ")
		enableOpts := EnableOptions{
			Dir:          *dir,
			Ref:          *ref,
			Modules:      modules,
			WithRetry:    true,
			WithConfig:   *withConfig,
			WithAgentsMD: true,
			DryRun:       *dryRun,
		}
		repoRoot, prRepo, canPR := a.detectPRTarget(ctx, client, *dir)
		usePR := !*localOnly && canPR && strings.EqualFold(prRepo, repo)

		// Only ask for a separate scaffold confirmation when --modules skipped interactive selection above.
		proceed := !explicitModules
		if explicitModules {
			if usePR {
				proceed = confirm("5. Open PR scaffolding "+modLabel+" on "+repo+" (leaves working tree clean)?", true)
			} else {
				proceed = confirm("5. Scaffold "+modLabel+" in "+*dir+"?", true)
			}
		}

		if proceed {
			if usePR {
				if *dryRun {
					if err := a.Enable(enableOpts); err != nil {
						return err
					}
					fmt.Fprintf(a.Out, "%s Would open a single GitHub PR (%s) on %s from a clean temporary worktree\n",
						st.Dim("[dry-run]"), modLabel, repo)
					if hasDependabot {
						a.ensureDependabotLabels(ctx, client, *dir, repo, true, true)
					}
				} else if err := a.enableViaPR(ctx, client, repoRoot, repo, enableOpts, hasDependabot); err != nil {
					return err
				}
			} else {
				if err := a.Enable(enableOpts); err != nil {
					return err
				}
				if hasDependabot {
					a.ensureDependabotLabels(ctx, client, *dir, repo, true, *dryRun)
				}
			}
		}
		fmt.Fprintln(a.Out)
	}

	if *dryRun {
		return nil
	}

	fmt.Fprintf(a.Out, "%s\n", st.Bold("=== Running doctor check ==="))
	return a.runDoctor(ctx, []string{"--dir", *dir, "--ci-user", *ciUser, repo})
}

// onboardRunnerLogins checks the reviewer logins used on this Mac and offers to set up missing ones.
// Antigravity and Codex always run on a self-hosted runner; Claude only if claudeOnMac.
// Only context cancellation is returned as an error; a failed login never aborts onboarding.
func (a *App) onboardRunnerLogins(ctx context.Context, ciUser string, claudeOnMac, yes, dryRun bool, confirm func(string, bool) bool) error {
	st := term.ForWriter(a.Out)
	fmt.Fprintf(a.Out, "%s\n", st.Bold("4c. Reviewer logins for "+ciUser+" (once per Mac, shared by all its runners)"))
	defer fmt.Fprintln(a.Out)
	if _, err := a.Exec.Output(ctx, "id", ciUser); err != nil {
		fmt.Fprintf(a.Out, "%s User %q is not on this Mac. On the runner's Mac, run: gaffer auth agy (and gaffer auth claude, if Claude runs there)\n", st.Yellow("!"), ciUser)
		return nil
	}
	mgr := a.newManager()
	for _, l := range macos.ReviewerLogins {
		if l.Name == "claude" && !claudeOnMac {
			continue
		}
		present, known := mgr.LoginStatus(ctx, ciUser, l)
		if present {
			fmt.Fprintf(a.Out, "%s %s login found\n", st.Green("✓"), l.Label)
			continue
		}
		cmd := "gaffer auth " + l.Name
		if ciUser != macos.DefaultCIUser {
			cmd += " --ci-user " + ciUser
		}
		if yes || dryRun {
			// Logins need a browser, so never start one unattended.
			state := "not set up"
			if !known {
				state = "not checked (needs sudo)"
			}
			fmt.Fprintf(a.Out, "%s %s login %s. Run interactively: %s\n", st.Yellow("!"), l.Label, state, cmd)
			continue
		}
		question := "   Log in to " + l.Label + " now?"
		if l.OptIn {
			question = "   Log in to " + l.Label + " now (only needed if you enable it as a reviewer)?"
		}
		if !confirm(question, !l.OptIn) {
			continue
		}
		if err := mgr.SetupLogin(ctx, l, macos.LoginOptions{
			CIUser: ciUser, In: a.In, Out: a.Out,
			Token: func() (string, error) { return a.claudeToken(ctx, false) },
		}); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			fmt.Fprintf(a.Out, "%s %v. Re-run later: %s\n", st.Yellow("!"), err, cmd)
		}
	}
	return nil
}
