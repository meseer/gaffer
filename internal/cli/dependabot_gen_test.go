package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
		"deploy.yml":           "name: 'Deploy: Prod'\non:\n  pull_request:\n",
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
	want := []string{"Review", "CI", "CodeQL", "Deploy: Prod"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("DetectWorkflowNames = %v, want %v", got, want)
	}
	list := FormatYAMLStringList(got)
	if list != "[Review, CI, CodeQL, 'Deploy: Prod']" {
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
	mustWrite("web/package.json", "{}\n")
	mustWrite("web/node_modules/pkg/package.json", "{}\n") // ignored
	mustWrite("android/settings.gradle.kts", "rootProject.name = \"app\"\n")
	mustWrite("android/app/build.gradle.kts", "plugins {}\n") // under android root, skipped
	mustWrite("actions/review/action.yml", "name: review\n")

	yml, summary := GenerateDependabotYML(dir)
	for _, want := range []string{
		"package-ecosystem: github-actions",
		"- /actions/*",
		"package-ecosystem: gomod",
		"directory: /",
		"package-ecosystem: npm",
		"directory: /web",
		"package-ecosystem: gradle",
		"directory: /android",
		"default-days: 5",
	} {
		if !strings.Contains(yml, want) {
			t.Errorf("generated dependabot.yml missing %q:\n%s", want, yml)
		}
	}
	if strings.Contains(yml, "node_modules") {
		t.Errorf("generated dependabot.yml must skip node_modules:\n%s", yml)
	}
	if strings.Contains(yml, "/android/app") {
		t.Errorf("generated dependabot.yml must not duplicate Gradle submodule under settings.gradle root:\n%s", yml)
	}
	if len(summary) != 4 {
		t.Errorf("expected 4 detected ecosystems, got %v", summary)
	}
}
