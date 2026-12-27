package cli

import (
	"bufio"
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/meseer/gaffer/internal/executil"
	"github.com/meseer/gaffer/internal/gh"
	"github.com/meseer/gaffer/internal/ghapp"
	"github.com/meseer/gaffer/internal/macos"
	"github.com/meseer/gaffer/internal/term"
)

const (
	claudeOAuthSecretName      = "CLAUDE_CODE_OAUTH_TOKEN"
	gafferAppIDSecretName      = "GAFFER_APP_ID"
	gafferAppKeySecretName     = "GAFFER_APP_PRIVATE_KEY"
	gafferBotLoginVarName      = "GAFFER_BOT_LOGIN"
	dependabotMergeSecretName  = "DEPENDABOT_MERGE_TOKEN"
	dependabotAppIDSecretName  = "DEPENDABOT_APP_ID"
	dependabotAppKeySecretName = "DEPENDABOT_APP_PRIVATE_KEY"
)

func hasDependabotMergeApp(secrets map[string]bool) bool {
	return secrets[dependabotAppIDSecretName] && secrets[dependabotAppKeySecretName]
}

// minClaudeOAuthTokenLen guards against storing a truncated token (real Anthropic
// `sk-ant-oat01-...` tokens are ~108 characters; anything shorter than 80 chars was cut off).
const minClaudeOAuthTokenLen = 80

