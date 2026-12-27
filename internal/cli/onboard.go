package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/meseer/gaffer/internal/gh"
	"github.com/meseer/gaffer/internal/ghapp"
	"github.com/meseer/gaffer/internal/macos"
	"github.com/meseer/gaffer/internal/plugins"
	"github.com/meseer/gaffer/internal/templates"
	"github.com/meseer/gaffer/internal/term"
)

func (a *App) runOnboard(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("onboard", flag.ContinueOnError)
	fs.SetOutput(a.Err)
	dir := fs.String("dir", ".", "Local repository checkout directory (for workflow scaffolding)")
	ref := fs.String("ref", "v0", "gaffer workflow ref to pin (e.g. v0 or v0.1.0-rc1)")
	modulesFlag := fs.String("modules", "", "Comma-separated modules to enable (review,steward,dependabot); default enables all")
	noSteward := fs.Bool("no-steward", false, "Skip weekly architecture steward module")
	noDependabot := fs.Bool("no-dependabot", false, "Skip Dependabot grouped updates & auto-merge module")
	ciUser := fs.String("ci-user", macos.DefaultCIUser, "Headless macOS runner user")
	skipRunner := fs.Bool("skip-runner", false, "Skip macOS runner registration and workflow runner settings")
	skipWorkflows := fs.Bool("skip-workflows", false, "Skip scaffolding .github/workflows/*")
	localOnly := fs.Bool("local", false, "Write scaffolded workflows into --dir without opening a GitHub PR")
	noPruneSchedule := fs.Bool("no-prune-schedule", false, "Do not auto-install the daily 04:30 disk prune LaunchDaemon")
	noPlugins := fs.Bool("no-plugins", false, "Do not auto-install Claude Code / Antigravity status plugins")
	withConfig := fs.Bool("with-config", false, "Also create starter .github/gaffer.yml")
	yes := fs.Bool("yes", false, "Accept sensible defaults without interactive prompts")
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
	var modules []string
	if !*skipWorkflows || explicitModules {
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
					modules = append(modules, m)
				default:
					return fmt.Errorf("unknown module %q in --modules (available: review, steward, dependabot)", m)
				}
			}
		} else {
			modules = append(modules, "review")
			if !*noSteward {
				modules = append(modules, "steward")
			}
			if !*noDependabot {
				modules = append(modules, "dependabot")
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

	prompter := term.NewPrompter(a.In, a.Out)
	confirm := func(question string, defaultYes bool) (bool, error) {
		if *yes {
			return defaultYes, nil
		}
		return prompter.Confirm(ctx, question, defaultYes)
	}

	st := term.ForWriter(a.Out)
	repoInfo, repoInfoErr := client.Repo(ctx, repo)
	isPublic := repoInfoErr == nil && !repoInfo.Private

	visTag := "private"
	if isPublic {
		visTag = "public"
	}
	fmt.Fprintf(a.Out, "\n%s %s %s\n", st.Cyan("◆"), st.Bold("gaffer onboard · "+repo), st.Dim("("+visTag+")"))

	hasModule := func(name string) bool {
		for _, m := range modules {
			if m == name {
				return true
			}
		}
		return false
	}
	hasReview := hasModule("review")
	hasSteward := hasModule("steward")
	hasDependabot := hasModule("dependabot")

	// Detect already-adopted gaffer workflows (even under --skip-workflows when --dir
	// matches repo, so F6 still offers Dependabot merge App credentials when needed)
	// and any existing custom Dependabot auto-merge workflow.
	adopted := map[string]string{}
	dirMatchesRepo := false
	if dirRepo, dErr := client.DetectRepoFromGit(ctx, *dir); dErr == nil && strings.EqualFold(dirRepo, repo) {
		dirMatchesRepo = true
	}
	if !*skipWorkflows || dirMatchesRepo {
		adopted = DetectGafferWorkflows(*dir)
	}
	var customDepWF *CustomDependabotWorkflow
	if !*skipWorkflows && hasDependabot && adopted["dependabot-merge"] == "" {
		customDepWF = DetectCustomDependabotMergeWorkflow(*dir)
	}

	if len(modules) > 0 {
		fmt.Fprintf(a.Out, "  %s %s\n", st.Dim("Modules:"), strings.Join(modules, ", "))
	}
	fmt.Fprintln(a.Out)

	// -------------------------------------------------------------------------
	// Phase 1: Automatic defaults (zero prompts — idempotent, reversible)
	// -------------------------------------------------------------------------
	fmt.Fprintf(a.Out, "%s %s\n", st.Cyan("▸"), st.Bold("Defaults & local setup"))

	if isPublic {
		if !*skipRunner {
			fmt.Fprintf(a.Out, "  %s Public repository: skipping self-hosted runner (using GitHub-hosted Claude Actions).\n", st.Cyan("•"))
		}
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
			fmt.Fprintf(a.Out, "  %s Could not inspect repository variables on %s (%v); set public-repo defaults manually before merging:\n",
				st.Yellow("!"), repo, vErr)
			for _, v := range wantVars {
				fmt.Fprintf(a.Out, "     %s\n", st.Cyan(varCmd(v)))
			}
		} else {
			for _, v := range wantVars {
				if strings.TrimSpace(vars[v.name]) != "" {
					continue
				}
				if *dryRun {
					fmt.Fprintf(a.Out, "  %s Would set %s=%s on %s\n", st.Dim("[dry-run]"), v.name, v.val, repo)
					continue
				}
				if err := client.SetVariable(ctx, repo, v.name, v.val); err != nil {
					fmt.Fprintf(a.Out, "  %s Could not set %s=%s on %s (%v); run: %s\n",
						st.Yellow("!"), v.name, v.val, repo, err, st.Cyan(varCmd(v)))
					continue
				}
				fmt.Fprintf(a.Out, "  %s Set %s=%s on %s\n", st.Green("✓"), v.name, v.val, repo)
			}
		}
	}

	// Auto-install missing TUI status plugins (zero-risk, idempotent; preserves legacy Claude plugin without re-prompting).
	if !*noPlugins {
		rep, repErr := plugins.Status(plugins.Options{HomeDir: a.HomeDir, Exec: a.Exec})
		needsClaude := repErr != nil || (rep.ClaudeDetected && !rep.ClaudeInstalled && !rep.ClaudeLegacyKept)
		agyHooksWithCustom := rep.AgyHookInstalled && rep.AgyCustomStatusLine
		needsAgy := repErr != nil || (rep.AgyDetected && !rep.AgyInstalled && !agyHooksWithCustom)
		if repErr == nil && !needsClaude && !needsAgy && (rep.ClaudeDetected || rep.AgyDetected) {
			if agyHooksWithCustom && !rep.AgyCustomStatusLineEnabled {
				fmt.Fprintf(a.Out, "  %s Antigravity hooks installed (custom statusLine in ~/.gemini/antigravity-cli/settings.json is disabled)\n", st.Yellow("!"))
			} else if rep.ClaudeLegacyKept {
				fmt.Fprintf(a.Out, "  %s TUI runner status plugins ready %s\n", st.Green("✓"), st.Dim("(keeping legacy Claude plugin)"))
			} else {
				fmt.Fprintf(a.Out, "  %s TUI runner status plugins already installed\n", st.Green("✓"))
			}
		} else if repErr != nil || rep.ClaudeDetected || rep.AgyDetected {
			if err := plugins.Install(plugins.Options{
				HomeDir:   a.HomeDir,
				Automatic: true,
				DryRun:    *dryRun,
				Out:       a.Out,
				Exec:      a.Exec,
			}); err != nil {
				fmt.Fprintf(a.Out, "  %s Status plugins skipped: %v\n", st.Yellow("!"), err)
			}
		}
	}

	// Report any already-adopted gaffer workflows upfront.
	for _, key := range []string{"review", "review-retry", "steward", "dependabot-merge"} {
		if rel, ok := adopted[key]; ok {
			fmt.Fprintf(a.Out, "  %s Adopted existing gaffer %s workflow (%s)\n", st.Green("✓"), key, st.Dim(rel))
		}
	}
	fmt.Fprintln(a.Out)

	// -------------------------------------------------------------------------
	// Phase 2: Decisions & interactive setup (only when input / sudo / browser needed)
	// -------------------------------------------------------------------------
	var removeFiles []string
	useGafferDependabotMerge := hasDependabot
	keptCustomDependabot := false

	if customDepWF != nil {
		fmt.Fprintf(a.Out, "%s %s\n", st.Cyan("▸"), st.Bold("Existing Dependabot auto-merge workflow"))
		if !customDepWF.SingleJob {
			// F2: multi-job workflow (e.g. ci.yml with an embedded auto-merge job) must
			// never be deleted whole; keep the file intact and tell the user which job to remove.
			fmt.Fprintf(a.Out, "  %s Found embedded Dependabot auto-merge job (%s) inside multi-job workflow %s.\n",
				st.Yellow("!"), strings.Join(customDepWF.MergeJobs, ", "), st.Bold(customDepWF.RelPath))
			fmt.Fprintf(a.Out, "  %s Keeping %s intact; remove the %s job by hand if you switch to gaffer's dependabot-merge.yml.\n",
				st.Cyan("•"), customDepWF.RelPath, strings.Join(customDepWF.MergeJobs, ", "))
			if *dryRun {
				fmt.Fprintf(a.Out, "  %s Would ask whether to also add gaffer's dependabot-merge.yml (keeping %s intact)\n\n",
					st.Dim("[dry-run]"), customDepWF.RelPath)
			} else if *yes {
				useGafferDependabotMerge = false
				keptCustomDependabot = true
				modules = removeModule(modules, "dependabot")
				hasDependabot = false
				fmt.Fprintf(a.Out, "  %s Skipped gaffer dependabot-merge.yml to avoid running two auto-merge jobs %s\n\n",
					st.Cyan("•"), st.Dim("(run interactively to enable alongside manual cleanup)"))
			} else {
				addGaffer, cErr := confirm("Also add gaffer's review-gated dependabot-merge.yml (remember to remove the "+strings.Join(customDepWF.MergeJobs, ", ")+" job from "+customDepWF.RelPath+")?", false)
				if cErr != nil {
					return cErr
				}
				if !addGaffer {
					useGafferDependabotMerge = false
					keptCustomDependabot = true
					modules = removeModule(modules, "dependabot")
					hasDependabot = false
					fmt.Fprintf(a.Out, "  %s Keeping existing %s job (no Dependabot merge App needed)\n\n",
						st.Green("✓"), strings.Join(customDepWF.MergeJobs, ", "))
				} else {
					fmt.Fprintf(a.Out, "  %s Will add .github/workflows/dependabot-merge.yml (leaving %s intact)\n\n",
						st.Green("✓"), customDepWF.RelPath)
				}
			}
		} else {
			fmt.Fprintf(a.Out, "  %s Found %s", st.Yellow("!"), st.Bold(customDepWF.RelPath))
			if customDepWF.WorkflowName != "" {
				fmt.Fprintf(a.Out, " %s", st.Dim("("+customDepWF.WorkflowName+")"))
			}
			fmt.Fprintln(a.Out)

			if *dryRun {
				fmt.Fprintf(a.Out, "  %s Would ask whether to replace %s with gaffer's review-gated workflow ([R]eplace / [k]eep / [c] Compare with AI)\n\n",
					st.Dim("[dry-run]"), customDepWF.RelPath)
			} else if *yes {
				// Unattended --yes never deletes a repo's custom workflow silently.
				useGafferDependabotMerge = false
				keptCustomDependabot = true
				modules = removeModule(modules, "dependabot")
				hasDependabot = false
				fmt.Fprintf(a.Out, "  %s Kept existing %s %s\n\n",
					st.Cyan("•"), customDepWF.RelPath, st.Dim("(run interactively to compare or replace with gaffer)"))
			} else {
				gafferDepYAML, _ := templates.Render("dependabot-merge.yml.tmpl", templates.DependabotWorkflowData{
					Ref:           *ref,
					WorkflowsList: FormatYAMLStringList(DetectWorkflowNames(*dir)),
				})
				compared := false
				for {
					opts := []term.ChoiceOption{
						{Key: 'r', Label: "Replace with gaffer", Default: true},
						{Key: 'k', Label: "Keep current"},
					}
					if !compared {
						opts = append(opts, term.ChoiceOption{Key: 'c', Label: "Compare with AI"})
					}
					choice, cErr := prompter.Choose(ctx, "Switch to gaffer's review-gated Dependabot auto-merge?", opts)
					if cErr != nil {
						if cErr == io.EOF {
							choice = 'k'
						} else {
							return cErr
						}
					}
					if choice == 'c' {
						ExplainDependabotReplacement(ctx, a.Exec, *customDepWF, gafferDepYAML, a.Out)
						compared = true
						continue
					}
					if choice == 'r' {
						removeFiles = append(removeFiles, customDepWF.RelPath)
						fmt.Fprintf(a.Out, "  %s Will replace %s with .github/workflows/dependabot-merge.yml in the onboarding PR\n\n",
							st.Green("✓"), customDepWF.RelPath)
					} else {
						useGafferDependabotMerge = false
						keptCustomDependabot = true
						modules = removeModule(modules, "dependabot")
						hasDependabot = false
						fmt.Fprintf(a.Out, "  %s Keeping %s (no Dependabot merge App needed)\n", st.Green("✓"), customDepWF.RelPath)
						if customDepWF.UsesAutoMerge {
							fmt.Fprintf(a.Out, "  %s %s\n", st.Dim("Tip:"), st.Dim("Add 'review' to your branch ruleset's required checks so GitHub auto-merge waits for gaffer review."))
						}
						fmt.Fprintln(a.Out)
					}
					break
				}
			}
		}
	}

	// Self-hosted macOS LaunchDaemon runner (private repos only).
	runnerAvailable := false
	runnerAdded := false
	if !isPublic && !*skipRunner {
		vars, err := client.Variables(ctx, repo)
		if err != nil {
			return fmt.Errorf("read runner settings for %s: %w", repo, err)
		}
		wantSpec := `["self-hosted","macOS","ARM64"]`
		hasReviewRunner := runsSelfHosted(vars["REVIEW_RUNNER"])
		if hasReviewRunner {
			wantSpec = vars["REVIEW_RUNNER"]
		}
		runners, err := client.Runners(ctx, repo)
		if err != nil {
			return fmt.Errorf("list runners for %s: %w", repo, err)
		}
		_, repoName, _ := gh.ValidateRepo(repo)
		// Prefer the repository-specific label when several Macs are registered.
		labels, _ := json.Marshal([]string{"self-hosted", repoName + "-ci"})
		if !hasReviewRunner && checkReviewRunnerMatch("runner", string(labels), runners) == nil {
			wantSpec = string(labels)
		}
		if checkReviewRunnerMatch("runner", wantSpec, runners) == nil {
			var existingNames []string
			for _, r := range runners {
				if r.Status == "online" {
					existingNames = append(existingNames, r.Name)
				}
			}
			runnerAvailable = true
			fmt.Fprintf(a.Out, "  %s Self-hosted review runner already online on %s (%s)\n\n",
				st.Green("✓"), repo, strings.Join(existingNames, ", "))
		} else {
			ok, cErr := confirm("Register headless macOS LaunchDaemon runner under "+*ciUser+" (uses sudo)?", true)
			if cErr != nil {
				return cErr
			}
			if ok {
				mgr := a.newManager()
				setReviewRunner := false
				if err := mgr.Add(ctx, macos.AddOptions{
					Repo:            repo,
					SetReviewRunner: &setReviewRunner,
					CIUser:          *ciUser,
					NoPruneSchedule: *noPruneSchedule,
					DryRun:          *dryRun,
					Out:             a.Out,
				}); err != nil {
					return err
				}
				runnerAvailable = true
				runnerAdded = true
				labels, _ := json.Marshal(macos.RunnerLabels(repoName+"-ci", mgr.Arch))
				wantSpec = string(labels)
				fmt.Fprintln(a.Out)
			}
		}
		if runnerAvailable {
			var settings []string
			detect := *skipWorkflows && !explicitModules
			if hasReview || (detect && adopted["review"] != "") || (detect && len(adopted) == 0) {
				settings = append(settings, "REVIEW_RUNNER")
			}
			if hasReview || (detect && adopted["review-retry"] != "") {
				settings = append(settings, "REVIEW_RETRY_RUNNER")
			}
			if hasSteward || (detect && adopted["steward"] != "") {
				settings = append(settings, "STEWARD_RUNNER")
			}
			if useGafferDependabotMerge || (detect && adopted["dependabot-merge"] != "") {
				settings = append(settings, "DEPENDABOT_MERGE_RUNNER")
			}
			for _, name := range settings {
				if vars[name] != "" {
					// Repair stale self-hosted labels when replacing a runner.
					if !runnerAdded || !runsSelfHosted(vars[name]) || checkReviewRunnerMatch(name, vars[name], runners) == nil {
						continue
					}
				}
				fmt.Fprintf(a.Out, "  %s %s=%s\n", st.Cyan("•"), name, wantSpec)
				if !*dryRun {
					if err := client.SetVariable(ctx, repo, name, wantSpec); err != nil {
						return fmt.Errorf("set %s on %s: %w", name, repo, err)
					}
				}
			}
		}
	}

	// Repository credentials (review App, per-repo Dependabot merge App, reviewer logins / Claude token).
	if secrets, err := client.SecretNames(ctx, repo); err == nil {
		fmt.Fprintf(a.Out, "%s %s\n", st.Cyan("▸"), st.Bold("Credentials & logins"))
		depSecrets, depSecErr := client.DependabotSecretNames(ctx, repo)
		repoHasDepConfig := hasDependabot || keptCustomDependabot || repoHasDependabot(ctx, client, *dir, repo)
		needDependabotMergeCreds := useGafferDependabotMerge || adopted["dependabot-merge"] != ""

		// 1. Per-account gaffer[bot] review App: auto-apply when saved in Keychain (0 browser clicks).
		if owner, _, oErr := gh.ValidateRepo(repo); oErr == nil {
			hasActionsApp := secrets[gafferAppIDSecretName] && secrets[gafferAppKeySecretName]
			hasDepApp := depSecErr == nil && depSecrets[gafferAppIDSecretName] && depSecrets[gafferAppKeySecretName]
			if hasActionsApp && (!repoHasDepConfig || hasDepApp) {
				fmt.Fprintf(a.Out, "  %s Review App (gaffer[bot]) already configured on %s\n", st.Green("✓"), repo)
			} else {
				store := ghapp.DefaultStore(a.Exec, a.HomeDir)
				creds, ok, lErr := store.Load(ctx, owner)
				if lErr != nil {
					fmt.Fprintf(a.Out, "  %s Could not load saved review App from %s: %v\n", st.Yellow("!"), store.Description(), lErr)
				} else if ok {
					scopeNote := ""
					if repoHasDepConfig {
						scopeNote = " (Actions + Dependabot)"
					}
					if *dryRun {
						fmt.Fprintf(a.Out, "  %s Would apply saved review App %s to %s%s\n", st.Dim("[dry-run]"), creds.BotLogin(), repo, scopeNote)
					} else {
						if err := applyReviewAppToRepo(ctx, client, repo, creds); err != nil {
							fmt.Fprintf(a.Out, "  %s Could not apply saved review App %s to %s: %v\n", st.Yellow("!"), creds.BotLogin(), repo, err)
						} else {
							mirrored := false
							if repoHasDepConfig {
								if mErr := mirrorReviewAppToDependabot(ctx, client, repo, creds); mErr != nil {
									fmt.Fprintf(a.Out, "  %s Could not mirror %s to Dependabot secrets on %s: %v\n", st.Yellow("!"), creds.BotLogin(), repo, mErr)
								} else {
									mirrored = true
								}
							}
							suffix := ""
							if mirrored {
								suffix = "; Actions + Dependabot"
							}
							fmt.Fprintf(a.Out, "  %s Applied saved review App %s to %s (%s, %s, %s%s)\n",
								st.Green("✓"), creds.BotLogin(), repo, gafferAppIDSecretName, gafferAppKeySecretName, gafferBotLoginVarName, suffix)
							if creds.Slug != "" {
								fmt.Fprintf(a.Out, "     %s If %s is not installed on 'All repositories', add %s at: %s\n",
									st.Dim("Note:"), creds.BotLogin(), repo, st.Cyan(ghapp.InstallURL(ghapp.DefaultGitHubHost, creds.Slug)))
							}
						}
					}
				} else if !hasActionsApp {
					fmt.Fprintf(a.Out, "  %s %s\n", st.Dim("•"),
						st.Dim("Optional: give reviews a dedicated gaffer[bot] identity (once per account) with `"+st.Cyan("gaffer auth app "+repo)+"`"))
				}
			}
		}

		// 2. Per-repo Dependabot auto-merge App (only when using gaffer's dependabot-merge).
		if needDependabotMergeCreds {
			hasMergeCreds := hasDependabotMergeApp(secrets) ||
				(secrets[dependabotMergeSecretName] && depSecErr == nil && depSecrets[dependabotMergeSecretName])
			if hasMergeCreds {
				fmt.Fprintf(a.Out, "  %s Dependabot auto-merge credentials already configured on %s\n", st.Green("✓"), repo)
			} else if *yes && !*dryRun {
				fmt.Fprintf(a.Out, "  %s Dependabot auto-merge credentials not configured yet — run interactively: %s\n",
					st.Yellow("!"), st.Cyan("gaffer auth dependabot "+repo))
			} else if *dryRun {
				depArgs := []string{"--dir", *dir, "--dry-run", repo}
				_ = a.runAuthDependabot(ctx, depArgs)
			} else {
				ok, cErr := confirm("Set up 1-click per-repo Dependabot merge App in your browser now?", true)
				if cErr != nil {
					return cErr
				}
				if ok {
					depArgs := []string{"--dir", *dir, repo}
					if err := a.runAuthDependabot(ctx, depArgs); err != nil {
						if ctx.Err() != nil {
							return err
						}
						fmt.Fprintf(a.Out, "  %s Dependabot merge App setup did not complete (%v). Re-run later: %s\n",
							st.Yellow("!"), err, st.Cyan("gaffer auth dependabot "+repo))
					}
				}
			}
		}

		// 3. Reviewer logins (private Mac runner) or CLAUDE_CODE_OAUTH_TOKEN (public / hosted Claude).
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
			if *dryRun {
				fmt.Fprintf(a.Out, "  %s Would offer to store %s: %s\n", st.Dim("[dry-run]"), claudeOAuthSecretName, st.Cyan(tokenCmd))
			} else if *yes {
				fmt.Fprintf(a.Out, "  %s %s is not set — run interactively: %s\n", st.Yellow("!"), claudeOAuthSecretName, st.Cyan(tokenCmd))
			} else {
				ok, cErr := confirm("Create "+claudeOAuthSecretName+" in your browser and store it on "+repo+" now?", true)
				if cErr != nil {
					return cErr
				}
				if ok {
					claudeArgs := []string{"--dir", *dir}
					if repoHasDepConfig {
						claudeArgs = append(claudeArgs, "--dependabot")
					}
					claudeArgs = append(claudeArgs, repo)
					if err := a.runAuthClaude(ctx, claudeArgs); err != nil {
						if ctx.Err() != nil {
							return err
						}
						fmt.Fprintf(a.Out, "  %s Claude token setup did not complete (%v). Re-run later: %s\n",
							st.Yellow("!"), err, st.Cyan(tokenCmd))
					}
				}
			}
		} else if repoHasDepConfig && depSecErr == nil && !depSecrets[claudeOAuthSecretName] {
			fmt.Fprintf(a.Out, "  %s %s is set for Actions only; mirror it so Dependabot PRs get Claude reviews: %s\n",
				st.Yellow("!"), claudeOAuthSecretName, st.Cyan("gaffer auth claude --dependabot "+repo))
		} else {
			fmt.Fprintf(a.Out, "  %s %s already configured on %s\n", st.Green("✓"), claudeOAuthSecretName, repo)
		}
		fmt.Fprintln(a.Out)
	}

	// -------------------------------------------------------------------------
	// Phase 3: Single-PR workflow scaffolding (automatic, zero redundant prompt)
	// -------------------------------------------------------------------------
	if !*skipWorkflows && (len(modules) > 0 || len(removeFiles) > 0) {
		fmt.Fprintf(a.Out, "%s %s\n", st.Cyan("▸"), st.Bold("Workflows & pull request"))
		modLabel := strings.Join(modules, ", ")
		enableOpts := EnableOptions{
			Dir:          *dir,
			Ref:          *ref,
			Modules:      modules,
			RemoveFiles:  removeFiles,
			WithRetry:    true,
			WithConfig:   *withConfig,
			WithAgentsMD: true,
			DryRun:       *dryRun,
		}
		repoRoot, prRepo, canPR := a.detectPRTarget(ctx, client, *dir)
		usePR := !*localOnly && canPR && strings.EqualFold(prRepo, repo)

		if usePR {
			if *dryRun {
				if err := a.Enable(enableOpts); err != nil {
					return err
				}
				fmt.Fprintf(a.Out, "  %s Would open a single GitHub PR (%s) on %s from a clean temporary worktree\n",
					st.Dim("[dry-run]"), modLabel, repo)
				if hasDependabot || keptCustomDependabot {
					a.ensureDependabotLabels(ctx, client, *dir, repo, hasDependabot, true)
				}
			} else if err := a.enableViaPR(ctx, client, repoRoot, repo, enableOpts, hasDependabot); err != nil {
				return err
			}
		} else {
			if err := a.Enable(enableOpts); err != nil {
				return err
			}
			if hasDependabot || keptCustomDependabot {
				a.ensureDependabotLabels(ctx, client, *dir, repo, hasDependabot, *dryRun)
			}
		}
		// Ensure Dependabot labels even if custom Dependabot workflow was kept (not passed to enableViaPR).
		if keptCustomDependabot && usePR && !*dryRun {
			a.ensureDependabotLabels(ctx, client, *dir, repo, false, false)
		}
		fmt.Fprintln(a.Out)
	}

	if *dryRun {
		return nil
	}

	fmt.Fprintf(a.Out, "%s %s\n", st.Cyan("▸"), st.Bold("Doctor check"))
	return a.runDoctor(ctx, []string{"--dir", *dir, "--ci-user", *ciUser, repo})
}

