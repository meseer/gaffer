package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/meseer/gaffer/internal/executil"
)

type stubExec struct {
	outputs map[string]string
}

func (s stubExec) LookPath(file string) (string, error) { return "/usr/bin/" + file, nil }
func (s stubExec) Output(_ context.Context, name string, args ...string) (string, error) {
	key := strings.TrimSpace(name + " " + strings.Join(args, " "))
	if v, ok := s.outputs[key]; ok {
		return v, nil
	}
	return "", nil
}
func (s stubExec) Run(_ context.Context, _ executil.RunOptions, _ string, _ ...string) error {
	return nil
}

func TestEnableWritesReviewWorkflowsAndPreservesLocalEdits(t *testing.T) {
	dir := t.TempDir()
	var out, errBuf bytes.Buffer
	app := &App{Version: "test", Exec: stubExec{}, In: strings.NewReader(""), Out: &out, Err: &errBuf}

	if err := app.Run(context.Background(), []string{"enable", "--dir", dir, "--ref", "v1.0.0-rc1", "--with-config", "review"}); err != nil {
		t.Fatalf("enable failed: %v", err)
	}

	for _, rel := range []string{
		".github/workflows/review.yml",
		".github/workflows/review-retry.yml",
		".github/gaffer.yml",
		"AGENTS.md",
	} {
		data, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			t.Fatalf("expected %s to exist: %v", rel, err)
		}
		if strings.HasSuffix(rel, ".yml") && strings.Contains(rel, "workflows") && !strings.Contains(string(data), "@v1.0.0-rc1") {
			t.Errorf("%s did not contain @v1.0.0-rc1:\n%s", rel, string(data))
		}
	}

	// Modify review.yml and ensure re-running enable without --force skips it.
	reviewPath := filepath.Join(dir, ".github/workflows/review.yml")
	if err := os.WriteFile(reviewPath, []byte("custom\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := app.Run(context.Background(), []string{"enable", "--dir", dir, "review"}); err != nil {
		t.Fatalf("second enable failed: %v", err)
	}
	got, _ := os.ReadFile(reviewPath)
	if string(got) != "custom\n" {
		t.Fatalf("enable overwrote custom review.yml without --force")
	}
	if !strings.Contains(out.String(), "skip  .github/workflows/review.yml") {
		t.Errorf("expected skip message, got:\n%s", out.String())
	}
}

func TestOnboardDryRunMakesNoFileChanges(t *testing.T) {
	dir := t.TempDir()
	fx := stubExec{
		outputs: map[string]string{
			"gh auth status":                               "Logged in",
			"id ci":                                        "uid=502(ci)",
			"df -h /":                                      "Filesystem Size Used Avail\n/dev/disk3 500Gi 200Gi 300Gi\n",
			"gh api repos/meseer/fistful-api":              `{"full_name":"meseer/fistful-api","private":true,"default_branch":"main"}`,
			"gh api repos/actions/runner/releases/latest": `{"tag_name":"v2.323.0","assets":[` +
				`{"name":"actions-runner-osx-arm64-2.323.0.tar.gz","browser_download_url":"https://example.test/r-arm64.tar.gz","digest":"sha256:` + strings.Repeat("b", 64) + `"},` +
				`{"name":"actions-runner-osx-x64-2.323.0.tar.gz","browser_download_url":"https://example.test/r-x64.tar.gz","digest":"sha256:` + strings.Repeat("c", 64) + `"}` +
				`]}`,
			"gh api repos/meseer/fistful-api/actions/runners": `{"runners":[]}`,
			"gh variable list --repo meseer/fistful-api --json name,value": `[]`,
			"gh secret list --repo meseer/fistful-api --json name":         `[]`,
		},
	}
	var out, errBuf bytes.Buffer
	app := &App{Version: "test", Exec: fx, In: strings.NewReader(""), Out: &out, Err: &errBuf}
	if err := app.Run(context.Background(), []string{"onboard", "--dir", dir, "--yes", "--dry-run", "meseer/fistful-api"}); err != nil {
		t.Fatalf("onboard --dry-run failed: %v\nOut:\n%s", err, out.String())
	}
	if _, err := os.Stat(filepath.Join(dir, ".github")); !os.IsNotExist(err) {
		t.Fatalf("dry-run should not create .github directory")
	}
	if !strings.Contains(out.String(), "[dry-run] LaunchDaemon:") {
		t.Fatalf("expected dry-run plist output, got:\n%s", out.String())
	}
}