var (
	ansiCSIRe        = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	ansiOSCRe        = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	claudeOAuthTokRe = regexp.MustCompile(`sk-ant-oat01-[A-Za-z0-9_-]{20,}`)
	tokenContRe      = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

func (a *App) runAuth(ctx context.Context, args []string) error {
	if len(args) == 0 {
		a.printAuthUsage()
		return nil
	}
	switch args[0] {
	case "app":
		return a.runAuthApp(ctx, args[1:])
	case "claude":
		return a.runAuthClaude(ctx, args[1:])
	case "agy", "codex":
		return a.runAuthRunnerLogin(ctx, args[0], args[1:])
	case "dependabot":
		return a.runAuthDependabot(ctx, args[1:])
	case "help", "--help", "-h":
		a.printAuthUsage()
		return nil
	default:
		a.printAuthUsage()
		return fmt.Errorf("unknown auth provider %q (available: app, agy, claude, codex, dependabot)", args[0])
	}
}

func (a *App) printAuthUsage() {
	fmt.Fprint(a.Out, `Configure provider credentials and GitHub Apps for gaffer workflows.

Usage:
  gaffer auth app [flags] [owner/repo]          1-click per-account gaffer[bot] review App (saved in Keychain, reused across repos)
  gaffer auth agy                               Log the runner user in to Antigravity (once per Mac)
  gaffer auth claude                            Log the runner user in to Claude (once per Mac)
  gaffer auth codex                             Log the runner user in to Codex (once per Mac)
  gaffer auth claude <owner/repo>               Store CLAUDE_CODE_OAUTH_TOKEN as a repository secret instead, for
                                                GitHub-hosted runners such as public repos
                                                (auto-mirrors to Dependabot secrets when dependabot.yml exists)
  gaffer auth dependabot [flags] [owner/repo]   1-click per-repo Dependabot merge App (or --pat for pre-filled PAT)
`)
}

func (a *App) createGitHubApp(ctx context.Context, spec ghapp.ManifestSpec, opts ghapp.CreateOptions) (ghapp.AppCredentials, error) {
	if a.CreateAppFunc != nil {
		return a.CreateAppFunc(ctx, spec, opts)
	}
	return ghapp.CreateViaManifest(ctx, spec, opts)
}

func (a *App) runAuthApp(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("auth app", flag.ContinueOnError)
	fs.SetOutput(a.Err)
	dir := fs.String("dir", ".", "Repository directory used to detect owner/repo")
	appName := fs.String("name", "", "GitHub App name when creating a new App (default: <owner>-gaffer)")
	forceNew := fs.Bool("new", false, "Create a new GitHub App even if one is already saved locally")
	forceDependabot := fs.Bool("dependabot", false, "Also mirror GAFFER_APP_* to Dependabot secrets (auto-enabled when .github/dependabot.yml exists)")
	noDependabot := fs.Bool("no-dependabot", false, "Do not mirror GAFFER_APP_* to Dependabot secrets")
	dryRun := fs.Bool("dry-run", false, "Show planned actions without creating an App or setting secrets")
	if err := parseFlagsAnyOrder(fs, args); err != nil {
		return err
	}
	if *forceDependabot && *noDependabot {
		return fmt.Errorf("cannot pass both --dependabot and --no-dependabot")
	}
	repo, err := a.resolveRepoFromDir(ctx, *dir, fs.Args())
	if err != nil {
		return err
	}
	owner, _, err := gh.ValidateRepo(repo)
	if err != nil {
		return err
	}

	client := gh.Client{Exec: a.Exec}
	mirrorDependabot := *forceDependabot
	if !*forceDependabot && !*noDependabot {
		mirrorDependabot = repoHasDependabot(ctx, client, *dir, repo)
	}

	store := ghapp.DefaultStore(a.Exec, a.HomeDir)
	existing, hasSaved, loadErr := store.Load(ctx, owner)
	if loadErr != nil {
		return fmt.Errorf("load saved review App from %s: %w", store.Description(), loadErr)
	}
	willCreate := !hasSaved || *forceNew

	name := *appName
	if name == "" {
		name = ghapp.SanitizeAppName(owner + "-gaffer")
	}

	st := term.ForWriter(a.Out)
	if *dryRun {
		tag := st.Dim("[dry-run]")
		if willCreate {
			fmt.Fprintf(a.Out, "%s Would launch 1-click GitHub App Manifest to create %q (contents:read, pull_requests:write, issues:write, statuses:write, actions:write)\n", tag, name)
			fmt.Fprintf(a.Out, "%s Would save credentials in %s\n", tag, store.Description())
		} else {
			fmt.Fprintf(a.Out, "%s Would reuse saved review App %s (%s) from %s\n", tag, existing.BotLogin(), existing.Identifier(), store.Description())
		}
		fmt.Fprintf(a.Out, "%s Would configure %s, %s, and %s on %s\n", tag, gafferAppIDSecretName, gafferAppKeySecretName, gafferBotLoginVarName, repo)
		if mirrorDependabot {
			fmt.Fprintf(a.Out, "%s Would also mirror %s and %s to Dependabot secrets on %s\n", tag, gafferAppIDSecretName, gafferAppKeySecretName, repo)
		}
		return nil
	}

	// F4: verify repo access and gh auth before launching the browser manifest flow.
	if _, err := client.SecretNames(ctx, repo); err != nil {
		return fmt.Errorf("verify access to %s before configuring App: %w", repo, err)
	}

	creds := existing
	if willCreate {
		org := ""
		var targetID int64
		if info, rErr := client.Repo(ctx, repo); rErr == nil {
			targetID = info.Owner.ID
			if strings.EqualFold(info.Owner.Type, "Organization") {
				org = owner
			}
		} else if ownerType, err := client.OwnerType(ctx, owner); err == nil && strings.EqualFold(ownerType, "Organization") {
			org = owner
		}
		fmt.Fprintf(a.Out, "%s Launching 1-click GitHub App creation for %s...\n", st.Cyan("->"), st.Bold(name))
		fmt.Fprintf(a.Out, "   %s\n", st.Dim("Click 'Create GitHub App' in your browser, then install it on 'All repositories' (one-time per account)."))
		created, err := a.createGitHubApp(ctx, ghapp.ManifestSpec{
			Name:         name,
			HomepageURL:  "https://github.com/meseer/gaffer",
			Organization: org,
			Permissions: map[string]string{
				"contents":      "read",
				"pull_requests": "write",
				"issues":        "write",
				"statuses":      "write",
				"actions":       "write",
			},
		}, ghapp.CreateOptions{
			Out:                a.Out,
			RedirectToRepo:     true,
			InstallTargetID:    targetID,
			InstallInstruction: "On the next GitHub page, select 'All repositories' and click Install. This App is read-only on Contents and will be reused automatically for every future repo.",
			OpenURL: func(c context.Context, u string) error {
				return ghapp.OpenBrowser(c, a.Exec, u)
			},
		})
		if err != nil {
			return fmt.Errorf("create review GitHub App: %w", err)
		}
		if err := store.Save(ctx, owner, created); err != nil {
			return fmt.Errorf("save review App in %s: %w", store.Description(), err)
		}
		creds = created
		fmt.Fprintf(a.Out, "%s Created %s (%s) and saved in %s\n", st.Green("✓"), creds.BotLogin(), creds.Identifier(), store.Description())
		fmt.Fprintf(a.Out, "   %s Complete installation in the browser tab (%s) — choose 'All repositories'.\n",
			st.Dim("Next:"), ghapp.InstallURLForRepo(ghapp.DefaultGitHubHost, creds.Slug, targetID, 0))
		if creds.Slug != "" {
			fmt.Fprintf(a.Out, "   %s GitHub's App API does not support setting avatars automatically. Pick one from https://github.com/meseer/gaffer/tree/main/assets/avatars and upload it at %s\n",
				st.Dim("Avatar:"), ghapp.AppSettingsURL(ghapp.DefaultGitHubHost, org, creds.Slug))
		}
	} else {
		fmt.Fprintf(a.Out, "%s Reusing saved review App %s from %s (pass --new to create another)\n", st.Cyan("->"), st.Bold(creds.BotLogin()), store.Description())
	}

	if err := applyReviewAppToRepo(ctx, client, repo, creds); err != nil {
		return err
	}
	if mirrorDependabot {
		if err := mirrorReviewAppToDependabot(ctx, client, repo, creds); err != nil {
			if *forceDependabot {
				return fmt.Errorf("configured %s in Actions secrets, but mirroring to Dependabot secrets failed: %w", creds.BotLogin(), err)
			}
			fmt.Fprintf(a.Out, "%s Could not mirror %s to Dependabot secrets on %s: %v\n", st.Yellow("!"), creds.BotLogin(), repo, err)
		} else {
			fmt.Fprintf(a.Out, "%s Configured %s on %s (%s, %s, %s; Actions + Dependabot)\n",
				st.Green("✓"), creds.BotLogin(), repo, gafferAppIDSecretName, gafferAppKeySecretName, gafferBotLoginVarName)
			goto afterConfirm
		}
	}
	fmt.Fprintf(a.Out, "%s Configured %s on %s (%s, %s, %s)\n",
		st.Green("✓"), creds.BotLogin(), repo, gafferAppIDSecretName, gafferAppKeySecretName, gafferBotLoginVarName)
afterConfirm:
	if !willCreate && creds.Slug != "" {
		fmt.Fprintf(a.Out, "   %s If %s is not installed on 'All repositories', add %s at: %s\n",
			st.Dim("Note:"), creds.BotLogin(), repo, ghapp.InstallURL(ghapp.DefaultGitHubHost, creds.Slug))
	}
	return nil
}

func applyReviewAppToRepo(ctx context.Context, client gh.Client, repo string, creds ghapp.AppCredentials) error {
	if err := client.SetSecret(ctx, repo, gafferAppIDSecretName, creds.Identifier()); err != nil {
		return fmt.Errorf("set %s on %s: %w", gafferAppIDSecretName, repo, err)
	}
	if err := client.SetSecret(ctx, repo, gafferAppKeySecretName, creds.PEM); err != nil {
		return fmt.Errorf("set %s on %s: %w", gafferAppKeySecretName, repo, err)
	}
	if botLogin := creds.BotLogin(); botLogin != "" {
		if err := client.SetVariable(ctx, repo, gafferBotLoginVarName, botLogin); err != nil {
			return fmt.Errorf("set %s on %s: %w", gafferBotLoginVarName, repo, err)
		}
	}
	return nil
}

func mirrorReviewAppToDependabot(ctx context.Context, client gh.Client, repo string, creds ghapp.AppCredentials) error {
	if err := client.SetDependabotSecret(ctx, repo, gafferAppIDSecretName, creds.Identifier()); err != nil {
		return fmt.Errorf("set %s (Dependabot) on %s: %w", gafferAppIDSecretName, repo, err)
	}
	if err := client.SetDependabotSecret(ctx, repo, gafferAppKeySecretName, creds.PEM); err != nil {
		return fmt.Errorf("set %s (Dependabot) on %s: %w", gafferAppKeySecretName, repo, err)
	}
	return nil
}

// repoHasDependabot checks whether .github/dependabot.yml (or .yaml) exists in the
// repository, checking local dir first when its git origin matches repo, else GitHub API.
func repoHasDependabot(ctx context.Context, client gh.Client, dir, repo string) bool {
	if dir != "" {
		if localRepo, err := client.DetectRepoFromGit(ctx, dir); err == nil && strings.EqualFold(localRepo, repo) {
			for _, name := range []string{"dependabot.yml", "dependabot.yaml"} {
				if _, err := os.Stat(filepath.Join(dir, ".github", name)); err == nil {
					return true
				}
			}
			// Also check remote default branch in case local checkout is on an older branch.
		}
	}
	return client.RepoHasFile(ctx, repo, ".github/dependabot.yml") ||
		client.RepoHasFile(ctx, repo, ".github/dependabot.yaml")
}

func (a *App) runAuthClaude(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("auth claude", flag.ContinueOnError)
	fs.SetOutput(a.Err)
	dir := fs.String("dir", ".", "Repository directory used to detect owner/repo")
	ciUser := fs.String("ci-user", macos.DefaultCIUser, "macOS runner user to log in (without owner/repo)")
	fromStdin := fs.Bool("stdin", false, "Read CLAUDE_CODE_OAUTH_TOKEN directly from stdin without launching a browser")
	forceDependabot := fs.Bool("dependabot", false, "Also mirror token to Dependabot secrets (auto-enabled when .github/dependabot.yml exists)")
	noDependabot := fs.Bool("no-dependabot", false, "Do not mirror token to Dependabot secrets (Actions secrets only)")
	dryRun := fs.Bool("dry-run", false, "Show planned actions without running claude or setting secrets")
	if err := parseFlagsAnyOrder(fs, args); err != nil {
		return err
	}
	if *forceDependabot && *noDependabot {
		return fmt.Errorf("cannot pass both --dependabot and --no-dependabot")
	}
	// Without a repository, set up the runner's own login. Repository-only flags imply a repository.
	forRepo := len(fs.Args()) > 0 || *forceDependabot || *noDependabot
	fs.Visit(func(f *flag.Flag) { forRepo = forRepo || f.Name == "dir" })
	if !forRepo {
		login, _ := macos.FindReviewerLogin("claude")
		return a.newManager().SetupLogin(ctx, login, macos.LoginOptions{
			CIUser: *ciUser, Force: true, DryRun: *dryRun, In: a.In, Out: a.Out,
			Token: func() (string, error) { return a.claudeToken(ctx, *fromStdin) },
		})
	}
	repo, err := a.resolveRepoFromDir(ctx, *dir, fs.Args())
	if err != nil {
		return err
	}

	client := gh.Client{Exec: a.Exec}
	mirrorDependabot := *forceDependabot
	if !*forceDependabot && !*noDependabot {
		mirrorDependabot = repoHasDependabot(ctx, client, *dir, repo)
	}

	st := term.ForWriter(a.Out)
	if *dryRun {
		tag := st.Dim("[dry-run]")
		if *fromStdin {
			fmt.Fprintf(a.Out, "%s Would read %s from stdin and run: gh secret set %s --repo %s\n", tag, claudeOAuthSecretName, claudeOAuthSecretName, repo)
		} else {
			fmt.Fprintf(a.Out, "%s Would launch 'claude setup-token' (opens browser approval) and pipe the token to: gh secret set %s --repo %s\n", tag, claudeOAuthSecretName, repo)
		}
		if mirrorDependabot {
			fmt.Fprintf(a.Out, "%s Would also mirror to Dependabot secrets: gh secret set %s --app dependabot --repo %s\n", tag, claudeOAuthSecretName, repo)
		}
		return nil
	}

	token, err := a.claudeToken(ctx, *fromStdin)
	if err != nil {
		return err
	}

	fmt.Fprintf(a.Out, "\n%s Storing %s on %s...\n", st.Cyan("->"), claudeOAuthSecretName, repo)
	if err := client.SetSecret(ctx, repo, claudeOAuthSecretName, token); err != nil {
		return fmt.Errorf("set %s on %s: %w", claudeOAuthSecretName, repo, err)
	}
	if mirrorDependabot {
		fmt.Fprintf(a.Out, "%s Mirroring %s to Dependabot secrets on %s...\n", st.Cyan("->"), claudeOAuthSecretName, repo)
		if err := client.SetDependabotSecret(ctx, repo, claudeOAuthSecretName, token); err != nil {
			return fmt.Errorf("stored %s in Actions secrets, but mirroring to Dependabot secrets failed (pass --no-dependabot to skip): %w", claudeOAuthSecretName, err)
		}
		fmt.Fprintf(a.Out, "%s Configured %s on %s (Actions + Dependabot)\n", st.Green("✓"), claudeOAuthSecretName, repo)
		return nil
	}
	fmt.Fprintf(a.Out, "%s Configured %s on %s\n", st.Green("✓"), claudeOAuthSecretName, repo)
	return nil
}

// claudeToken returns a long-lived Claude OAuth token from stdin or `claude setup-token`.
func (a *App) claudeToken(ctx context.Context, fromStdin bool) (string, error) {
	st := term.ForWriter(a.Out)
	var token string
	if fromStdin {
		raw, err := io.ReadAll(a.In)
		if err != nil {
			return "", fmt.Errorf("read token from stdin: %w", err)
		}
		token = extractClaudeOAuthToken(string(raw))
		if token == "" {
			return "", fmt.Errorf("no valid Claude OAuth token (sk-ant-oat01-...) found on stdin")
		}
	} else {
		if _, err := a.Exec.LookPath("claude"); err != nil {
			return "", fmt.Errorf("'claude' CLI not found on PATH; install Claude Code first or pass a token via --stdin")
		}
		fmt.Fprintf(a.Out, "%s Opening Claude Code OAuth setup in your browser (%s)...\n", st.Cyan("->"), st.Bold("claude setup-token"))
		fmt.Fprintf(a.Out, "   %s\n\n", st.Dim("Approve in the browser; gaffer captures the token and never prints it."))

		var captured bytes.Buffer
		maskedOut := newTokenMaskWriter(a.Out)
		tee := io.MultiWriter(maskedOut, &captured)
		runOpts := executil.RunOptions{
			Stdin:  a.In,
			Stdout: tee,
			Stderr: tee,
		}
		var runErr error
		if _, err := a.Exec.LookPath("script"); err == nil {
			if runtime.GOOS == "darwin" {
				runErr = a.Exec.Run(ctx, runOpts, "script", "-q", "/dev/null", "claude", "setup-token")
			} else {
				runErr = a.Exec.Run(ctx, runOpts, "script", "-q", "-c", "claude setup-token", "/dev/null")
			}
		} else {
			runErr = a.Exec.Run(ctx, runOpts, "claude", "setup-token")
		}
		maskedOut.Flush()
		if runErr != nil {
			return "", fmt.Errorf("claude setup-token failed: %w", runErr)
		}

		token = extractClaudeOAuthToken(captured.String())
		if token == "" {
			fmt.Fprintf(a.Out, "\n%s Could not detect the token automatically from claude setup-token output.\n", st.Yellow("!"))
			fmt.Fprintf(a.Out, "Paste the sk-ant-oat01-... token (or press Enter to cancel): ")
			line, readErr := readSecretLine(ctx, a.In, a.Out)
			if readErr != nil {
				return "", readErr
			}
			token = extractClaudeOAuthToken(line)
			if token == "" {
				return "", fmt.Errorf("cancelled: no valid Claude OAuth token (sk-ant-oat01-...) provided")
			}
		}
	}
	return token, nil
}

// runAuthRunnerLogin handles providers that only have a per-Mac runner login (agy, codex).
func (a *App) runAuthRunnerLogin(ctx context.Context, name string, args []string) error {
	fs := flag.NewFlagSet("auth "+name, flag.ContinueOnError)
	fs.SetOutput(a.Err)
	ciUser := fs.String("ci-user", macos.DefaultCIUser, "macOS runner user to log in")
	dryRun := fs.Bool("dry-run", false, "Show planned actions without logging in")
	if err := parseFlagsAnyOrder(fs, args); err != nil {
		return err
	}
	if len(fs.Args()) > 0 {
		return fmt.Errorf("gaffer auth %s applies to every runner on this Mac; do not pass a repository", name)
	}
	login, ok := macos.FindReviewerLogin(name)
	if !ok {
		return fmt.Errorf("unknown reviewer %q", name)
	}
	return a.newManager().SetupLogin(ctx, login, macos.LoginOptions{
		CIUser: *ciUser, Force: true, DryRun: *dryRun, In: a.In, Out: a.Out,
	})
}

func (a *App) runAuthDependabot(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("auth dependabot", flag.ContinueOnError)
	fs.SetOutput(a.Err)
	dir := fs.String("dir", ".", "Repository directory used to detect owner/repo")
	appName := fs.String("name", "", "GitHub App name for the per-repo merge App (default: <owner>-gaffer-dependabot-<repo> or <owner>-gaffer-dep-<repo>)")
	usePAT := fs.Bool("pat", false, "Use a per-repo fine-grained PAT (pre-filled GitHub URL) instead of a per-repo GitHub App")
	fromStdin := fs.Bool("stdin", false, "Read DEPENDABOT_MERGE_TOKEN PAT directly from stdin")
	dryRun := fs.Bool("dry-run", false, "Show planned actions without creating an App or setting secrets")
	if err := parseFlagsAnyOrder(fs, args); err != nil {
		return err
	}
	repo, err := a.resolveRepoFromDir(ctx, *dir, fs.Args())
	if err != nil {
		return err
	}
	owner, repoName, err := gh.ValidateRepo(repo)
	if err != nil {
		return err
	}

	st := term.ForWriter(a.Out)
	if *usePAT || *fromStdin {
		return a.runAuthDependabotPAT(ctx, repo, *fromStdin, *dryRun)
	}

	name := *appName
	if name == "" {
		name = ghapp.DefaultMergeAppName(owner, repoName)
	}
	if *dryRun {
		tag := st.Dim("[dry-run]")
		fmt.Fprintf(a.Out, "%s Would launch 1-click GitHub App Manifest for single-repo merge App %q (contents:write, pull_requests:write, workflows:write)\n", tag, name)
		fmt.Fprintf(a.Out, "%s Would store %s and %s on %s (private key kept in memory only, never written to disk)\n", tag, dependabotAppIDSecretName, dependabotAppKeySecretName, repo)
		fmt.Fprintf(a.Out, "%s Would redirect browser to install the App pre-selected ONLY on %s\n", tag, repo)
		return nil
	}

	client := gh.Client{Exec: a.Exec}
	// F4 + F1: verify repo access and check for an existing DEPENDABOT_MERGE_TOKEN PAT before creating the App.
	existingSecrets, err := client.SecretNames(ctx, repo)
	if err != nil {
		return fmt.Errorf("verify access to %s before creating merge App: %w", repo, err)
	}
	existingDepSecrets, _ := client.DependabotSecretNames(ctx, repo)

	org := ""
	var targetID, repoID int64
	if info, rErr := client.Repo(ctx, repo); rErr == nil {
		targetID = info.Owner.ID
		repoID = info.ID
		if strings.EqualFold(info.Owner.Type, "Organization") {
			org = owner
		}
	} else if ownerType, err := client.OwnerType(ctx, owner); err == nil && strings.EqualFold(ownerType, "Organization") {
		org = owner
	}

	fmt.Fprintf(a.Out, "%s Launching 1-click per-repo Dependabot merge App creation for %s (%s)...\n", st.Cyan("->"), st.Bold(repo), name)
	fmt.Fprintf(a.Out, "   %s\n", st.Dim("1) Click 'Create GitHub App' in your browser."))
	if targetID > 0 && repoID > 0 {
		fmt.Fprintf(a.Out, "   %s\n", st.Dim("2) On the next page, '"+repoName+"' will be pre-selected — click Install (keeps blast radius to 1 repo)."))
	} else {
		fmt.Fprintf(a.Out, "   %s\n", st.Dim("2) On the next page, select 'Only select repositories' -> "+repoName+" -> Install (keeps blast radius to 1 repo)."))
	}

	installInstruction := fmt.Sprintf("On the next GitHub page, select 'Only select repositories' -> '%s' and click Install so this write-capable merge App stays scoped strictly to %s.", repoName, repo)
	if targetID > 0 && repoID > 0 {
		installInstruction = fmt.Sprintf("On the next GitHub page, verify ONLY '%s' is selected under 'Only select repositories' and click Install (keeps write access strictly to %s).", repoName, repo)
	}

	creds, err := a.createGitHubApp(ctx, ghapp.ManifestSpec{
		Name:         name,
		HomepageURL:  "https://github.com/meseer/gaffer",
		Organization: org,
		Permissions: map[string]string{
			"contents":      "write",
			"pull_requests": "write",
			"workflows":     "write",
		},
	}, ghapp.CreateOptions{
		Out:                a.Out,
		RedirectToRepo:     true,
		InstallTargetID:    targetID,
		InstallRepoID:      repoID,
		InstallInstruction: installInstruction,
		OpenURL: func(c context.Context, u string) error {
			return ghapp.OpenBrowser(c, a.Exec, u)
		},
	})
	if err != nil {
		return fmt.Errorf("create Dependabot merge App: %w", err)
	}

	fmt.Fprintf(a.Out, "%s Storing %s and %s on %s (key kept in memory only)...\n", st.Cyan("->"), dependabotAppIDSecretName, dependabotAppKeySecretName, repo)
	if err := client.SetSecret(ctx, repo, dependabotAppIDSecretName, creds.Identifier()); err != nil {
		return fmt.Errorf("set %s on %s: %w", dependabotAppIDSecretName, repo, err)
	}
	if err := client.SetSecret(ctx, repo, dependabotAppKeySecretName, creds.PEM); err != nil {
		return fmt.Errorf("set %s on %s: %w", dependabotAppKeySecretName, repo, err)
	}
	fmt.Fprintf(a.Out, "%s Configured per-repo merge App %s on %s (never expires, single-repo scope)\n", st.Green("✓"), creds.BotLogin(), repo)
	fmt.Fprintf(a.Out, "   %s Finish installing the App ONLY on %s at: %s\n",
		st.Dim("Install:"), repo, ghapp.InstallURLForRepo(ghapp.DefaultGitHubHost, creds.Slug, targetID, repoID))
	if creds.Slug != "" {
		fmt.Fprintf(a.Out, "   %s GitHub's App API does not support setting avatars automatically. Pick one from https://github.com/meseer/gaffer/tree/main/assets/avatars and upload it at %s\n",
			st.Dim("Avatar:"), ghapp.AppSettingsURL(ghapp.DefaultGitHubHost, org, creds.Slug))
	}

	// F1: warn if an older DEPENDABOT_MERGE_TOKEN PAT or pre-App caller workflow would shadow the new App.
	if existingSecrets[dependabotMergeSecretName] || existingDepSecrets[dependabotMergeSecretName] {
		fmt.Fprintf(a.Out, "%s %s is still set on %s and takes precedence over %s until deleted:\n",
			st.Yellow("!"), dependabotMergeSecretName, repo, dependabotAppIDSecretName)
		if existingSecrets[dependabotMergeSecretName] {
			fmt.Fprintf(a.Out, "   gh secret delete %s --repo %s\n", dependabotMergeSecretName, repo)
		}
		if existingDepSecrets[dependabotMergeSecretName] {
			fmt.Fprintf(a.Out, "   gh secret delete %s --app dependabot --repo %s\n", dependabotMergeSecretName, repo)
		}
	}
	if localRepo, rErr := client.DetectRepoFromGit(ctx, *dir); rErr == nil && strings.EqualFold(localRepo, repo) {
		wfPath := filepath.Join(*dir, ".github", "workflows", "dependabot-merge.yml")
		if raw, rErr := os.ReadFile(wfPath); rErr == nil && !strings.Contains(string(raw), dependabotAppIDSecretName) {
			fmt.Fprintf(a.Out, "%s %s does not pass %s yet; update it with: gaffer enable dependabot --force\n",
				st.Yellow("!"), wfPath, dependabotAppIDSecretName)
		}
	}
	return nil
}

func (a *App) runAuthDependabotPAT(ctx context.Context, repo string, fromStdin, dryRun bool) error {
	st := term.ForWriter(a.Out)
	patURL := ghapp.PreFilledPATURL(repo)
	if dryRun {
		tag := st.Dim("[dry-run]")
		fmt.Fprintf(a.Out, "%s Would open pre-filled PAT URL: %s\n", tag, patURL)
		fmt.Fprintf(a.Out, "%s Would store %s in both Actions and Dependabot secrets on %s:\n", tag, dependabotMergeSecretName, repo)
		fmt.Fprintf(a.Out, "  gh secret set %s --repo %s\n", dependabotMergeSecretName, repo)
		fmt.Fprintf(a.Out, "  gh secret set %s --app dependabot --repo %s\n", dependabotMergeSecretName, repo)
		return nil
	}

	var token string
	if fromStdin {
		raw, err := io.ReadAll(a.In)
		if err != nil {
			return fmt.Errorf("read token from stdin: %w", err)
		}
		token = strings.TrimSpace(string(raw))
	} else {
		fmt.Fprintf(a.Out, "%s Opening pre-filled fine-grained PAT page for %s...\n", st.Cyan("->"), st.Bold(repo))
		fmt.Fprintf(a.Out, "   %s\n", patURL)
		fmt.Fprintf(a.Out, "   %s\n", st.Dim("Permissions (Contents, Pull requests, Workflows write) are pre-filled. Choose 'Only select repositories' -> "+repo+", generate, and paste below."))
		_ = ghapp.OpenBrowser(ctx, a.Exec, patURL)
		fmt.Fprintf(a.Out, "\nPaste the PAT (or press Enter to cancel): ")
		var readErr error
		token, readErr = readSecretLine(ctx, a.In, a.Out)
		if readErr != nil {
			return readErr
		}
	}
	if len(token) < 20 || strings.ContainsAny(token, " \t\r\n") {
		return fmt.Errorf("invalid or empty token for %s (expected a single-line GitHub fine-grained PAT)", dependabotMergeSecretName)
	}

	client := gh.Client{Exec: a.Exec}
	fmt.Fprintf(a.Out, "%s Storing %s in Actions secrets on %s...\n", st.Cyan("->"), dependabotMergeSecretName, repo)
	if err := client.SetSecret(ctx, repo, dependabotMergeSecretName, token); err != nil {
		return fmt.Errorf("set %s (Actions) on %s: %w", dependabotMergeSecretName, repo, err)
	}
	fmt.Fprintf(a.Out, "%s Storing %s in Dependabot secrets on %s...\n", st.Cyan("->"), dependabotMergeSecretName, repo)
	if err := client.SetDependabotSecret(ctx, repo, dependabotMergeSecretName, token); err != nil {
		return fmt.Errorf("stored %s in Actions secrets, but Dependabot secret failed: %w", dependabotMergeSecretName, err)
	}
	fmt.Fprintf(a.Out, "%s Configured %s on %s (Actions + Dependabot)\n", st.Green("✓"), dependabotMergeSecretName, repo)
	return nil
}

func readSecretLine(ctx context.Context, in io.Reader, out io.Writer) (string, error) {
	if f, ok := in.(*os.File); ok {
		if info, err := f.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
			cmd := exec.Command("stty", "-echo")
			cmd.Stdin = f
			if cmd.Run() == nil {
				defer func() {
					restore := exec.Command("stty", "echo")
					restore.Stdin = f
					_ = restore.Run()
					if out != nil {
						fmt.Fprintln(out)
					}
				}()
			}
		}
	}
	ch := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(in).ReadString('\n')
		ch <- strings.TrimSpace(line)
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case val := <-ch:
		return val, nil
	}
}