func removeModule(modules []string, target string) []string {
	var out []string
	for _, m := range modules {
		if m != target {
			out = append(out, m)
		}
	}
	return out
}

// onboardRunnerLogins checks the required reviewer logins used on this Mac and offers to set up
// missing ones. Opt-in providers (such as Codex) are never prompted during onboard; a tip is shown.
func (a *App) onboardRunnerLogins(ctx context.Context, ciUser string, claudeOnMac, yes, dryRun bool, confirm func(string, bool) (bool, error)) error {
	st := term.ForWriter(a.Out)
	if _, err := a.Exec.Output(ctx, "id", ciUser); err != nil {
		fmt.Fprintf(a.Out, "  %s User %q is not on this Mac. On the runner's Mac, run: %s\n",
			st.Yellow("!"), ciUser, st.Cyan("gaffer auth agy"))
		return nil
	}
	mgr := a.newManager()
	for _, l := range macos.ReviewerLogins {
		if l.Name == "claude" && !claudeOnMac {
			continue
		}
		present, known := mgr.LoginStatus(ctx, ciUser, l)
		if present {
			fmt.Fprintf(a.Out, "  %s %s login ready (%s)\n", st.Green("✓"), l.Label, ciUser)
			continue
		}
		cmd := "gaffer auth " + l.Name
		if ciUser != macos.DefaultCIUser {
			cmd += " --ci-user " + ciUser
		}
		if l.OptIn {
			fmt.Fprintf(a.Out, "  %s %s\n", st.Dim("•"), st.Dim("Optional "+l.Label+" reviewer not logged in (enable later with `"+cmd+"`)."))
			continue
		}
		if yes || dryRun {
			state := "not set up"
			if !known {
				state = "not checked (needs sudo)"
			}
			fmt.Fprintf(a.Out, "  %s %s login %s — run interactively: %s\n", st.Yellow("!"), l.Label, state, st.Cyan(cmd))
			continue
		}
		ok, cErr := confirm("Log "+ciUser+" in to "+l.Label+" now?", true)
		if cErr != nil {
			return cErr
		}
		if !ok {
			continue
		}
		if err := mgr.SetupLogin(ctx, l, macos.LoginOptions{
			CIUser: ciUser, In: a.In, Out: a.Out,
			Token: func() (string, error) { return a.claudeToken(ctx, false) },
		}); err != nil {
			if ctx.Err() != nil {
				return err
			}
			fmt.Fprintf(a.Out, "  %s %v. Re-run later: %s\n", st.Yellow("!"), err, st.Cyan(cmd))
		}
	}
	return nil
}
