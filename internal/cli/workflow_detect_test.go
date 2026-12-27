package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleMonarchDependabotWF = `name: Dependabot Auto-Merge

on:
  pull_request:
    types: [opened, reopened, synchronize]

permissions:
  contents: write
  pull-requests: write

jobs:
  auto-merge:
    runs-on: ubuntu-latest
    if: github.actor == 'dependabot[bot]'
    steps:
      - name: Fetch Dependabot metadata
        id: metadata
        uses: dependabot/fetch-metadata@v3
        with:
          github-token: "${{ secrets.GITHUB_TOKEN }}"
      - name: Auto-merge patch and minor updates
        if: steps.metadata.outputs.update-type != 'version-update:semver-major'
        run: gh pr merge --auto --squash "$PR_URL"
        env:
          PR_URL: ${{ github.event.pull_request.html_url }}
          GH_TOKEN: ${{ secrets.GITHUB_TOKEN }}
`

func TestDetectGafferWorkflowsAdoptsCustomFilenames(t *testing.T) {
	dir := t.TempDir()
	wfDir := filepath.Join(dir, ".github", "workflows")
	if err := os.MkdirAll(wfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"self-review.yml":           "jobs:\n  review:\n    uses: meseer/gaffer/.github/workflows/review.yml@v0\n",
		"self-dependabot-merge.yml": "jobs:\n  merge:\n    uses: meseer/gaffer/.github/workflows/dependabot-merge.yml@v0.6.2\n",
		"weekly-health.yaml":        "jobs:\n  s:\n    uses: 'meseer/gaffer/.github/workflows/steward.yml@v0'\n",
		"ci.yml":                    "name: CI\non: [pull_request]\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(wfDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	got := DetectGafferWorkflows(dir)
	if got["review"] != ".github/workflows/self-review.yml" {
		t.Errorf("review = %q", got["review"])
	}
	if got["dependabot-merge"] != ".github/workflows/self-dependabot-merge.yml" {
		t.Errorf("dependabot-merge = %q", got["dependabot-merge"])
	}
	if got["steward"] != ".github/workflows/weekly-health.yaml" {
		t.Errorf("steward = %q", got["steward"])
	}
	if got["review-retry"] != "" {
		t.Errorf("unexpected review-retry = %q", got["review-retry"])
	}
}

func TestDetectCustomDependabotMergeWorkflowAndExcludeFromWorkflowNames(t *testing.T) {
	dir := t.TempDir()
	wfDir := filepath.Join(dir, ".github", "workflows")
	if err := os.MkdirAll(wfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wfDir, "ci.yml"), []byte("name: CI\non:\n  pull_request:\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wfDir, "dependabot-auto-merge.yml"), []byte(sampleMonarchDependabotWF), 0o644); err != nil {
		t.Fatal(err)
	}

	wf := DetectCustomDependabotMergeWorkflow(dir)
	if wf == nil {
		t.Fatal("expected custom Dependabot auto-merge workflow to be detected")
	}
	if wf.RelPath != ".github/workflows/dependabot-auto-merge.yml" {
		t.Errorf("RelPath = %q", wf.RelPath)
	}
	if wf.WorkflowName != "Dependabot Auto-Merge" {
		t.Errorf("WorkflowName = %q", wf.WorkflowName)
	}
	if !wf.SingleJob || strings.Join(wf.MergeJobs, ",") != "auto-merge" {
		t.Errorf("expected SingleJob=true, MergeJobs=[auto-merge]; got SingleJob=%v MergeJobs=%v", wf.SingleJob, wf.MergeJobs)
	}
	if !wf.UsesGitHubToken || !wf.UsesAutoMerge || !wf.UsesFetchMeta || !wf.HoldsMajorOnly {
		t.Errorf("unexpected flags: %+v", wf)
	}

	// DetectWorkflowNames must NOT include "Dependabot Auto-Merge".
	names := DetectWorkflowNames(dir)
	if strings.Join(names, "|") != "Review|CI" {
		t.Fatalf("DetectWorkflowNames = %v, want [Review CI]", names)
	}
}

func TestMultiJobCIWithEmbeddedAutoMergeIsNotDedicatedAndStaysInWorkflowNames(t *testing.T) {
	dir := t.TempDir()
	wfDir := filepath.Join(dir, ".github", "workflows")
	if err := os.MkdirAll(wfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	multiJobCI := `name: CI
on:
  pull_request:

jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - run: npm test
  lint:
    runs-on: ubuntu-latest
    steps:
      - run: npm run lint
  automerge:
    needs: [test, lint]
    if: github.actor == 'dependabot[bot]'
    runs-on: ubuntu-latest
    steps:
      - run: gh pr merge --auto --squash "$PR_URL"
`
	if err := os.WriteFile(filepath.Join(wfDir, "ci.yml"), []byte(multiJobCI), 0o644); err != nil {
		t.Fatal(err)
	}

	wf := DetectCustomDependabotMergeWorkflow(dir)
	if wf == nil {
		t.Fatal("expected embedded auto-merge job to be detected")
	}
	if wf.SingleJob {
		t.Fatalf("F2: multi-job ci.yml must NOT be marked SingleJob")
	}
	if strings.Join(wf.MergeJobs, ",") != "automerge" {
		t.Fatalf("F2: expected MergeJobs=[automerge], got %v", wf.MergeJobs)
	}

	// F2: multi-job CI workflow MUST remain in DetectWorkflowNames.
	names := DetectWorkflowNames(dir)
	if strings.Join(names, "|") != "Review|CI" {
		t.Fatalf("F2: DetectWorkflowNames = %v, want [Review CI]", names)
	}
}

func TestExplainDependabotReplacementUsesAIAndFallsBack(t *testing.T) {
	wf := CustomDependabotWorkflow{
		RelPath:         ".github/workflows/dependabot-auto-merge.yml",
		WorkflowName:    "Dependabot Auto-Merge",
		Content:         sampleMonarchDependabotWF,
		UsesGitHubToken: true,
		UsesAutoMerge:   true,
		UsesFetchMeta:   true,
		HoldsMajorOnly:  true,
	}

	// 1. Uses claude CLI when available.
	fxClaude := &authStubExec{
		runOut: map[string]string{
			"claude -p --output-format text --no-session-persistence --disable-slash-commands --tools": "- Waits for gaffer review before merging.\n- Can merge GitHub Actions bumps.\n",
		},
	}
	var out bytes.Buffer
	ExplainDependabotReplacement(context.Background(), fxClaude, wf, "name: Dependabot merge\n", &out)
	if !strings.Contains(out.String(), "Comparison (claude):") || !strings.Contains(out.String(), "Waits for gaffer review") {
		t.Fatalf("expected claude AI comparison:\n%s", out.String())
	}

	// 2. Falls back to deterministic comparison when no AI CLI is installed.
	fxNone := &authStubExec{
		lookups: map[string]error{"claude": os.ErrNotExist, "agy": os.ErrNotExist},
	}
	out.Reset()
	ExplainDependabotReplacement(context.Background(), fxNone, wf, "name: Dependabot merge\n", &out)
	if !strings.Contains(out.String(), "What changes if you switch to gaffer:") || !strings.Contains(out.String(), "GITHUB_TOKEN cannot merge PRs") {
		t.Fatalf("expected deterministic fallback comparison:\n%s", out.String())
	}

	// 3. Falls back gracefully when AI CLI returns an error.
	fxErr := &authStubExec{
		lookups: map[string]error{"claude": os.ErrNotExist},
		errs: map[string]error{
			"agy": errors.New("not signed in"),
		},
	}
	out.Reset()
	ExplainDependabotReplacement(context.Background(), fxErr, wf, "name: Dependabot merge\n", &out)
	if !strings.Contains(out.String(), "What changes if you switch to gaffer:") {
		t.Fatalf("expected fallback after agy error:\n%s", out.String())
	}
}