// minPTYWrapWidth is the minimum visible width of a line containing a Claude OAuth token
// before the next line is treated as a terminal-width continuation rather than separate output.
const minPTYWrapWidth = 72

// extractClaudeOAuthToken finds a `sk-ant-oat01-...` token in plain or PTY-wrapped ANSI output.
func extractClaudeOAuthToken(raw string) string {
	clean := ansiOSCRe.ReplaceAllString(raw, "")
	clean = ansiCSIRe.ReplaceAllString(clean, "")
	clean = strings.ReplaceAll(clean, "\r\n", "\n")
	clean = strings.ReplaceAll(clean, "\r", "")

	lines := strings.Split(clean, "\n")
	for i := 0; i < len(lines); i++ {
		rawLine := lines[i]
		trimmed := strings.TrimSpace(rawLine)
		idx := strings.Index(trimmed, "sk-ant-oat01-")
		if idx < 0 {
			continue
		}
		candidate := trimmed[idx:]
		// S2: Only join a continuation line when the preceding line actually filled
		// the terminal column width (real PTY wrap), so a short word like "Done" on
		// the following line is never appended to the token.
		prevLen := len(strings.TrimRight(rawLine, " \t"))
		for j := i + 1; j < len(lines) && prevLen >= minPTYWrapWidth; j++ {
			nextRaw := lines[j]
			next := strings.TrimSpace(nextRaw)
			if next == "" || !tokenContRe.MatchString(next) {
				break
			}
			candidate += next
			prevLen = len(strings.TrimRight(nextRaw, " \t"))
		}
		if m := claudeOAuthTokRe.FindString(candidate); len(m) >= minClaudeOAuthTokenLen {
			return m
		}
	}
	if m := claudeOAuthTokRe.FindString(clean); len(m) >= minClaudeOAuthTokenLen {
		return m
	}
	return ""
}

