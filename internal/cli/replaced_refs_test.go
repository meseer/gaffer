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

func TestUpdateRefsToRemovedWorkflow(t *testing.T) {
	const oldRel = ".github/workflows/dependabot.yml"
	files := map[string]string{
		"test/guard.js":             "'.github/workflows/dependabot.yml',\n",
		"README.md":                 "![x](https://github.com/o/r/actions/workflows/dependabot.yml/badge.svg) workflows/dependabot.yml workflows/dependabot.yml.\n",
		"docs/config.md":            "Edit .github/dependabot.yml to change the schedule.\n",
		"docs/other.md":             "my-workflows/dependabot.yml and .github/workflows/my-dependabot.yml are other files.\n",
		"CHANGELOG.md":              "Added .github/workflows/dependabot.yml\n",
		".github/workflows/say.yml": "name: Say\non:\n  workflow_run:\n    workflows: [Old merge]\n",
		"notes.md":                  "Old merge is just prose here.\n",
		"image.bin":                 "\x00workflows/dependabot.yml",
		".github/workflows/ci.yml":  "name: CI\njobs:\n  m:\n    uses: ./.github/workflows/dependabot.yml\n",
	}
	setup := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		for rel, body := range files {
			full := filepath.Join(dir, rel)
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chmod(filepath.Join(dir, "test/guard.js"), 0o755); err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(t.TempDir(), "outside.txt")
		if err := os.WriteFile(outside, []byte("workflows/dependabot.yml\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dir, "link.txt")); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"init", "-q"}, {"add", "."}} {
			if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		return dir
	}
	read := func(t *testing.T, dir, rel string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	run := func(t *testing.T, dir string, dryRun bool) (replacedRefs, string) {
		t.Helper()
		var out bytes.Buffer
		app := &App{Exec: executil.OSRunner{}, Out: &out, Err: &out}
		refs, err := app.updateRefsToRemoved(context.Background(), dir, "o/r", []string{oldRel}, map[string]string{oldRel: "Old merge"}, dryRun)
		if err != nil {
			t.Fatal(err)
		}
		return refs, out.String()
	}

	t.Run("updates paths and only reports the rest", func(t *testing.T) {
		dir := setup(t)
		refs, _ := run(t, dir, false)
		if got := strings.Join(refs.Updated, " "); got != "README.md test/guard.js" {
			t.Errorf("updated: %q", got)
		}
		if got := read(t, dir, "test/guard.js"); got != "'.github/workflows/dependabot-merge.yml',\n" {
			t.Errorf("guard.js: %q", got)
		}
		if got := read(t, dir, "README.md"); strings.Contains(got, "dependabot.yml") || strings.Count(got, "workflows/dependabot-merge.yml") != 3 {
			t.Errorf("README.md: %q", got)
		}
		if info, err := os.Stat(filepath.Join(dir, "test/guard.js")); err != nil || info.Mode().Perm() != 0o755 {
			t.Errorf("the file mode should be kept: %v %v", info, err)
		}
		for _, rel := range []string{"docs/config.md", "docs/other.md", "CHANGELOG.md", ".github/workflows/say.yml", "notes.md", "image.bin", ".github/workflows/ci.yml"} {
			if read(t, dir, rel) != files[rel] {
				t.Errorf("%s should not change: %q", rel, read(t, dir, rel))
			}
		}
		if got := read(t, dir, "link.txt"); got != "workflows/dependabot.yml\n" {
			t.Errorf("wrote through a symlink: %q", got)
		}
		check := strings.Join(refs.Check, "\n")
		for _, want := range []string{"`docs/config.md` (mentions `dependabot.yml`)", "`.github/workflows/say.yml` (mentions the workflow name `Old merge`)", "`.github/workflows/ci.yml` (calls `dependabot.yml` with `uses:`, and `dependabot-merge.yml` can't be called)"} {
			if !strings.Contains(check, want) {
				t.Errorf("missing %q in:\n%s", want, check)
			}
		}
		for _, not := range []string{"CHANGELOG", "notes.md", "guard.js", "link.txt"} {
			if strings.Contains(check, not) {
				t.Errorf("%s should not be listed:\n%s", not, check)
			}
		}
	})

	t.Run("dry run changes nothing", func(t *testing.T) {
		dir := setup(t)
		refs, out := run(t, dir, true)
		if len(refs.Updated) != 2 || !strings.Contains(out, "[dry-run]") {
			t.Errorf("updated %v, out:\n%s", refs.Updated, out)
		}
		if read(t, dir, "test/guard.js") != files["test/guard.js"] {
			t.Error("a dry run must not write")
		}
	})

	t.Run("names the workflow file the repository already uses", func(t *testing.T) {
		dir := setup(t)
		if err := os.WriteFile(filepath.Join(dir, ".github/workflows/bots.yml"), []byte("jobs:\n  merge:\n    uses: meseer/gaffer/.github/workflows/dependabot-merge.yml@v0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		run(t, dir, false)
		if got := read(t, dir, "test/guard.js"); got != "'.github/workflows/bots.yml',\n" {
			t.Errorf("guard.js: %q", got)
		}
	})

	t.Run("outside a git checkout it does nothing", func(t *testing.T) {
		if refs, _ := run(t, t.TempDir(), false); len(refs.Updated)+len(refs.Check) != 0 {
			t.Errorf("unexpected %v", refs)
		}
	})
}

func TestRewriteWorkflowPathsOnlyInThisRepository(t *testing.T) {
	const old, now = "dependabot-auto-merge.yml", "dependabot-merge.yml"
	for _, c := range []struct {
		in       string
		changes  bool
		isCalled bool
	}{
		{"'.github/workflows/" + old + "',", true, false},
		{"See ./.github/workflows/" + old + ".", true, false},
		{"${{ github.workspace }}/.github/workflows/" + old, true, false},
		{"[![x](../../actions/workflows/" + old + "/badge.svg)]", true, false},
		{"https://github.com/O/R/actions/workflows/" + old, true, false},
		{"https://github.com/o/r/blob/main/.github/workflows/" + old, true, false},
		{"https://github.com/o/r/blob/0123abc/.github/workflows/" + old, false, false},
		{"https://github.com/acme/shared/blob/main/.github/workflows/" + old, false, false},
		{"https://github.com/foo/r/actions/workflows/" + old, false, false},
		{"acme/shared/.github/workflows/" + old, false, false},
		{"    uses: acme/shared/.github/workflows/" + old + "@v1", false, false},
		{"    uses: ./.github/workflows/" + old, false, true},
		{"  - \"uses\": './.github/workflows/" + old + "'", false, true},
		{"    uses: o/r/.github/workflows/" + old + "@main", false, true},
	} {
		want := c.in
		if c.changes {
			want = strings.ReplaceAll(c.in, old, now)
		}
		got, isCalled := rewriteWorkflowPaths("first\n"+c.in+"\nlast", "o/r", old, now)
		if got != "first\n"+want+"\nlast" || isCalled != c.isCalled {
			t.Errorf("%q: got %q, isCalled %v", c.in, got, isCalled)
		}
	}
}
