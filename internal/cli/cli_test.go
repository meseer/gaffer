package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/meseer/gaffer/internal/executil"
	"github.com/meseer/gaffer/internal/ghapp"
)

type stubExec struct {
	outputs map[string]string
	errs    map[string]error
	runs    *[]string
}

func (s stubExec) LookPath(file string) (string, error) { return "/usr/bin/" + file, nil }
func (s stubExec) Output(_ context.Context, name string, args ...string) (string, error) {
	key := strings.TrimSpace(name + " " + strings.Join(args, " "))
	if s.runs != nil {
		*s.runs = append(*s.runs, key)
	}
	if err, ok := s.errs[key]; ok {
		return "", err
	}
	if v, ok := s.outputs[key]; ok {
		return v, nil
	}
	return "", nil
}
func (s stubExec) Run(_ context.Context, _ executil.RunOptions, name string, args ...string) error {
	key := strings.TrimSpace(name + " " + strings.Join(args, " "))
	if s.runs != nil {
		*s.runs = append(*s.runs, key)
	}
	if err, ok := s.errs[key]; ok {
		return err
	}
	return nil
}

func TestEnableWritesReviewWorkflowsClaudeMDAndPreservesEdits(t *testing.T) {
	dir := t.TempDir()
	var out, errBuf bytes.Buffer
	app := &App{Version: "test", Exec: stubExec{}, In: strings.NewReader(""), Out: &out, Err: &errBuf}

	if err := app.Run(context.Background(), []string{"enable", "review,steward,dependabot", "--dir", dir, "--ref", "v0.1.0-rc1", "--with-config"}); err != nil {
		t.Fatalf("enable failed: %v", err)
	}

	for _, rel := range []string{
		".github/workflows/review.yml",
		".github/workflows/review-retry.yml",
		".github/workflows/steward.yml",
		".github/workflows/dependabot-merge.yml",
		".github/dependabot.yml",
		".github/gaffer.yml",
		"AGENTS.md",
		"CLAUDE.md",
	} {
		data, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			t.Fatalf("expected %s to exist: %v", rel, err)
		}
		if rel == "CLAUDE.md" && strings.TrimSpace(string(data)) != "@AGENTS.md" {
			t.Errorf("CLAUDE.md should point to @AGENTS.md, got %q", string(data))
		}
		if strings.HasSuffix(rel, ".yml") && strings.Contains(rel, "workflows") && !strings.Contains(string(data), "@v0.1.0-rc1") {
			t.Errorf("%s did not contain @v0.1.0-rc1:\n%s", rel, string(data))
		}
	}

	// Modify review.yml, AGENTS.md, CLAUDE.md, and gaffer.yml.
	// Re-running with --force updates workflows ONLY and never overwrites repo-owned agent rules or gaffer.yml (F10).
	reviewPath := filepath.Join(dir, ".github/workflows/review.yml")
	agentsPath := filepath.Join(dir, "AGENTS.md")
	claudePath := filepath.Join(dir, "CLAUDE.md")
	cfgPath := filepath.Join(dir, ".github/gaffer.yml")
	for p, body := range map[string]string{
		reviewPath: "custom\n",
		agentsPath: "# My custom AGENTS\n",
		claudePath: "# My custom CLAUDE\n",
		cfgPath:    "review:\n  high_risk:\n    - custom.ts\n",
	} {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out.Reset()
	if err := app.Run(context.Background(), []string{"enable", "--dir", dir, "--with-config", "--force", "review"}); err != nil {
		t.Fatalf("force enable failed: %v", err)
	}
	gotReview, _ := os.ReadFile(reviewPath)
	if !strings.Contains(string(gotReview), "@v0") {
		t.Fatalf("expected --force to update review.yml to default @v0, got:\n%s", string(gotReview))
	}
	for p, want := range map[string]string{
		agentsPath: "# My custom AGENTS\n",
		claudePath: "# My custom CLAUDE\n",
		cfgPath:    "review:\n  high_risk:\n    - custom.ts\n",
	} {
		got, _ := os.ReadFile(p)
		if string(got) != want {
			t.Fatalf("F10: --force overwrote %s: got %q, want %q", p, string(got), want)
		}
	}
	if !strings.Contains(out.String(), "Make sure AGENTS.md includes:") {
		t.Errorf("S3: expected AGENTS.md guidance snippet, got:\n%s", out.String())
	}
	if strings.Contains(out.String(), "AGENTS.md (already exists; pass --force") {
		t.Errorf("F10: optional files should not suggest --force:\n%s", out.String())
	}
}

