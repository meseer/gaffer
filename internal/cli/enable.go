package cli

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/meseer/gaffer/internal/executil"
	"github.com/meseer/gaffer/internal/gh"
	"github.com/meseer/gaffer/internal/templates"
	"github.com/meseer/gaffer/internal/term"
)

// EnableOptions controls workflow & config scaffolding in a caller repository.
type EnableOptions struct {
	Dir                 string
	Ref                 string
	Modules             []string
	RemoveFiles         []string // repo-relative files to delete (e.g. replaced custom Dependabot auto-merge workflow)
	WithRetry           bool
	WithConfig          bool
	WithAgentsMD        bool
	DependabotMergeOnly bool // skip generating .github/dependabot.yml
	Force               bool
	DryRun              bool
}

func (a *App) runEnable(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("enable", flag.ContinueOnError)
	fs.SetOutput(a.Err)
	dir := fs.String("dir", ".", "Target repository directory")
	ref := fs.String("ref", "v0", "gaffer workflow ref to pin (e.g. v0 or v0.1.0-rc1)")
	withRetry := fs.Bool("retry", true, "Also create .github/workflows/review-retry.yml")
	withConfig := fs.Bool("with-config", false, "Create starter .github/gaffer.yml")
	withAgents := fs.Bool("with-agents-md", true, "Create AGENTS.md and CLAUDE.md if missing")
	mergeOnly := fs.Bool("merge-only", false, "For dependabot: only create dependabot-merge.yml without generating .github/dependabot.yml")
	localOnly := fs.Bool("local", false, "Write files into --dir without opening a GitHub PR")
	noAuth := fs.Bool("no-auth", false, "Skip interactive credential setup prompts after enabling dependabot")
	force := fs.Bool("force", false, "Overwrite existing files")
	dryRun := fs.Bool("dry-run", false, "Print planned writes without modifying files")
	fs.Usage = func() {
		fmt.Fprintln(a.Err, "Usage: gaffer enable [flags] <module>[,<module>...]")
		fmt.Fprintln(a.Err, "Available modules: review, steward, dependabot")
		fs.PrintDefaults()
	}
	if err := parseFlagsAnyOrder(fs, args); err != nil {
		return err
	}
	rawMods := fs.Args()
	if len(rawMods) == 0 {
		rawMods = []string{"review"}
	}
	var modules []string
	seenMods := map[string]bool{}
	for _, arg := range rawMods {
		for _, part := range strings.Split(arg, ",") {
			if m := strings.TrimSpace(strings.ToLower(part)); m != "" && !seenMods[m] {
				seenMods[m] = true
				modules = append(modules, m)
			}
		}
	}
	opts := EnableOptions{
		Dir:                 *dir,
		Ref:                 *ref,
		Modules:             modules,
		WithRetry:           *withRetry,
		WithConfig:          *withConfig,
		WithAgentsMD:        *withAgents,
		DependabotMergeOnly: *mergeOnly,
		Force:               *force,
		DryRun:              *dryRun,
	}

	hasDependabot := false
	for _, m := range modules {
		if m == "dependabot" {
			hasDependabot = true
			break
		}
	}

	client := gh.Client{Exec: a.Exec}
	repoRoot, repo, canPR := a.detectPRTarget(ctx, client, *dir)

	if !*localOnly && canPR {
		if *dryRun {
			if _, err := a.enableFiles(opts); err != nil {
				return err
			}
			st := term.ForWriter(a.Out)
			fmt.Fprintf(a.Out, "%s Would open a GitHub PR on %s from a clean temporary worktree (leaving %s untouched)\n",
				st.Dim("[dry-run]"), repo, *dir)
			if hasDependabot {
				a.ensureDependabotLabels(ctx, client, *dir, repo, !*mergeOnly, true)
			}
			return nil
		}
		if err := a.enableViaPR(ctx, client, repoRoot, repo, opts, hasDependabot); err != nil {
			return err
		}
		if hasDependabot {
			if err := a.checkDependabotSecretsAfterEnable(ctx, *dir, repo, true, !*noAuth); err != nil {
				return err
			}
		}
		return nil
	}

	written, err := a.enableFiles(opts)
	if err != nil {
		return err
	}
	if hasDependabot {
		targetRepo := repo
		if targetRepo == "" {
			targetRepo, _ = client.DetectRepoFromGit(ctx, *dir)
		}
		if targetRepo != "" {
			a.ensureDependabotLabels(ctx, client, *dir, targetRepo, !*mergeOnly, *dryRun)
		}
		if !*dryRun {
			if err := a.checkDependabotSecretsAfterEnable(ctx, *dir, targetRepo, false, !*noAuth); err != nil {
				return err
			}
		}
	}
	if !*dryRun && len(written) > 0 && repo != "" {
		st := term.ForWriter(a.Out)
		fmt.Fprintf(a.Out, "%s Wrote %d file(s) locally (--local). Commit and open a PR when ready (or re-run without --local to open a PR automatically).\n",
			st.Cyan("->"), len(written))
	}
	return nil
}