// tokenMaskWriter buffers only lines that may contain a Claude OAuth token so interactive
// prompts flush immediately while `sk-ant-oat01-...` values (including PTY-wrapped continuations)
// are redacted before reaching terminal scrollback (S1).
type tokenMaskWriter struct {
	dst          io.Writer
	buf          bytes.Buffer
	redactNextLn bool
}

func newTokenMaskWriter(dst io.Writer) *tokenMaskWriter {
	return &tokenMaskWriter{dst: dst}
}

func (w *tokenMaskWriter) Write(p []byte) (int, error) {
	if _, err := w.buf.Write(p); err != nil {
		return 0, err
	}
	for {
		data := w.buf.Bytes()
		nl := bytes.IndexByte(data, '\n')
		if nl < 0 {
			// Flush partial non-token lines immediately so interactive prompts stay responsive.
			s := string(data)
			if !w.redactNextLn && !strings.Contains(s, "sk-ant-") && !mayBeTokenPrefix(s) {
				_, _ = w.dst.Write(data)
				w.buf.Reset()
			}
			break
		}
		line := string(data[:nl+1])
		w.buf.Next(nl + 1)
		w.emitLine(line)
	}
	return len(p), nil
}

func (w *tokenMaskWriter) Flush() {
	if w.buf.Len() > 0 {
		w.emitLine(w.buf.String())
		w.buf.Reset()
	}
}