func TestTrailingDryRunFlagHonoredOnRunnerRemove(t *testing.T) {
	daemons := t.TempDir()
	plist := "<!-- gaffer-repo: meseer/fistful-api -->\n"
	if err := os.WriteFile(filepath.Join(daemons, "gaffer.runner.fistful-api.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	var runs []string
	var out, errBuf bytes.Buffer
	app := &App{
		Version:          "test",
		Exec:             stubExec{runs: &runs},
		In:               strings.NewReader(""),
		Out:              &out,
		Err:              &errBuf,
		LaunchDaemonsDir: daemons,
	}
	// F1: --dry-run AFTER the repo name MUST be parsed and prevent any sudo call.
	if err := app.Run(context.Background(), []string{"runner", "remove", "meseer/fistful-api", "--dry-run"}); err != nil {
		t.Fatalf("runner remove --dry-run failed: %v", err)
	}
	for _, cmd := range runs {
		if strings.HasPrefix(cmd, "sudo ") {
			t.Fatalf("F1: trailing --dry-run was ignored; ran %q", cmd)
		}
	}
	if !strings.Contains(out.String(), "[dry-run]") {
		t.Fatalf("expected dry-run output, got:\n%s", out.String())
	}
}

func TestOnboardRejectsMismatchedDirAndRepo(t *testing.T) {
	dir := t.TempDir()
	fx := stubExec{
		outputs: map[string]string{
			"git -C " + dir + " remote get-url origin": "https://github.com/meseer/pitchside.git",
		},
	}
	var out, errBuf bytes.Buffer
	app := &App{Version: "test", Exec: fx, In: strings.NewReader(""), Out: &out, Err: &errBuf}
	err := app.Run(context.Background(), []string{"onboard", "meseer/fistful-api", "--dir", dir, "--yes", "--dry-run"})
	if err == nil || !strings.Contains(err.Error(), "meseer/pitchside") {
		t.Fatalf("F3: expected dir/repo mismatch error, got: %v", err)
	}
}

func TestOnboardEOFDefaultsToNo(t *testing.T) {
	dir := t.TempDir()
	var runs []string
	fx := stubExec{
		runs: &runs,
		outputs: map[string]string{
			"git -C " + dir + " remote get-url origin":             "https://github.com/meseer/fistful-api.git",
			"gh secret list --repo meseer/fistful-api --json name": `[]`,
		},
	}
	var out, errBuf bytes.Buffer
	// Empty stdin (EOF) without --yes must NOT register a runner (sudo) or launch browser auth (S1).
	app := &App{
		Version: "test", Exec: fx, In: strings.NewReader(""), Out: &out, Err: &errBuf,
		LaunchDaemonsDir: t.TempDir(), HomeDir: t.TempDir(),
		CreateAppFunc: func(_ context.Context, _ ghapp.ManifestSpec, _ ghapp.CreateOptions) (ghapp.AppCredentials, error) {
			t.Fatalf("S1: EOF without --yes must never launch browser App creation")
			return ghapp.AppCredentials{}, nil
		},
	}
	_ = app.Run(context.Background(), []string{"onboard", "--dir", dir, "--dry-run"})
	if strings.Contains(out.String(), "[dry-run] LaunchDaemon:") {
		t.Fatalf("S1: EOF without --yes must default runner prompt to No, got:\n%s", out.String())
	}
}

func TestOnboardDryRunMakesNoFileChanges(t *testing.T) {
	dir := t.TempDir()
	fx := stubExec{
		outputs: map[string]string{
			"git -C " + dir + " remote get-url origin": "https://github.com/meseer/fistful-api.git",
			"gh auth status":                  "Logged in",
			"id ci":                           "uid=502(ci)",
			"df -h /":                         "Filesystem Size Used Avail\n/dev/disk3 500Gi 200Gi 300Gi\n",
			"gh api repos/meseer/fistful-api": `{"full_name":"meseer/fistful-api","private":true,"default_branch":"main"}`,
			"gh api repos/actions/runner/releases/latest": `{"tag_name":"v2.323.0","assets":[` +
				`{"name":"actions-runner-osx-arm64-2.323.0.tar.gz","browser_download_url":"https://example.test/r-arm64.tar.gz","digest":"sha256:` + strings.Repeat("b", 64) + `"},` +
				`{"name":"actions-runner-osx-x64-2.323.0.tar.gz","browser_download_url":"https://example.test/r-x64.tar.gz","digest":"sha256:` + strings.Repeat("c", 64) + `"}` +
				`]}`,
			"gh api repos/meseer/fistful-api/actions/runners": `{"runners":[]}`,
		"gh variable list --repo meseer/fistful-api --json name,value": `[]`,
			"gh secret list --repo meseer/fistful-api --json name": `[]`,
		},
	}
	var out, errBuf bytes.Buffer
	app := &App{Version: "test", Exec: fx, In: strings.NewReader(""), Out: &out, Err: &errBuf, LaunchDaemonsDir: t.TempDir(), HomeDir: t.TempDir()}
	if err := app.Run(context.Background(), []string{"onboard", "meseer/fistful-api", "--dir", dir, "--yes", "--dry-run"}); err != nil {
		t.Fatalf("onboard --dry-run failed: %v\nOut:\n%s", err, out.String())
	}
	if _, err := os.Stat(filepath.Join(dir, ".github")); !os.IsNotExist(err) {
		t.Fatalf("dry-run should not create .github directory")
	}
	if !strings.Contains(out.String(), "[dry-run] LaunchDaemon:") {
		t.Fatalf("expected dry-run plist output, got:\n%s", out.String())
	}
}

func TestDoctorFailsOnOfflineRunnerAndBadGafferYML(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".github"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".github", "gaffer.yml"), []byte("review:\n  high-risk:\n    - a.ts\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fx := stubExec{
		outputs: map[string]string{
			"gh auth status":                  "Logged in",
			"id ci":                           "uid=502(ci)",
			"df -h /":                         "Filesystem Size Used Avail\n/dev/disk3 500Gi 200Gi 300Gi\n",
			"gh api repos/meseer/fistful-api": `{"full_name":"meseer/fistful-api","private":true,"default_branch":"main"}`,
			"gh api repos/meseer/fistful-api/actions/runners":              `{"runners":[{"id":1,"name":"fistful-api-ci","status":"offline","labels":[{"name":"self-hosted"},{"name":"fistful-api-ci"}]}]}`,
			"gh variable list --repo meseer/fistful-api --json name,value": `[{"name":"REVIEW_RUNNER","value":"[\"self-hosted\",\"fistful-api-ci\"]"}]`,
			"gh secret list --repo meseer/fistful-api --json name":         `[]`,
		},
		errs: map[string]error{
			"git -C " + dir + " remote get-url origin": fmt.Errorf("no git"),
		},
	}
	var out, errBuf bytes.Buffer
	app := &App{Version: "test", Exec: fx, In: strings.NewReader(""), Out: &out, Err: &errBuf, LaunchDaemonsDir: t.TempDir(), HomeDir: t.TempDir()}
	err := app.Run(context.Background(), []string{"doctor", "meseer/fistful-api", "--dir", dir})
	if err == nil {
		t.Fatalf("F4/F8: expected doctor to fail on offline runner and bad gaffer.yml;\n%s", out.String())
	}
	for _, want := range []string{"✗ .github/gaffer.yml", "✗ repo runners", "✗ REVIEW_RUNNER var"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("expected %q in doctor output:\n%s", want, out.String())
		}
	}
}