// detectPRTarget returns (repoRoot, owner/repo, true) only when dir is inside a real local git
// checkout with a GitHub origin remote and `gh` is authenticated.
func (a *App) detectPRTarget(ctx context.Context, client gh.Client, dir string) (string, string, bool) {
	if dir == "" {
		dir = "."
	}
	top, err := a.Exec.Output(ctx, "git", "-C", dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", false
	}
	repoRoot := strings.TrimSpace(top)
	if repoRoot == "" {
		return "", "", false
	}
	if _, err := os.Stat(filepath.Join(repoRoot, ".git")); err != nil {
		return "", "", false
	}
	repo, err := client.DetectRepoFromGit(ctx, repoRoot)
	if err != nil || repo == "" {
		return repoRoot, "", false
	}
	if err := client.AuthOK(ctx); err != nil {
		return repoRoot, repo, false
	}
	return repoRoot, repo, true
}

func (a *App) enableViaPR(ctx context.Context, client gh.Client, repoRoot, repo string, opts EnableOptions, hasDependabot bool) error {
	st := term.ForWriter(a.Out)
	defaultBranch := "main"
	if info, err := client.Repo(ctx, repo); err == nil && info.DefaultBranch != "" {
		defaultBranch = info.DefaultBranch
	}

	if err := a.Exec.Run(ctx, executil.RunOptions{Stdout: io.Discard, Stderr: io.Discard},
		"git", "-C", repoRoot, "fetch", "--quiet", "origin", defaultBranch); err != nil {
		return fmt.Errorf("fetch origin/%s: %w (pass --local to write files without opening a PR)", defaultBranch, err)
	}

	tmpWT, err := os.MkdirTemp("", "gaffer-enable-*")
	if err != nil {
		return fmt.Errorf("create temp worktree dir: %w", err)
	}
	defer os.RemoveAll(tmpWT)

	if err := a.Exec.Run(ctx, executil.RunOptions{Stdout: io.Discard, Stderr: a.Err},
		"git", "-C", repoRoot, "worktree", "add", "--quiet", "--detach", tmpWT, "origin/"+defaultBranch); err != nil {
		return fmt.Errorf("create temporary worktree from origin/%s: %w (pass --local to write files locally)", defaultBranch, err)
	}
	defer func() {
		_ = a.Exec.Run(ctx, executil.RunOptions{Stdout: io.Discard, Stderr: io.Discard},
			"git", "-C", repoRoot, "worktree", "remove", "--force", tmpWT)
	}()

	wtOpts := opts
	wtOpts.Dir = tmpWT

	// F1: remove replaced files BEFORE enableFiles so replacing a custom workflow that
	// shares a target filename (e.g. .github/workflows/dependabot-merge.yml) writes the
	// gaffer template to the freed path instead of skipping and deleting it.
	var preRemoved []string
	removedNames := map[string]string{}
	for _, rel := range opts.RemoveFiles {
		cleanRel := filepath.ToSlash(filepath.Clean(rel))
		full := filepath.Join(tmpWT, filepath.FromSlash(cleanRel))
		if _, statErr := os.Stat(full); statErr == nil {
			removedNames[cleanRel] = removedWorkflowName(tmpWT, cleanRel)
			if err := a.Exec.Run(ctx, executil.RunOptions{Stdout: io.Discard, Stderr: a.Err},
				"git", "-C", tmpWT, "rm", "-q", "--", cleanRel); err != nil {
				return fmt.Errorf("remove %s: %w", cleanRel, err)
			}
			preRemoved = append(preRemoved, cleanRel)
		}
	}

	written, err := a.enableFiles(wtOpts)
	if err != nil {
		return err
	}

	// Only report files as removed if enableFiles did not rewrite the same path.
	writtenSet := make(map[string]bool, len(written))
	for _, rel := range written {
		writtenSet[filepath.ToSlash(rel)] = true
	}
	var removed []string
	for _, rel := range preRemoved {
		if !writtenSet[rel] {
			removed = append(removed, rel)
			fmt.Fprintf(a.Out, "  %s %s\n", st.Yellow("remove"), rel)
		}
	}
	refs, err := a.updateRefsToRemoved(ctx, tmpWT, repo, removed, removedNames, false)
	if err != nil {
		return err
	}

	if hasDependabot {
		a.ensureDependabotLabels(ctx, client, tmpWT, repo, !opts.DependabotMergeOnly, false)
	}

	// F1: drop paths ignored by .gitignore / global excludes (e.g. CLAUDE.md, AGENTS.md)
	// before staging so one ignored optional file never aborts enable/onboard.
	staged := filterGitIgnored(ctx, a.Exec, tmpWT, written, a.Out)
	if len(staged) == 0 && len(removed) == 0 {
		if len(written) == 0 {
			fmt.Fprintf(a.Out, "  %s %s is already up to date on %s (no PR needed)\n", st.Green("✓"), repo, defaultBranch)
		} else {
			fmt.Fprintf(a.Out, "  %s All generated files on %s are ignored by .gitignore (no PR needed)\n", st.Yellow("!"), repo)
		}
		return nil
	}

	porcelain, err := a.Exec.Output(ctx, "git", "-C", tmpWT, "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return fmt.Errorf("check temporary worktree status: %w", err)
	}
	if strings.TrimSpace(porcelain) == "" {
		fmt.Fprintf(a.Out, "  %s %s is already up to date on %s (no PR needed)\n", st.Green("✓"), repo, defaultBranch)
		return nil
	}

	modSlug := strings.Join(opts.Modules, "-")
	branch := "gaffer/enable-" + modSlug
	if existing, _ := a.Exec.Output(ctx, "git", "-C", repoRoot, "ls-remote", "--heads", "origin", branch); strings.TrimSpace(existing) != "" {
		// F2: if an open PR already exists for this branch, reuse it rather than opening a duplicate PR.
		if openURL, err := a.Exec.Output(ctx, "gh", "pr", "list", "--repo", repo, "--head", branch, "--state", "open", "--json", "url", "--jq", ".[0].url"); err == nil {
			if existingURL := strings.TrimSpace(openURL); existingURL != "" {
				fmt.Fprintf(a.Out, "  %s Open PR already exists: %s (skipping duplicate PR)\n", st.Green("✓"), st.Cyan(existingURL))
				return nil
			}
		}
		branch = fmt.Sprintf("%s-%d", branch, time.Now().Unix())
	}

	title := fmt.Sprintf("Enable gaffer %s", strings.Join(opts.Modules, ", "))
	var bodyLines []string
	bodyLines = append(bodyLines, fmt.Sprintf("Generated automatically by `gaffer enable %s`.", strings.Join(opts.Modules, ",")))
	if len(staged) > 0 {
		bodyLines = append(bodyLines, "", "### Files")
		for _, rel := range staged {
			bodyLines = append(bodyLines, "- `"+filepath.ToSlash(rel)+"`")
		}
	}
	if len(removed) > 0 {
		bodyLines = append(bodyLines, "", "### Replaced / removed")
		for _, rel := range removed {
			bodyLines = append(bodyLines, "- `"+rel+"`")
		}
	}
	if len(refs.Updated) > 0 {
		bodyLines = append(bodyLines, "", "### Updated references", "These named a replaced workflow and now name gaffer's:")
		for _, rel := range refs.Updated {
			bodyLines = append(bodyLines, "- `"+rel+"`")
		}
	}
	if len(refs.Check) > 0 {
		bodyLines = append(bodyLines, "", "### Check by hand", "These may still mean a replaced workflow. They were not changed:")
		for _, line := range refs.Check {
			bodyLines = append(bodyLines, "- "+line)
		}
	}
	body := strings.Join(bodyLines, "\n") + "\n"

	if toAdd := append(append([]string{}, staged...), refs.Updated...); len(toAdd) > 0 {
		addArgs := append([]string{"-C", tmpWT, "add", "--"}, toAdd...)
		if err := a.Exec.Run(ctx, executil.RunOptions{Stdout: io.Discard, Stderr: a.Err},
			"git", addArgs...); err != nil {
			return fmt.Errorf("stage generated files: %w", err)
		}
	}
	if err := a.Exec.Run(ctx, executil.RunOptions{Stdout: io.Discard, Stderr: a.Err},
		"git", "-C", tmpWT, "commit", "-q", "-m", title); err != nil {
		return fmt.Errorf("commit generated files: %w", err)
	}
	if err := a.Exec.Run(ctx, executil.RunOptions{Stdout: io.Discard, Stderr: a.Err},
		"git", "-C", tmpWT, "push", "-q", "-u", "origin", "HEAD:refs/heads/"+branch); err != nil {
		return fmt.Errorf("push branch %s: %w", branch, err)
	}

	prURL, err := a.Exec.Output(ctx, "gh", "pr", "create",
		"--repo", repo,
		"--head", branch,
		"--base", defaultBranch,
		"--title", title,
		"--body", body,
	)
	if err != nil {
		return fmt.Errorf("open pull request for %s: %w", branch, err)
	}
	fmt.Fprintf(a.Out, "%s Opened PR: %s (working tree left clean)\n", st.Green("✓"), strings.TrimSpace(prURL))
	return nil
}

