package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/meseer/gaffer/internal/executil"
	"github.com/meseer/gaffer/internal/term"
)

var gafferWorkflowUsesRe = regexp.MustCompile(
	`(?m)^\s*uses\s*:\s*['"]?meseer/gaffer/\.github/workflows/(review|review-retry|steward|dependabot-merge)\.yml@`,
)

// CustomDependabotWorkflow describes an existing non-gaffer Dependabot auto-merge workflow.
type CustomDependabotWorkflow struct {
	RelPath         string
	WorkflowName    string
	Content         string
	SingleJob       bool     // true only when the auto-merge job is the workflow's sole job (safe for whole-file replace)
	MergeJobs       []string // job IDs containing Dependabot auto-merge steps
	UsesGitHubToken bool
	UsesAutoMerge   bool
	UsesFetchMeta   bool
	HoldsMajorOnly  bool
}

// DetectGafferWorkflows scans .github/workflows/*.{yml,yaml} under dir for workflows
// that already invoke reusable meseer/gaffer workflows under any filename.
// Returns a map from workflow key ("review", "review-retry", "steward", "dependabot-merge")
// to its repository-relative path.
func DetectGafferWorkflows(dir string) map[string]string {
	found := map[string]string{}
	wfDir := filepath.Join(dir, ".github", "workflows")
	entries, err := os.ReadDir(wfDir)
	if err != nil {
		return found
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		lower := strings.ToLower(e.Name())
		if strings.HasSuffix(lower, ".yml") || strings.HasSuffix(lower, ".yaml") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		raw, err := os.ReadFile(filepath.Join(wfDir, name))
		if err != nil {
			continue
		}
		for _, m := range gafferWorkflowUsesRe.FindAllStringSubmatch(string(raw), -1) {
			if len(m) == 2 {
				key := m[1]
				if _, exists := found[key]; !exists {
					found[key] = filepath.ToSlash(filepath.Join(".github", "workflows", name))
				}
			}
		}
	}
	return found
}

// workflowJobs extracts top-level job IDs and their YAML bodies from a GitHub Actions workflow.
func workflowJobs(text string) ([]string, map[string]string) {
	lines := strings.Split(text, "\n")
	var names []string
	bodies := map[string]string{}
	inJobs := false
	jobIndent := -1
	curJob := ""
	var curLines []string

	flush := func() {
		if curJob != "" {
			bodies[curJob] = strings.Join(curLines, "\n")
			curJob = ""
			curLines = nil
		}
	}

	for _, raw := range lines {
		cleaned := stripYAMLComment(strings.TrimRight(raw, "\r"))
		trimmed := strings.TrimSpace(cleaned)
		if trimmed == "" {
			if curJob != "" {
				curLines = append(curLines, raw)
			}
			continue
		}
		indent := len(cleaned) - len(strings.TrimLeft(cleaned, " "))
		if !inJobs {
			if indent == 0 && (trimmed == "jobs:" || strings.HasPrefix(trimmed, "jobs:")) {
				inJobs = true
			}
			continue
		}
		if indent == 0 {
			flush()
			break
		}
		if jobIndent < 0 {
			jobIndent = indent
		}
		if indent == jobIndent {
			if idx := strings.IndexByte(trimmed, ':'); idx > 0 {
				flush()
				curJob = unquoteYAML(strings.TrimSpace(trimmed[:idx]))
				if curJob != "" {
					names = append(names, curJob)
					curLines = []string{raw}
				}
				continue
			}
		}
		if curJob != "" {
			curLines = append(curLines, raw)
		}
	}
	flush()
	return names, bodies
}

func jobLooksLikeDependabotMerge(body string) bool {
	lower := strings.ToLower(body)
	hasFetchMeta := strings.Contains(lower, "dependabot/fetch-metadata")
	hasDependabotActor := strings.Contains(lower, "dependabot[bot]")
	hasMerge := strings.Contains(lower, "gh pr merge") ||
		strings.Contains(lower, "enablepullrequestautomerge") ||
		strings.Contains(lower, "automerge-action") ||
		strings.Contains(lower, "action-dependabot-auto-merge")
	return (hasFetchMeta || hasDependabotActor) && hasMerge
}

// isDedicatedCustomDependabotMergeContent reports whether a workflow YAML is a
// dedicated single-job non-gaffer Dependabot auto-merge workflow (safe to skip in
// DetectWorkflowNames and safe to offer whole-file replacement).
func isDedicatedCustomDependabotMergeContent(text string) bool {
	if gafferWorkflowUsesRe.MatchString(text) {
		return false
	}
	jobNames, bodies := workflowJobs(text)
	if len(jobNames) != 1 {
		return false
	}
	return jobLooksLikeDependabotMerge(bodies[jobNames[0]])
}

