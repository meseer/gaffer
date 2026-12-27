package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/meseer/gaffer/internal/ghapp"
)

func TestOnboardGuidedFullStackSkipsAlreadyInstalledAndMirrorsAppToDependabot(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()

	// Seed a saved per-account gaffer[bot] review App in FileStore.
	store := ghapp.FileStore{HomeDir: home}
	savedApp := ghapp.AppCredentials{
		ID:       101,
		ClientID: "Iv23liREVIEW",
		Slug:     "meseer-gaffer",
		PEM:      "-----BEGIN RSA PRIVATE KEY-----\nREVIEW_KEY\n-----END RSA PRIVATE KEY-----\n",
	}
	if err := store.Save(context.Background(), "meseer", savedApp); err != nil {
		t.Fatal(err)
	}
	// Mark Antigravity plugin as already installed (and no Claude dir) so step 3 skips prompting.
	agyLink := filepath.Join(home, ".gemini", "config", "plugins", "gaffer-runner")
	if err := os.MkdirAll(agyLink, 0o755); err != nil {
		t.Fatal(err)
	}

	fx := &authStubExec{
		lookups: map[string]error{"claude": os.ErrNotExist},
		outputs: map[string]string{
			"git -C " + dir + " remote get-url origin":                               "https://github.com/meseer/fistful-web.git\n",
			"gh auth status":                                                         "Logged in\n",
			"id ci":                                                                  "uid=502(ci)\n",
			"df -h /":                                                                "Filesystem Size Used Avail\n/dev/disk3 500Gi 200Gi 300Gi\n",
			"gh api repos/meseer/fistful-web":                                        `{"id":999,"full_name":"meseer/fistful-web","private":true,"default_branch":"main","owner":{"id":555,"type":"User"}}`,
			"gh api repos/meseer/fistful-web/actions/runners":                        `{"runners":[{"id":1,"name":"fistful-web-ci","status":"online","labels":[{"name":"self-hosted"},{"name":"fistful-web-ci"}]}]}`,
			"gh api repos/meseer/fistful-web/labels --paginate --jq .[].name":        "bug\n",
			"gh secret list --repo meseer/fistful-web --json name":                   `[]`,
			"gh secret list --app dependabot --repo meseer/fistful-web --json name":  `[]`,
			"gh variable list --repo meseer/fistful-web --json name,value":           `[{"name":"REVIEW_RUNNER","value":"[\"self-hosted\",\"fistful-web-ci\"]"}]`,
		},
	}

	var mergeAppCreated bool
	var out, errBuf bytes.Buffer
	// Interactive answers: review=Y, steward=Y, dependabot=Y, apply review App=Y, create merge App=Y, claude token=n
	app := &App{
		Version:          "test",
		HomeDir:          home,
		LaunchDaemonsDir: t.TempDir(),
		Exec:             fx,
		In:               strings.NewReader("y\ny\ny\ny\ny\nn\n"),
		Out:              &out,
		Err:              &errBuf,
		CreateAppFunc: func(_ context.Context, spec ghapp.ManifestSpec, opts ghapp.CreateOptions) (ghapp.AppCredentials, error) {
			mergeAppCreated = true
			if spec.Name != "meseer-gaffer-dep-fistful-web" {
				t.Errorf("unexpected merge App name: %q", spec.Name)
			}
			if opts.InstallTargetID != 555 || opts.InstallRepoID != 999 {
				t.Errorf("expected pre-selected target/repo IDs (555, 999), got (%d, %d)", opts.InstallTargetID, opts.InstallRepoID)
			}
			return ghapp.AppCredentials{
				ID:       202,
				ClientID: "Iv23liMERGE",
				Slug:     "meseer-gaffer-dep-fistful-web",
				PEM:      "-----BEGIN RSA PRIVATE KEY-----\nMERGE_KEY\n-----END RSA PRIVATE KEY-----\n",
			}, nil
		},
	}

	if err := app.Run(context.Background(), []string{"onboard", "--dir", dir}); err != nil {
		t.Fatalf("guided onboard failed: %v\nOut:\n%s\nErr:\n%s", err, out.String(), errBuf.String())
	}

	// All 3 modules scaffolded together.
	for _, rel := range []string{
		".github/workflows/review.yml",
		".github/workflows/review-retry.yml",
		".github/workflows/steward.yml",
		".github/workflows/dependabot-merge.yml",
		".github/dependabot.yml",
		"AGENTS.md",
	} {
		if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
			t.Errorf("expected %s to be scaffolded: %v", rel, err)
		}
	}
	// Already-online runner and already-installed plugins skipped without prompting.
	gotOut := out.String()
	if !strings.Contains(gotOut, "Self-hosted review runner already online") {
		t.Errorf("expected online runner skip message:\n%s", gotOut)
	}
	if !strings.Contains(gotOut, "TUI runner status plugins already installed") {
		t.Errorf("expected installed plugins skip message:\n%s", gotOut)
	}
	// Saved gaffer[bot] App applied to BOTH Actions and Dependabot secrets right away.
	if fx.capturedIn["gh secret set GAFFER_APP_ID --repo meseer/fistful-web"] != "Iv23liREVIEW" ||
		fx.capturedIn["gh secret set GAFFER_APP_ID --app dependabot --repo meseer/fistful-web"] != "Iv23liREVIEW" {
		t.Errorf("expected GAFFER_APP_ID in both Actions and Dependabot secrets; captured=%v", fx.capturedIn)
	}
	// Per-repo Dependabot merge App created inline.
	if !mergeAppCreated || fx.capturedIn["gh secret set DEPENDABOT_APP_ID --repo meseer/fistful-web"] != "Iv23liMERGE" {
		t.Errorf("expected Dependabot merge App to be configured inline; created=%v captured=%v", mergeAppCreated, fx.capturedIn)
	}
}