// filterGitIgnored removes any paths in written that git considers ignored in dir
// (via repo .gitignore or global excludesFile) and logs a skip line for each.
func filterGitIgnored(ctx context.Context, execRunner executil.Runner, dir string, written []string, out io.Writer) []string {
	if len(written) == 0 {
		return nil
	}
	var stdout bytes.Buffer
	stdin := strings.Join(written, "\x00") + "\x00"
	// git check-ignore exits 1 when none of the paths are ignored; inspect stdout regardless.
	_ = execRunner.Run(ctx, executil.RunOptions{
		Stdin:  strings.NewReader(stdin),
		Stdout: &stdout,
		Stderr: io.Discard,
	}, "git", "-C", dir, "check-ignore", "--stdin", "-z")
	if stdout.Len() == 0 {
		return written
	}
	ignored := map[string]bool{}
	for _, entry := range strings.Split(stdout.String(), "\x00") {
		if p := filepath.ToSlash(strings.TrimSpace(entry)); p != "" {
			ignored[p] = true
		}
	}
	if len(ignored) == 0 {
		return written
	}
	st := term.ForWriter(out)
	var kept []string
	for _, rel := range written {
		if ignored[filepath.ToSlash(rel)] {
			fmt.Fprintf(out, "%s  %s %s\n", st.Yellow("skip"), rel, st.Dim("(ignored by .gitignore)"))
			continue
		}
		kept = append(kept, rel)
	}
	return kept
}

