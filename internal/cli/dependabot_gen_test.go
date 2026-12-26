package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/meseer/gaffer/internal/executil"
)

func TestDetectWorkflowNames(t *testing.T) {
	dir := t.TempDir()
	wfDir := filepath.Join(dir, ".github", "workflows")
	if err := os.MkdirAll(wfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"ci.yml":               "name: CI\non:\n  pull_request:\n",
		"codeql.yml":           "name: CodeQL\non:\n  push:\n",
		"quoted-on.yml":        "name: Quoted On\n\"on\":\n  pull_request:\n",
		"col0-list-on.yml":     "name: Col0 List\non:\n- push\n- pull_request\n",
		"deploy.yml":           "name: 'Deploy: Prod'\non:\n  pull_request:\n",
		"invite.yml":           "name: Invite\non:\n  workflow_dispatch:\n    inputs:\n      push:\n        type: string\n",
		"reusable.yml":         "name: Reusable Only\non:\n  workflow_call:\n",
		"dependabot-merge.yml": "name: Dependabot merge\non:\n  workflow_run:\n",
		"review-retry.yml":     "name: Review retry\non:\n  schedule:\n",
		"steward.yml":          "name: Steward\non:\n  schedule:\n",
		"review.yml":           "name: Review\non:\n  pull_request:\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(wfDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	got := DetectWorkflowNames(dir)
	want := []string{"Review", "CI", "CodeQL", "Col0 List", "Deploy: Prod", "Quoted On"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("DetectWorkflowNames = %v, want %v", got, want)
	}
	list := FormatYAMLStringList(got)
	if list != "[Review, CI, CodeQL, Col0 List, 'Deploy: Prod', Quoted On]" {
		t.Fatalf("FormatYAMLStringList = %q", list)
	}
}

func TestGenerateDependabotYMLDetectsEcosystemsAndDeduplicatesGradleSubmodules(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(rel, content string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("go.mod", "module example.test/app\n")
	mustWrite("web/package.json", `{"name":"web","workspaces":["packages/*"],"dependencies":{"@noble/post-quantum":"^0.8.1","zod":"^4.6.7"},"devDependencies":{"@hey-api/openapi-ts":"~0.99.0"}}`+"\n")
	mustWrite("web/packages/ui/package.json", `{"name":"ui","dependencies":{"pre-v1-ui":"0.2.3"}}`+"\n") // under npm workspace root, skipped as separate entry but 0.x dep collected
	mustWrite("web/node_modules/pkg/package.json", "{}\n")                                                // ignored
	mustWrite("android/settings.gradle.kts", "rootProject.name = \"app\"\n")
	mustWrite("android/app/build.gradle.kts", "plugins {}\n") // under android root, skipped
	mustWrite("actions/review/action.yml", "name: review\n")

	yml, summary := GenerateDependabotYML(dir)
	for _, want := range []string{
		"package-ecosystem: github-actions",
		"- /actions/*",
		"actions:\n        update-types: [minor, patch]",
		"package-ecosystem: gomod",
		"directory: /",
		"package-ecosystem: npm",
		"directory: /web",
		"exclude-patterns:",
		"- '@hey-api/openapi-ts'",
		"- '@noble/post-quantum'",
		"- pre-v1-ui",
		"package-ecosystem: gradle",
		"directory: /android",
		"default-days: 5",
	} {
		if !strings.Contains(yml, want) {
			t.Errorf("generated dependabot.yml missing %q:\n%s", want, yml)
		}
	}
	if strings.Contains(yml, "- zod") {
		t.Errorf("1.x+ dependency zod must not be excluded from npm group:\n%s", yml)
	}
	if strings.Contains(yml, "node_modules") {
		t.Errorf("generated dependabot.yml must skip node_modules:\n%s", yml)
	}
	if strings.Contains(yml, "/web/packages/ui") {
		t.Errorf("F6: generated dependabot.yml must not duplicate npm workspace subpackage:\n%s", yml)
	}
	if strings.Contains(yml, "/android/app") {
		t.Errorf("generated dependabot.yml must not duplicate Gradle submodule under settings.gradle root:\n%s", yml)
	}
	if len(summary) != 4 {
		t.Errorf("expected 4 detected ecosystems, got %v", summary)
	}
}

func TestEnableDependabotSkipsWhenDependabotYAMLAlreadyExists(t *testing.T) {
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, ".github", "dependabot.yaml")
	if err := os.MkdirAll(filepath.Dir(yamlPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(yamlPath, []byte("version: 2\nupdates: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	app := &App{Version: "test", Exec: stubExec{}, In: strings.NewReader(""), Out: &out, Err: &strings.Builder{}}
	if err := app.Run(context.Background(), []string{"enable", "dependabot", "--dir", dir}); err != nil {
		t.Fatalf("enable dependabot failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".github", "dependabot.yml")); !os.IsNotExist(err) {
		t.Fatalf("F3: must not create .github/dependabot.yml when .github/dependabot.yaml exists")
	}
	if !strings.Contains(out.String(), "already exists as .github/dependabot.yaml") {
		t.Fatalf("F3: expected skip message for .github/dependabot.yaml, got:\n%s", out.String())
	}
}

func TestExtractDependabotLabelsInlineAndBlock(t *testing.T) {
	yml := `version: 2
updates:
  - package-ecosystem: github-actions
    directory: /
    labels: [dependencies, "automated"]
  - package-ecosystem: npm
    directory: /
    labels:
      - Dependencies
      - 'npm-deps'
  - package-ecosystem: gomod
    directory: /
    labels:
    - same-indent-label
`
	got := ExtractDependabotLabels(yml)
	want := "automated|dependencies|npm-deps|same-indent-label"
	if strings.Join(got, "|") != want {
		t.Fatalf("ExtractDependabotLabels = %v, want %q", got, want)
	}
}

// hybridGitExec executes real `git` commands while stubbing `gh` calls.
type hybridGitExec struct {
	osExec  executil.OSRunner
	ghOut   map[string]string
	ghCalls []string
}

func (h *hybridGitExec) LookPath(file string) (string, error) {
	if file == "gh" {
		return "/usr/bin/gh", nil
	}
	return h.osExec.LookPath(file)
}

func (h *hybridGitExec) Output(ctx context.Context, name string, args ...string) (string, error) {
	if name == "gh" {
		key := strings.Join(args, " ")
		h.ghCalls = append(h.ghCalls, key)
		for prefix, val := range h.ghOut {
			if strings.HasPrefix(key, prefix) {
				return val, nil
			}
		}
		return "", nil
	}
	if name == "git" && len(args) >= 3 && args[len(args)-3] == "remote" && args[len(args)-2] == "get-url" && args[len(args)-1] == "origin" {
		return "https://github.com/meseer/demo.git\n", nil
	}
	return h.osExec.Output(ctx, name, args...)
}

func (h *hybridGitExec) Run(ctx context.Context, opts executil.RunOptions, name string, args ...string) error {
	if name == "gh" {
		h.ghCalls = append(h.ghCalls, strings.Join(args, " "))
		return nil
	}
	return h.osExec.Run(ctx, opts, name, args...)
}

func TestEnableDependabotOpensCleanPRAndCreatesMissingLabels(t *testing.T) {
	tmp := t.TempDir()
	bare := filepath.Join(tmp, "remote.git")
	work := filepath.Join(tmp, "work")

	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	if err := os.MkdirAll(bare, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(bare, "init", "--bare", "-b", "main")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(work, "init", "-b", "main")
	runGit(work, "config", "user.email", "test@example.com")
	runGit(work, "config", "user.name", "Test User")
	if err := os.WriteFile(filepath.Join(work, "go.mod"), []byte("module example.test/app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// F1: ignore CLAUDE.md in .gitignore to verify auto-PR skips gitignored files instead of failing git add.
	if err := os.WriteFile(filepath.Join(work, ".gitignore"), []byte("CLAUDE.md\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(work, "add", "go.mod", ".gitignore")
	runGit(work, "commit", "-m", "initial")
	runGit(work, "remote", "add", "origin", bare)
	runGit(work, "push", "-u", "origin", "main")

	// Leave an unrelated untracked file in the user's working tree to prove enable never touches it.
	if err := os.WriteFile(filepath.Join(work, "wip.txt"), []byte("local wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	hx := &hybridGitExec{
		ghOut: map[string]string{
			"auth status":                  "Logged in",
			"api repos/meseer/demo/labels": "bug\nenhancement\n",
			"api repos/meseer/demo":        `{"full_name":"meseer/demo","private":true,"default_branch":"main"}`,
			"pr create":                    "https://github.com/meseer/demo/pull/42\n",
			"secret list":                  `[{"name":"DEPENDABOT_APP_ID"},{"name":"DEPENDABOT_APP_PRIVATE_KEY"}]`,
		},
	}
	var out, errBuf bytes.Buffer
	app := &App{Version: "test", Exec: hx, In: strings.NewReader(""), Out: &out, Err: &errBuf}
	if err := app.Run(context.Background(), []string{"enable", "dependabot", "--dir", work}); err != nil {
		t.Fatalf("enable dependabot auto-PR failed: %v\nOut:\n%s\nErr:\n%s", err, out.String(), errBuf.String())
	}

	// 1. User's working tree must NOT have .github/dependabot.yml written locally and wip.txt remains untouched.
	if _, err := os.Stat(filepath.Join(work, ".github", "dependabot.yml")); !os.IsNotExist(err) {
		t.Fatalf("expected user's working tree to remain clean (no local .github/dependabot.yml)")
	}
	if raw, err := os.ReadFile(filepath.Join(work, "wip.txt")); err != nil || string(raw) != "local wip\n" {
		t.Fatalf("wip.txt was disturbed: %q, %v", string(raw), err)
	}

	// 2. Branch gaffer/enable-dependabot was pushed to the bare remote with .github/dependabot.yml & dependabot-merge.yml.
	showOut, err := exec.Command("git", "-C", bare, "ls-tree", "-r", "--name-only", "refs/heads/gaffer/enable-dependabot").CombinedOutput()
	if err != nil {
		t.Fatalf("expected pushed branch gaffer/enable-dependabot: %v\n%s", err, string(showOut))
	}
	for _, wantFile := range []string{".github/dependabot.yml", ".github/workflows/dependabot-merge.yml"} {
		if !strings.Contains(string(showOut), wantFile) {
			t.Errorf("pushed branch missing %s:\n%s", wantFile, string(showOut))
		}
	}
	if strings.Contains(string(showOut), "wip.txt") {
		t.Errorf("wip.txt leaked into auto-PR branch:\n%s", string(showOut))
	}
	if strings.Contains(string(showOut), "CLAUDE.md") {
		t.Errorf("F1: gitignored CLAUDE.md must not be staged into auto-PR branch:\n%s", string(showOut))
	}
	if !strings.Contains(out.String(), "(ignored by .gitignore)") {
		t.Errorf("F1: expected skip log for ignored CLAUDE.md:\n%s", out.String())
	}

	// 3. Missing `dependencies` label was created on GitHub, and PR URL was printed.
	createdLabel := false
	for _, call := range hx.ghCalls {
		if strings.Contains(call, "repos/meseer/demo/labels") && strings.Contains(call, "name=dependencies") {
			createdLabel = true
		}
	}
	if !createdLabel {
		t.Errorf("expected missing 'dependencies' label to be created; gh calls: %v", hx.ghCalls)
	}
	if !strings.Contains(out.String(), "Opened PR: https://github.com/meseer/demo/pull/42") {
		t.Errorf("expected opened PR URL in output:\n%s", out.String())
	}

	// 4. F2: Re-running before the first PR merges reuses the open PR without pushing a duplicate branch.
	out.Reset()
	hx.ghCalls = nil
	hx.ghOut["pr list"] = "https://github.com/meseer/demo/pull/42\n"
	if err := app.Run(context.Background(), []string{"enable", "dependabot", "--dir", work}); err != nil {
		t.Fatalf("second enable dependabot failed: %v\nOut:\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "Open PR already exists: https://github.com/meseer/demo/pull/42") {
		t.Errorf("F2: expected existing PR reuse message, got:\n%s", out.String())
	}
	for _, call := range hx.ghCalls {
		if strings.HasPrefix(call, "pr create") {
			t.Errorf("F2: must not call gh pr create when an open PR already exists; calls=%v", hx.ghCalls)
		}
	}
}