// DetectCustomDependabotMergeWorkflow returns the first non-gaffer Dependabot
// auto-merge workflow found under .github/workflows/, preferring dedicated
// single-job workflows over multi-job CI workflows with an embedded merge job.
func DetectCustomDependabotMergeWorkflow(dir string) *CustomDependabotWorkflow {
	wfDir := filepath.Join(dir, ".github", "workflows")
	entries, err := os.ReadDir(wfDir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		lower := strings.ToLower(e.Name())
		if strings.HasSuffix(lower, ".yml") || strings.HasSuffix(lower, ".yaml") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	var embeddedFallback *CustomDependabotWorkflow
	for _, name := range names {
		raw, err := os.ReadFile(filepath.Join(wfDir, name))
		if err != nil {
			continue
		}
		text := string(raw)
		if gafferWorkflowUsesRe.MatchString(text) {
			continue
		}
		jobNames, bodies := workflowJobs(text)
		var mergeJobs []string
		for _, j := range jobNames {
			if jobLooksLikeDependabotMerge(bodies[j]) {
				mergeJobs = append(mergeJobs, j)
			}
		}
		if len(mergeJobs) == 0 {
			continue
		}
		lower := strings.ToLower(text)
		wf := &CustomDependabotWorkflow{
			RelPath:         filepath.ToSlash(filepath.Join(".github", "workflows", name)),
			WorkflowName:    extractWorkflowName(text),
			Content:         text,
			SingleJob:       len(jobNames) == 1 && len(mergeJobs) == 1,
			MergeJobs:       mergeJobs,
			UsesGitHubToken: strings.Contains(text, "secrets.GITHUB_TOKEN") || strings.Contains(lower, "github.token"),
			UsesAutoMerge:   strings.Contains(lower, "pr merge --auto") || strings.Contains(lower, "enablepullrequestautomerge"),
			UsesFetchMeta:   strings.Contains(lower, "dependabot/fetch-metadata"),
			HoldsMajorOnly:  strings.Contains(lower, "semver-major"),
		}
		if wf.SingleJob {
			return wf
		}
		if embeddedFallback == nil {
			embeddedFallback = wf
		}
	}
	return embeddedFallback
}

func extractWorkflowName(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if m := workflowNameLineRe.FindStringSubmatch(strings.TrimRight(line, "\r")); len(m) == 2 {
			return unquoteYAML(stripYAMLComment(m[1]))
		}
	}
	return ""
}

// ExplainDependabotReplacement prints a concise, plain-English comparison between
// an existing custom Dependabot auto-merge workflow and gaffer's workflow.
// Uses a local AI CLI (claude or agy) when available, with a deterministic fallback.
func ExplainDependabotReplacement(ctx context.Context, execRunner executil.Runner, wf CustomDependabotWorkflow, gafferYAML string, out io.Writer) {
	st := term.ForWriter(out)
	provider, summary, err := runAIComparison(ctx, execRunner, wf, gafferYAML, out)
	if err == nil && strings.TrimSpace(summary) != "" {
		fmt.Fprintf(out, "\n  %s\n", st.Bold("Comparison ("+provider+"):"))
		for _, line := range strings.Split(strings.TrimSpace(summary), "\n") {
			fmt.Fprintf(out, "    %s\n", line)
		}
		fmt.Fprintln(out)
		return
	}
	if provider != "" && err != nil {
		fmt.Fprintf(out, "  %s AI comparison via %s unavailable (%v); showing built-in summary:\n", st.Dim("•"), provider, err)
	}
	fmt.Fprintf(out, "\n  %s\n", st.Bold("What changes if you switch to gaffer:"))
	for _, bullet := range DeterministicDependabotComparison(wf) {
		fmt.Fprintf(out, "    %s %s\n", st.Cyan("•"), bullet)
	}
	fmt.Fprintln(out)
}