// ensureDependabotLabels ensures every label referenced by .github/dependabot.yml exists on GitHub
// so Dependabot does not emit "labels don't exist" warnings on PRs.
func (a *App) ensureDependabotLabels(ctx context.Context, client gh.Client, dir, repo string, willGenerateConfig, dryRun bool) {
	labels := readLocalDependabotLabels(dir)
	if len(labels) == 0 && willGenerateConfig {
		labels = []string{"dependencies"}
	}
	if len(labels) == 0 {
		return
	}
	existing, err := client.Labels(ctx, repo)
	if err != nil {
		return
	}
	st := term.ForWriter(a.Out)
	for _, name := range labels {
		if existing[strings.ToLower(name)] {
			continue
		}
		color := "ededed"
		desc := "Used by Dependabot"
		if strings.EqualFold(name, "dependencies") {
			color = "0366d6"
			desc = "Pull requests that update a dependency file"
		}
		if dryRun {
			fmt.Fprintf(a.Out, "%s Would create missing GitHub label %q on %s\n", st.Dim("[dry-run]"), name, repo)
			continue
		}
		if err := client.CreateLabel(ctx, repo, name, color, desc); err != nil {
			fmt.Fprintf(a.Out, "%s Could not create label %q on %s: %v\n", st.Yellow("!"), name, repo, err)
			continue
		}
		fmt.Fprintf(a.Out, "%s Created missing GitHub label %s on %s\n", st.Green("✓"), st.Bold(name), repo)
	}
}

