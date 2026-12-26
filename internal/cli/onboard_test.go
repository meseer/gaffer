package cli

import (
	"bytes"
	"context"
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
	if !strings.Contains(gotOut, "Self-hosted runner already online") {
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