func runAIComparison(ctx context.Context, execRunner executil.Runner, wf CustomDependabotWorkflow, gafferYAML string, out io.Writer) (string, string, error) {
	if execRunner == nil {
		return "", "", fmt.Errorf("no runner")
	}
	st := term.ForWriter(out)
	prompt := buildComparisonPrompt(wf, gafferYAML)
	aiCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	if _, err := execRunner.LookPath("claude"); err == nil {
		fmt.Fprintf(out, "  %s Comparing %s with gaffer's workflow using %s...\n", st.Cyan("▸"), wf.RelPath, st.Bold("claude"))
		var stdout, stderr bytes.Buffer
		err := execRunner.Run(aiCtx, executil.RunOptions{
			Stdin:  strings.NewReader(prompt),
			Stdout: &stdout,
			Stderr: &stderr,
		}, "claude", "-p", "--output-format", "text", "--no-session-persistence", "--disable-slash-commands", "--tools", "")
		if err != nil {
			msg := strings.TrimSpace(stderr.String())
			if msg == "" {
				msg = err.Error()
			}
			return "claude", "", fmt.Errorf("%s", msg)
		}
		return "claude", strings.TrimSpace(stdout.String()), nil
	}

	if _, err := execRunner.LookPath("agy"); err == nil {
		fmt.Fprintf(out, "  %s Comparing %s with gaffer's workflow using %s...\n", st.Cyan("▸"), wf.RelPath, st.Bold("agy"))
		var stdout, stderr bytes.Buffer
		err := execRunner.Run(aiCtx, executil.RunOptions{
			Stdout: &stdout,
			Stderr: &stderr,
		}, "agy", "-p", prompt, "--output-format", "text", "--disable-slash-commands", "--sandbox", "--print-timeout", "45s")
		if err != nil {
			msg := strings.TrimSpace(stderr.String())
			if msg == "" {
				msg = err.Error()
			}
			return "agy", "", fmt.Errorf("%s", msg)
		}
		return "agy", strings.TrimSpace(stdout.String()), nil
	}

	return "", "", nil
}

func buildComparisonPrompt(wf CustomDependabotWorkflow, gafferYAML string) string {
	return fmt.Sprintf(`Compare this repository's existing Dependabot auto-merge workflow with gaffer's replacement workflow for a developer deciding whether to replace it or keep it.

Existing workflow (%s):
%s

Gaffer's replacement (.github/workflows/dependabot-merge.yml):
%s

Key facts about gaffer's reusable dependabot-merge workflow:
- Runs after Review and CI complete (plus a 6-hour safety-net sweep) rather than arming GitHub auto-merge immediately.
- Always waits for the 'review' commit status AND every other check/status on the head commit to pass before merging.
- Auto-merges minor, patch, and 0.x minor bumps by default once review and checks pass (0.x minor auto-merge can be turned off via dependabot.zero_minor_auto_merge: false in .github/gaffer.yml). Always holds major bumps, human commits, fork PRs, and raw commit-SHA bumps.
- Uses a per-repo merge GitHub App (DEPENDABOT_APP_*) with Contents, Pull requests, and Workflows write, so it can merge GitHub Actions workflow updates and its merges trigger push workflows on main.
- Squash-merges with --match-head-commit and commit title "<PR title> (#<number>)".

Write 5 to 7 short, plain-English bullet points starting with "- " covering:
1. What improves if you switch.
2. Any behavior changes or gotchas to watch out for (e.g. push triggers on main, waiting for all checks vs only required checks).
3. What you miss if you keep the current workflow.
Keep it concise, friendly, and avoid jargon or code fences.`, wf.RelPath, wf.Content, gafferYAML)
}

// DeterministicDependabotComparison returns a plain-English comparison when no AI CLI is used.
func DeterministicDependabotComparison(wf CustomDependabotWorkflow) []string {
	var bullets []string
	if wf.UsesAutoMerge {
		bullets = append(bullets,
			"Waits for gaffer review: your current workflow enables GitHub auto-merge right away, which can merge before gaffer's review finishes unless 'review' is a required branch check. Gaffer always waits for 'review' and all CI checks to pass.")
	} else {
		bullets = append(bullets,
			"Review-gated merging: gaffer checks every open Dependabot PR after Review and CI finish (plus a 6-hour sweep) and merges only when 'review' and all checks are green.")
	}
	if wf.UsesGitHubToken {
		bullets = append(bullets,
			"Can merge GitHub Actions updates: GITHUB_TOKEN cannot merge PRs that touch .github/workflows/* and its merges skip push workflows on main. Gaffer's repo-scoped merge App can merge workflow bumps and triggers push workflows normally.")
	}
	bullets = append(bullets,
		"Same minor/patch coverage, safer guards: gaffer auto-merges minor, patch, and 0.x minor bumps once review passes (configurable via dependabot.zero_minor_auto_merge in .github/gaffer.yml), while holding major bumps, fork PRs, raw SHA bumps, and any PR with human commits.")
	bullets = append(bullets,
		"Squash title stays identical: gaffer squash-merges as '<PR title> (#<number>)' with --match-head-commit so a mid-run push is never merged unreviewed.")
	bullets = append(bullets,
		"Keeping your current workflow avoids creating a per-repo merge App, but you should add 'review' to your branch ruleset's required checks so Dependabot PRs wait for gaffer review.")
	return bullets
}
