package cli

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/meseer/gaffer/internal/gh"
	"github.com/meseer/gaffer/internal/templates"
	"github.com/meseer/gaffer/internal/term"
)

// EnableOptions controls workflow & config scaffolding in a caller repository.
type EnableOptions struct {
	Dir                 string
	Ref                 string
	Modules             []string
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
	for _, arg := range rawMods {
		for _, part := range strings.Split(arg, ",") {
			if m := strings.TrimSpace(strings.ToLower(part)); m != "" {
				modules = append(modules, m)
			}
		}
	}
	if err := a.Enable(EnableOptions{
		Dir:                 *dir,
		Ref:                 *ref,
		Modules:             modules,
		WithRetry:           *withRetry,
		WithConfig:          *withConfig,
		WithAgentsMD:        *withAgents,
		DependabotMergeOnly: *mergeOnly,
		Force:               *force,
		DryRun:              *dryRun,
	}); err != nil {
		return err
	}
	if !*dryRun {
		for _, m := range modules {
			if m == "dependabot" {
				a.checkDependabotSecretsAfterEnable(ctx, *dir)
				break
			}
		}
	}
	return nil
}

// checkDependabotSecretsAfterEnable runs best-effort checks after `gaffer enable dependabot`
// to remind the user about DEPENDABOT_MERGE_TOKEN and CLAUDE_CODE_OAUTH_TOKEN Dependabot parity.
func (a *App) checkDependabotSecretsAfterEnable(ctx context.Context, dir string) {
	st := term.ForWriter(a.Out)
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

	client := gh.Client{Exec: a.Exec}
	repo, err := client.DetectRepoFromGit(ctx, dir)
	if err != nil || repo == "" {
		return
	}
	actionsSecrets, errA := client.SecretNames(ctx, repo)
	depSecrets, errD := client.DependabotSecretNames(ctx, repo)
	if errA != nil || errD != nil {
		return
	}
	if !hasDependabotMergeApp(actionsSecrets) && (!actionsSecrets[dependabotMergeSecretName] || !depSecrets[dependabotMergeSecretName]) {
		fmt.Fprintf(a.Out, "%s Dependabot auto-merge credentials not configured yet — run: gaffer auth dependabot %s\n",
			st.Yellow("!"), repo)
	}
	if actionsSecrets[claudeOAuthSecretName] && !depSecrets[claudeOAuthSecretName] {
		fmt.Fprintf(a.Out, "%s %s is set for Actions only; mirror it so Dependabot PRs get Claude reviews: gaffer auth claude --dependabot %s\n",
			st.Yellow("!"), claudeOAuthSecretName, repo)
	}
}

func (a *App) Enable(opts EnableOptions) error {
	if opts.Ref == "" {
		opts.Ref = "v0"
	}
	if opts.Dir == "" {
		opts.Dir = "."
	}
	type plannedFile struct {
		rel      string
		tmpl     string
		literal  string
		data     any
		optional bool // never overwrite unless --force
	}
	var files []plannedFile

	for _, mod := range opts.Modules {
		switch mod {
		case "review":
			wfData := templates.WorkflowData{Ref: opts.Ref}
			files = append(files, plannedFile{
				rel:  filepath.Join(".github", "workflows", "review.yml"),
				tmpl: "review.yml.tmpl",
				data: wfData,
			})
			if opts.WithRetry {
				files = append(files, plannedFile{
					rel:  filepath.Join(".github", "workflows", "review-retry.yml"),
					tmpl: "review-retry.yml.tmpl",
					data: wfData,
				})
			}
		case "steward":
			wfData := templates.WorkflowData{Ref: opts.Ref}
			files = append(files, plannedFile{
				rel:  filepath.Join(".github", "workflows", "steward.yml"),
				tmpl: "steward.yml.tmpl",
				data: wfData,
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
			return fmt.Errorf("unknown module %q (available: review, steward, dependabot)", mod)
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

	st := term.ForWriter(a.Out)
	for _, f := range files {
		dest := filepath.Join(opts.Dir, f.rel)
		content := f.literal
		if f.tmpl != "" {
			var err error
			content, err = templates.Render(f.tmpl, f.data)
			if err != nil {
				return err
			}
		}
		_, statErr := os.Stat(dest)
		exists := statErr == nil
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
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dest, []byte(content), 0o644); err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "%s %s\n", st.Green("write"), f.rel)
	}
	return nil
}