func isInteractiveReader(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// checkDependabotSecretsAfterEnable runs best-effort checks after `gaffer enable dependabot`
// to prompt for (or remind about) Dependabot auto-merge credentials and secret parity.
func (a *App) checkDependabotSecretsAfterEnable(ctx context.Context, dir, repo string, openedPR, allowAuthPrompt bool) error {
	st := term.ForWriter(a.Out)
	if !openedPR {
		hasLocalCfg := false
		for _, name := range []string{"dependabot.yml", "dependabot.yaml"} {
			if _, err := os.Stat(filepath.Join(dir, ".github", name)); err == nil {
				hasLocalCfg = true
				break
			}
		}
		if !hasLocalCfg {
			fmt.Fprintf(a.Out, "%s No .github/dependabot.yml found yet; add one so Dependabot opens grouped PRs (see docs/dependabot.md).\n", st.Yellow("!"))
		}
	}

	client := gh.Client{Exec: a.Exec}
	if repo == "" {
		var err error
		repo, err = client.DetectRepoFromGit(ctx, dir)
		if err != nil || repo == "" {
			return nil
		}
	}
	actionsSecrets, errA := client.SecretNames(ctx, repo)
	depSecrets, errD := client.DependabotSecretNames(ctx, repo)
	if errA != nil || errD != nil {
		return nil
	}
	if !hasDependabotMergeApp(actionsSecrets) && (!actionsSecrets[dependabotMergeSecretName] || !depSecrets[dependabotMergeSecretName]) {
		if allowAuthPrompt && isInteractiveReader(a.In) {
			fmt.Fprintf(a.Out, "%s Dependabot auto-merge credentials are not configured yet on %s.\n", st.Yellow("!"), repo)
			ok, pErr := term.NewPrompter(a.In, a.Out).Confirm(ctx, "Configure 1-click per-repo Dependabot merge App now?", true)
			if pErr != nil {
				return pErr
			}
			if !ok {
				fmt.Fprintf(a.Out, "  %s Skipped — run when ready: %s\n", st.Dim("•"), st.Cyan("gaffer auth dependabot "+repo))
			} else {
				if err := a.runAuthDependabot(ctx, []string{"--dir", dir, repo}); err != nil {
					return err
				}
			}
		} else {
			fmt.Fprintf(a.Out, "%s Dependabot auto-merge credentials not configured yet — run: gaffer auth dependabot %s\n",
				st.Yellow("!"), repo)
		}
	}
	if actionsSecrets[claudeOAuthSecretName] && !depSecrets[claudeOAuthSecretName] {
		fmt.Fprintf(a.Out, "%s %s is set for Actions only; mirror it so Dependabot PRs get Claude reviews: gaffer auth claude --dependabot %s\n",
			st.Yellow("!"), claudeOAuthSecretName, repo)
	}
	if actionsSecrets[gafferAppIDSecretName] && actionsSecrets[gafferAppKeySecretName] &&
		(!depSecrets[gafferAppIDSecretName] || !depSecrets[gafferAppKeySecretName]) {
		fmt.Fprintf(a.Out, "%s %s is set for Actions only; mirror it so Dependabot PRs post as gaffer[bot]: gaffer auth app --dependabot %s\n",
			st.Yellow("!"), gafferAppIDSecretName, repo)
	}
	return nil
}

func (a *App) Enable(opts EnableOptions) error {
	st := term.ForWriter(a.Out)
	// F1: remove replaced files BEFORE enableFiles so replacing a custom workflow at the
	// same path (e.g. .github/workflows/dependabot-merge.yml) writes the template cleanly.
	var preRemoved []string
	removedNames := map[string]string{}
	for _, rel := range opts.RemoveFiles {
		cleanRel := filepath.ToSlash(filepath.Clean(rel))
		full := filepath.Join(opts.Dir, filepath.FromSlash(cleanRel))
		if _, statErr := os.Stat(full); statErr != nil {
			continue
		}
		preRemoved = append(preRemoved, cleanRel)
		removedNames[cleanRel] = removedWorkflowName(opts.Dir, cleanRel)
		if !opts.DryRun {
			if err := os.Remove(full); err != nil {
				return fmt.Errorf("remove %s: %w", cleanRel, err)
			}
		}
	}
	written, err := a.enableFiles(opts)
	if err != nil {
		return err
	}
	writtenSet := make(map[string]bool, len(written))
	for _, rel := range written {
		writtenSet[filepath.ToSlash(rel)] = true
	}
	var removed []string
	for _, rel := range preRemoved {
		if writtenSet[rel] {
			continue
		}
		removed = append(removed, rel)
		if opts.DryRun {
			fmt.Fprintf(a.Out, "%s %s %s\n", st.Dim("[dry-run]"), st.Yellow("remove"), rel)
		} else {
			fmt.Fprintf(a.Out, "%s %s\n", st.Yellow("remove"), rel)
		}
	}
	repo, _ := gh.Client{Exec: a.Exec}.DetectRepoFromGit(context.Background(), opts.Dir)
	_, err = a.updateRefsToRemoved(context.Background(), opts.Dir, repo, removed, removedNames, opts.DryRun)
	return err
}

func (a *App) enableFiles(opts EnableOptions) ([]string, error) {
	if opts.Ref == "" {
		opts.Ref = "v0"
	}
	if opts.Dir == "" {
		opts.Dir = "."
	}
	type plannedFile struct {
		rel       string
		tmpl      string
		literal   string
		data      any
		optional  bool   // never overwrite unless --force
		gafferKey string // reusable gaffer workflow key for cross-filename adoption
	}
	var files []plannedFile

	for _, mod := range opts.Modules {
		switch mod {
		case "review":
			wfData := templates.WorkflowData{Ref: opts.Ref}
			files = append(files, plannedFile{
				rel:       filepath.Join(".github", "workflows", "review.yml"),
				tmpl:      "review.yml.tmpl",
				data:      wfData,
				gafferKey: "review",
			})
			if opts.WithRetry {
				files = append(files, plannedFile{
					rel:       filepath.Join(".github", "workflows", "review-retry.yml"),
					tmpl:      "review-retry.yml.tmpl",
					data:      wfData,
					gafferKey: "review-retry",
				})
			}
		case "steward":
			wfData := templates.WorkflowData{Ref: opts.Ref}
			files = append(files, plannedFile{
				rel:       filepath.Join(".github", "workflows", "steward.yml"),
				tmpl:      "steward.yml.tmpl",
				data:      wfData,
				gafferKey: "steward",
			})
		case "dependabot":
			workflows := DetectWorkflowNames(opts.Dir)
			files = append(files, plannedFile{
				rel:  filepath.Join(".github", "workflows", "dependabot-merge.yml"),
				tmpl: "dependabot-merge.yml.tmpl",
				data: templates.DependabotWorkflowData{
					Ref:           opts.Ref,
					WorkflowsList: FormatYAMLStringList(workflows),
				},
				gafferKey: "dependabot-merge",
			})
			if !opts.DependabotMergeOnly {
				// F3: never create .github/dependabot.yml when .github/dependabot.yaml already exists.
				yamlAlt := filepath.Join(opts.Dir, ".github", "dependabot.yaml")
				if _, err := os.Stat(yamlAlt); err == nil {
					fmt.Fprintf(a.Out, "%s  %s %s\n", term.ForWriter(a.Out).Yellow("skip"), filepath.Join(".github", "dependabot.yml"), term.ForWriter(a.Out).Dim("(already exists as .github/dependabot.yaml)"))
				} else {
					depYAML, _ := GenerateDependabotYML(opts.Dir)
					files = append(files, plannedFile{
						rel:      filepath.Join(".github", "dependabot.yml"),
						literal:  depYAML,
						optional: true,
					})
				}
			}
		default:
			return nil, fmt.Errorf("unknown module %q (available: review, steward, dependabot)", mod)
		}
	}

	if opts.WithConfig {
		files = append(files, plannedFile{
			rel:      filepath.Join(".github", "gaffer.yml"),
			tmpl:     "gaffer.yml.tmpl",
			optional: true,
		})
	}
	if opts.WithAgentsMD {
		files = append(files,
			plannedFile{
				rel:      "AGENTS.md",
				tmpl:     "agents.md.tmpl",
				optional: true,
			},
			plannedFile{
				rel:      "CLAUDE.md",
				literal:  "@AGENTS.md\n",
				optional: true,
			},
		)
	}

	removeSet := make(map[string]bool, len(opts.RemoveFiles))
	for _, rel := range opts.RemoveFiles {
		removeSet[filepath.ToSlash(filepath.Clean(rel))] = true
	}

	adopted := DetectGafferWorkflows(opts.Dir)
	st := term.ForWriter(a.Out)
	var written []string
	for _, f := range files {
		if f.gafferKey != "" {
			if existingRel, ok := adopted[f.gafferKey]; ok && existingRel != filepath.ToSlash(f.rel) {
				fmt.Fprintf(a.Out, "%s    %s %s\n", st.Dim("ok"), existingRel, st.Dim("(already runs gaffer "+f.gafferKey+")"))
				continue
			}
		}
		dest := filepath.Join(opts.Dir, f.rel)
		content := f.literal
		if f.tmpl != "" {
			var err error
			content, err = templates.Render(f.tmpl, f.data)
			if err != nil {
				return written, err
			}
		}
		_, statErr := os.Stat(dest)
		exists := statErr == nil && !(opts.DryRun && removeSet[filepath.ToSlash(f.rel)])
		if exists {
			if f.optional {
				// F10: Never overwrite repo-owned agent instructions or gaffer.yml, even with --force.
				fmt.Fprintf(a.Out, "%s  %s %s\n", st.Yellow("skip"), f.rel, st.Dim("(already exists)"))
				if f.rel == "AGENTS.md" {
					fmt.Fprintf(a.Out, "      %s\n", st.Dim("Make sure "+f.rel+" includes:"))
					for _, line := range strings.Split(strings.TrimSpace(content), "\n") {
						if strings.HasPrefix(line, "1.") || strings.HasPrefix(line, "2.") || strings.HasPrefix(line, "3.") {
							fmt.Fprintf(a.Out, "        %s\n", st.Dim(line))
						}
					}
				}
				continue
			}
			if !opts.Force {
				if prev, err := os.ReadFile(dest); err == nil && string(prev) == content {
					fmt.Fprintf(a.Out, "%s    %s %s\n", st.Dim("ok"), f.rel, st.Dim("(already up to date)"))
					continue
				}
				fmt.Fprintf(a.Out, "%s  %s %s\n", st.Yellow("skip"), f.rel, st.Dim("(already exists with local edits; pass --force to overwrite)"))
				continue
			}
		}
		if opts.DryRun {
			fmt.Fprintf(a.Out, "%s %s %s\n", st.Dim("[dry-run]"), st.Green("write"), f.rel)
			written = append(written, f.rel)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return written, err
		}
		if err := os.WriteFile(dest, []byte(content), 0o644); err != nil {
			return written, err
		}
		fmt.Fprintf(a.Out, "%s %s\n", st.Green("write"), f.rel)
		written = append(written, f.rel)
	}
	return written, nil
}