func TestOnboardSkipsRunnerPromptOnPublicRepoAndRejectsInvalidModules(t *testing.T) {
	dir := t.TempDir()
	var out, errBuf bytes.Buffer
	app := &App{Version: "test", Exec: &authStubExec{}, In: strings.NewReader(""), Out: &out, Err: &errBuf}
	if err := app.Run(context.Background(), []string{"onboard", "meseer/public-repo", "--modules", "bogus", "--dir", dir}); err == nil {
		t.Fatalf("expected error for unknown module in --modules")
	}

	fx := &authStubExec{
		outputs: map[string]string{
			"gh api repos/meseer/public-repo":                      `{"id":1,"full_name":"meseer/public-repo","private":false,"default_branch":"main","owner":{"id":2,"type":"User"}}`,
			"gh secret list --repo meseer/public-repo --json name": `[{"name":"CLAUDE_CODE_OAUTH_TOKEN"}]`,
		},
	}
	out.Reset()
	appPub := &App{Version: "test", HomeDir: t.TempDir(), Exec: fx, In: strings.NewReader(""), Out: &out, Err: &errBuf}
	if err := appPub.Run(context.Background(), []string{"onboard", "meseer/public-repo", "--modules", "review", "--yes", "--dry-run", "--dir", dir}); err != nil {
		t.Fatalf("public repo dry-run onboard failed: %v\nOut:\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "Public repository: skipping self-hosted runner") {
		t.Errorf("expected public repo runner skip notice:\n%s", out.String())
	}
}

func TestOnboardYesSkipsBrowserAppLinuxRunnerNotSkippedAndWarnsUnmirroredClaude(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()
	fx := &authStubExec{
		lookups: map[string]error{"claude": os.ErrNotExist},
		outputs: map[string]string{
			"git -C " + dir + " remote get-url origin":                               "https://github.com/meseer/demo.git\n",
			"gh auth status":                                                         "Logged in\n",
			"id ci":                                                                  "uid=502(ci)\n",
			"df -h /":                                                                "Filesystem Size Used Avail\n/dev/disk3 500Gi 200Gi 300Gi\n",
			"gh api repos/meseer/demo":                                               `{"id":10,"full_name":"meseer/demo","private":true,"default_branch":"main","owner":{"id":20,"type":"User"}}`,
			// F3: Linux-only online runner does NOT match default macOS ARM64 review labels.
			"gh api repos/meseer/demo/actions/runners":                               `{"runners":[{"id":1,"name":"linux-build","status":"online","labels":[{"name":"self-hosted"},{"name":"Linux"},{"name":"X64"}]}]}`,
			"gh variable list --repo meseer/demo --json name,value":                  `[]`,
			"gh api repos/meseer/demo/labels --paginate --jq .[].name":               "dependencies\n",
			// F4: CLAUDE_CODE_OAUTH_TOKEN in Actions only, missing in Dependabot secrets.
			"gh secret list --repo meseer/demo --json name":                          `[{"name":"CLAUDE_CODE_OAUTH_TOKEN"}]`,
			"gh secret list --app dependabot --repo meseer/demo --json name":         `[]`,
		},
	}

	var browserCalled bool
	var out, errBuf bytes.Buffer
	app := &App{
		Version:          "test",
		HomeDir:          home,
		LaunchDaemonsDir: t.TempDir(),
		Exec:             fx,
		In:               strings.NewReader(""),
		Out:              &out,
		Err:              &errBuf,
		CreateAppFunc: func(_ context.Context, _ ghapp.ManifestSpec, _ ghapp.CreateOptions) (ghapp.AppCredentials, error) {
			browserCalled = true
			return ghapp.AppCredentials{}, nil
		},
	}

	// Run --yes --skip-runner (so runner add isn't invoked on test machine) and verify F1 + F4.
	if err := app.Run(context.Background(), []string{"onboard", "--dir", dir, "--yes", "--skip-runner", "--no-plugins"}); err != nil {
		t.Fatalf("onboard --yes failed: %v\nOut:\n%s\nErr:\n%s", err, out.String(), errBuf.String())
	}
	if browserCalled {
		t.Fatalf("F1: onboard --yes must never launch interactive browser App creation")
	}
	got := out.String()
	if !strings.Contains(got, "run interactively: gaffer auth dependabot meseer/demo") {
		t.Errorf("F1: expected unattended dependabot hint:\n%s", got)
	}
	if !strings.Contains(got, "gaffer auth claude --dependabot meseer/demo") {
		t.Errorf("F4: expected warning for unmirrored CLAUDE_CODE_OAUTH_TOKEN:\n%s", got)
	}

	// F3: verify Linux-only runner does NOT suppress runner setup (tested via --dry-run without --skip-runner).
	out.Reset()
	fx.outputs["gh api repos/actions/runner/releases/latest"] = `{"tag_name":"v2.323.0","assets":[` +
		`{"name":"actions-runner-osx-arm64-2.323.0.tar.gz","browser_download_url":"https://example.test/r.tar.gz","digest":"sha256:` + strings.Repeat("a", 64) + `"},` +
		`{"name":"actions-runner-osx-x64-2.323.0.tar.gz","browser_download_url":"https://example.test/x.tar.gz","digest":"sha256:` + strings.Repeat("b", 64) + `"}` +
		`]}`
	if err := app.Run(context.Background(), []string{"onboard", "--dir", dir, "--yes", "--dry-run", "--no-plugins"}); err != nil {
		t.Fatalf("onboard dry-run with Linux runner failed: %v\nOut:\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "Self-hosted review runner already online") {
		t.Fatalf("F3: Linux build runner must NOT satisfy macOS ARM64 review runner check:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "[dry-run] LaunchDaemon:") {
		t.Fatalf("F3: expected Mac runner registration dry-run when only a Linux runner exists:\n%s", out.String())
	}

	// F2: verify enable dependabot with /dev/null stdin treats EOF as No and never launches browser.
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close()
	out.Reset()
	appEOF := &App{
		Version: "test",
		HomeDir: home,
		Exec:    fx,
		In:      devNull,
		Out:     &out,
		Err:     &errBuf,
		CreateAppFunc: func(_ context.Context, _ ghapp.ManifestSpec, _ ghapp.CreateOptions) (ghapp.AppCredentials, error) {
			t.Fatalf("F2: /dev/null EOF must NEVER launch browser App creation")
			return ghapp.AppCredentials{}, nil
		},
	}
	if err := appEOF.Run(context.Background(), []string{"enable", "dependabot", "--dir", dir}); err != nil {
		t.Fatalf("F2: enable dependabot with /dev/null stdin failed: %v", err)
	}
	if !strings.Contains(out.String(), "gaffer auth dependabot meseer/demo") {
		t.Errorf("F2: expected dependabot hint on /dev/null EOF, got:\n%s", out.String())
	}
}

func TestOnboardOffersClaudeTokenByDefault(t *testing.T) {
	const setSecret = "gh secret set CLAUDE_CODE_OAUTH_TOKEN --repo meseer/demo"
	token := "sk-ant-oat01-" + strings.Repeat("a", 95)
	run := func(stdin string, lookups map[string]error, extra ...string) (*authStubExec, string) {
		t.Helper()
		noFile := errors.New("HTTP 404")
		fx := &authStubExec{
			lookups: lookups,
			errs: map[string]error{
				"gh api repos/meseer/demo/contents/.github/dependabot.yml --jq .type":  noFile,
				"gh api repos/meseer/demo/contents/.github/dependabot.yaml --jq .type": noFile,
			},
			outputs: map[string]string{
				"gh api repos/meseer/demo":                              `{"id":1,"full_name":"meseer/demo","private":true,"default_branch":"main","owner":{"id":2,"type":"User"}}`,
				"gh api repos/meseer/demo/actions/runners":              `{"runners":[{"id":1,"name":"demo-ci","status":"online","labels":[{"name":"self-hosted"},{"name":"macOS"},{"name":"ARM64"}]}]}`,
				"gh secret list --repo meseer/demo --json name":         `[]`,
				"gh variable list --repo meseer/demo --json name,value": `[]`,
			},
			runOut: map[string]string{
				"script -q /dev/null claude setup-token":    token + "\n", // macOS
				"script -q -c claude setup-token /dev/null": token + "\n", // Linux
			},
		}
		var out bytes.Buffer
		app := &App{Version: "test", HomeDir: t.TempDir(), LaunchDaemonsDir: t.TempDir(), Exec: fx, In: strings.NewReader(stdin), Out: &out, Err: &out}
		args := append([]string{"onboard", "meseer/demo", "--skip-workflows", "--no-plugins"}, extra...)
		if err := app.Run(context.Background(), args); err != nil {
			t.Fatalf("onboard %v failed: %v\n%s", extra, err, out.String())
		}
		if !strings.Contains(out.String(), "reviews on your self-hosted runner sign in") {
			t.Errorf("%v: expected an explanation of the token:\n%s", extra, out.String())
		}
		return fx, out.String()
	}

	// Pressing Enter accepts, and the token never reaches the terminal.
	fx, out := run("\n", nil)
	if fx.capturedIn[setSecret] != token || strings.Contains(out, token) {
		t.Errorf("expected masked token to be stored by default; captured=%v\n%s", fx.capturedIn, out)
	}

	// Declined, --yes, and --dry-run store nothing.
	for _, tc := range []struct {
		stdin string
		extra []string
	}{{"n\n", nil}, {"", []string{"--yes"}}, {"", []string{"--dry-run"}}} {
		if fx, out := run(tc.stdin, nil, tc.extra...); fx.capturedIn[setSecret] != "" {
			t.Errorf("%v: stored a token unexpectedly:\n%s", tc.extra, out)
		}
	}

	// A failed setup warns, and onboarding still finishes.
	_, out = run("\n", map[string]error{"claude": os.ErrNotExist})
	if !strings.Contains(out, "did not complete") || !strings.Contains(out, "Running doctor check") {
		t.Errorf("expected a warning and the doctor run:\n%s", out)
	}
}