func (w *tokenMaskWriter) emitLine(line string) {
	plain := ansiCSIRe.ReplaceAllString(ansiOSCRe.ReplaceAllString(line, ""), "")
	trimmed := strings.TrimSpace(strings.TrimRight(plain, "\r\n"))
	if w.redactNextLn {
		if trimmed != "" && tokenContRe.MatchString(trimmed) {
			w.redactNextLn = len(strings.TrimRight(plain, "\r\n \t")) >= minPTYWrapWidth
			return
		}
		w.redactNextLn = false
	}
	if strings.Contains(line, "sk-ant-oat01-") {
		redacted := claudeOAuthTokRe.ReplaceAllString(line, "sk-ant-oat01-***REDACTED***")
		tokLen := 0
		if m := claudeOAuthTokRe.FindString(plain); m != "" {
			tokLen = len(m)
		}
		if redacted == line {
			// Short fragment before PTY wrap.
			idx := strings.Index(line, "sk-ant-oat01-")
			redacted = line[:idx] + "sk-ant-oat01-***REDACTED***\n"
		}
		// Keep masking the next line if the token filled the line OR looks wrapped mid-token (<80 chars).
		w.redactNextLn = len(strings.TrimRight(plain, "\r\n \t")) >= minPTYWrapWidth || tokLen < minClaudeOAuthTokenLen
		_, _ = io.WriteString(w.dst, redacted)
		return
	}
	_, _ = io.WriteString(w.dst, line)
}

func mayBeTokenPrefix(s string) bool {
	const prefix = "sk-ant-oat01-"
	for i := 1; i < len(prefix) && i <= len(s); i++ {
		if strings.HasSuffix(s, prefix[:i]) {
			return true
		}
	}
	return false
}