func TestDoctorPublicRepoCleanAndRejectsSelfHostedRunner(t *testing.T) {
	dir := t.TempDir()
	baseOutputs := func(runnersJSON string) map[string]string {
		return map[string]string{
			"gh auth status":                  "Logged in",
			"id ci":                           "uid=502(ci)",
			"df -h /":                         "Filesystem Size Used Avail\n/dev/disk3 500Gi 200Gi 300Gi\n",
			"gh api repos/meseer/public-repo": `{"full_name":"meseer/public-repo","private":false,"default_branch":"main"}`,
			"gh api repos/meseer/public-repo/actions/runners":              runnersJSON,
			"gh variable list --repo meseer/public-repo --json name,value": `[{"name":"REVIEW_BACKEND","value":"claude"}]`,
			"gh secret list --repo meseer/public-repo --json name":         `[{"name":"CLAUDE_CODE_OAUTH_TOKEN"}]`,
		}
	}

	// 1. Clean public repo: no false self-hosted runner warnings.
	var out, errBuf bytes.Buffer
	app := &App{
		Version: "test", HomeDir: t.TempDir(), LaunchDaemonsDir: t.TempDir(),
		Exec: stubExec{
			outputs: baseOutputs(`{"runners":[]}`),
			errs:    map[string]error{"git -C " + dir + " remote get-url origin": fmt.Errorf("no git")},
		},
		Out: &out, Err: &errBuf,
	}
	if err := app.Run(context.Background(), []string{"doctor", "meseer/public-repo", "--dir", dir}); err != nil {
		t.Fatalf("clean public repo doctor failed: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "GitHub-hosted (public repo)") || strings.Contains(out.String(), "gaffer runner add meseer/public-repo") {
		t.Errorf("unexpected public repo doctor output:\n%s", out.String())
	}

	// 2. Public repo with self-hosted runner attached must fail doctor.
	out.Reset()
	appBad := &App{
		Version: "test", HomeDir: t.TempDir(), LaunchDaemonsDir: t.TempDir(),
		Exec: stubExec{
			outputs: baseOutputs(`{"runners":[{"id":1,"name":"bad-ci","status":"online"}]}`),
			errs:    map[string]error{"git -C " + dir + " remote get-url origin": fmt.Errorf("no git")},
		},
		Out: &out, Err: &errBuf,
	}
	if err := appBad.Run(context.Background(), []string{"doctor", "meseer/public-repo", "--dir", dir}); err == nil {
		t.Fatalf("expected doctor failure for self-hosted runner on public repo:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "self-hosted runners must not be attached to a public repository") {
		t.Errorf("expected SEC-3 error in doctor output:\n%s", out.String())
	}
}

func TestValidateGafferYMLReviewAvatar(t *testing.T) {
	for _, valid := range []string{
		"review:\n  avatar: off\n",
		"review:\n  avatar: by-model\n",
		"review:\n  avatar: random\n",
		"review:\n  avatar: soccer-owl\n",
		"review:\n  avatar: \"film-cat\"\n",
		"dependabot:\n  zero_minor_auto_merge: true\n",
		"dependabot:\n  zero_minor_auto_merge: false\n",
	} {
		if err := ValidateGafferYML(valid); err != nil {
			t.Errorf("ValidateGafferYML(%q) failed unexpectedly: %v", valid, err)
		}
	}
	for _, invalid := range []string{
		"review:\n  avatar: pirate\n",
		"dependabot:\n  zero_minor_auto_merge: maybe\n",
		"dependabot:\n  zero_minor_auto_merge: [true]\n",
		"dependabot:\n  zero_minor_auto_merge:\n    - true\n",
		"dependabot:\n  unknown_key: true\n",
		"review:\n  avatar: [film-owl]\n",
		"review:\n  avatar:\n    - film-owl\n",
	} {
		if err := ValidateGafferYML(invalid); err == nil {
			t.Errorf("ValidateGafferYML(%q) succeeded, want error", invalid)
		}
	}
}
