package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/meseer/gaffer/internal/executil"
	"github.com/meseer/gaffer/internal/ghapp"

	"github.com/meseer/gaffer/internal/macos"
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
	// Mark Antigravity plugin + enabled CLI statusLine as already installed (and no Claude dir) so step 3 skips prompting.
	agyLink := filepath.Join(home, ".gemini", "config", "plugins", "gaffer-runner")
	if err := os.MkdirAll(agyLink, 0o755); err != nil {
		t.Fatal(err)
	}
	agyCLIDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(agyCLIDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyCLIDir, "settings.json"),
		[]byte(`{"statusLine":{"type":"command","command":"gaffer runner status --short","enabled":true,"stack_with_default":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	fx := &authStubExec{
		lookups: map[string]error{"claude": os.ErrNotExist},
		outputs: map[string]string{
			"git -C " + dir + " remote get-url origin": "https://github.com/meseer/fistful-web.git\n",
			"gh auth status":                  "Logged in\n",
			"id ci":                           "uid=502(ci)\n",
			"df -h /":                         "Filesystem Size Used Avail\n/dev/disk3 500Gi 200Gi 300Gi\n",
			"gh api repos/meseer/fistful-web": `{"id":999,"full_name":"meseer/fistful-web","private":true,"default_branch":"main","owner":{"id":555,"type":"User"}}`,
			"gh api repos/meseer/fistful-web/actions/runners":                       `{"runners":[{"id":1,"name":"fistful-web-ci","status":"online","labels":[{"name":"self-hosted"},{"name":"fistful-web-ci"}]}]}`,
			"gh api repos/meseer/fistful-web/labels --paginate --jq .[].name":       "bug\n",
			"gh secret list --repo meseer/fistful-web --json name":                  `[]`,
			"gh secret list --app dependabot --repo meseer/fistful-web --json name": `[]`,
			"gh variable list --repo meseer/fistful-web --json name,value":          `[{"name":"REVIEW_RUNNER","value":"[\"self-hosted\",\"fistful-web-ci\"]"}]`,
		},
	}

	var mergeAppCreated bool
	var out, errBuf bytes.Buffer
	// Interactive answers: ONLY 1 prompt needed — create merge App=Y (modules, plugins, saved review App all run with 0 prompts; claude token=n).
	app := &App{
		Version:          "test",
		HomeDir:          home,
		LaunchDaemonsDir: t.TempDir(),
		Exec:             fx,
		In:               strings.NewReader("y\nn\n"),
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

	commands := strings.Join(fx.runs, "\n")
	for _, name := range []string{"REVIEW_RETRY_RUNNER", "STEWARD_RUNNER", "DEPENDABOT_MERGE_RUNNER"} {
		want := "gh variable set " + name + ` --repo meseer/fistful-web --body ["self-hosted","fistful-web-ci"]`
		if !strings.Contains(commands, want) {
			t.Errorf("missing runner setting %s", name)
		}
	}
	if strings.Contains(commands, "gh variable set REVIEW_RUNNER ") {
		t.Error("overwrote existing review runner")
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
			"git -C " + dir + " remote get-url origin": "https://github.com/meseer/demo.git\n",
			"gh auth status":           "Logged in\n",
			"id ci":                    "uid=502(ci)\n",
			"df -h /":                  "Filesystem Size Used Avail\n/dev/disk3 500Gi 200Gi 300Gi\n",
			"gh api repos/meseer/demo": `{"id":10,"full_name":"meseer/demo","private":true,"default_branch":"main","owner":{"id":20,"type":"User"}}`,
			// F3: Linux-only online runner does NOT match default macOS ARM64 review labels.
			"gh api repos/meseer/demo/actions/runners":                 `{"runners":[{"id":1,"name":"linux-build","status":"online","labels":[{"name":"self-hosted"},{"name":"Linux"},{"name":"X64"}]}]}`,
			"gh variable list --repo meseer/demo --json name,value":    `[]`,
			"gh api repos/meseer/demo/labels --paginate --jq .[].name": "dependencies\n",
			// F4: CLAUDE_CODE_OAUTH_TOKEN in Actions only, missing in Dependabot secrets.
			"gh secret list --repo meseer/demo --json name":                  `[{"name":"CLAUDE_CODE_OAUTH_TOKEN"}]`,
			"gh secret list --app dependabot --repo meseer/demo --json name": `[]`,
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

// demoVars is the repository's Actions variables; by default reviews run on the Mac.
var demoVars = macVars

const macVars = `[{"name":"REVIEW_RUNNER","value":"[\"self-hosted\",\"macOS\",\"ARM64\"]"}]`

func onboardDemo(t *testing.T, fx *authStubExec, private bool, stdin string, extra ...string) string {
	t.Helper()
	noFile := errors.New("HTTP 404")
	if fx.errs == nil {
		fx.errs = map[string]error{}
	}
	fx.errs["gh api repos/meseer/demo/contents/.github/dependabot.yml --jq .type"] = noFile
	fx.errs["gh api repos/meseer/demo/contents/.github/dependabot.yaml --jq .type"] = noFile
	runnersJSON := `{"runners":[{"id":1,"name":"demo-ci","status":"online","labels":[{"name":"self-hosted"},{"name":"macOS"},{"name":"ARM64"}]}]}`
	varsJSON := demoVars
	if !private {
		runnersJSON = `{"runners":[]}`
		varsJSON = `[{"name":"REVIEW_BACKEND","value":"claude"}]`
	}
	fx.outputs = map[string]string{
		"gh api repos/meseer/demo":                              fmt.Sprintf(`{"id":1,"full_name":"meseer/demo","private":%v,"default_branch":"main","owner":{"id":2,"type":"User"}}`, private),
		"gh api repos/meseer/demo/actions/runners":              runnersJSON,
		"gh secret list --repo meseer/demo --json name":         `[]`,
		"gh variable list --repo meseer/demo --json name,value": varsJSON,
	}
	fx.runOut = map[string]string{
		"script -q /dev/null claude setup-token":    testClaudeToken + "\n", // macOS
		"script -q -c claude setup-token /dev/null": testClaudeToken + "\n", // Linux
	}
	var out bytes.Buffer
	app := &App{Version: "test", HomeDir: t.TempDir(), LaunchDaemonsDir: t.TempDir(), Exec: fx, In: strings.NewReader(stdin), Out: &out, Err: &out}
	args := append([]string{"onboard", "meseer/demo", "--skip-workflows", "--no-plugins"}, extra...)
	if err := app.Run(context.Background(), args); err != nil {
		t.Fatalf("onboard %v failed: %v\n%s", extra, err, out.String())
	}
	if strings.Contains(out.String(), testClaudeToken) || strings.Contains(strings.Join(fx.runs, "\n"), testClaudeToken) {
		t.Error("token leaked to output or a command line")
	}
	return out.String()
}

func TestOnboardSkipWorkflowsConfiguresSelectedRunners(t *testing.T) {
	defer func() { demoVars = macVars }()
	demoVars = `[{"name":"STEWARD_RUNNER","value":"\"ubuntu-latest\""}]`
	fx := &authStubExec{}
	onboardDemo(t, fx, true, "", "--yes", "--modules", "steward,dependabot")
	commands := strings.Join(fx.runs, "\n")
	if !strings.Contains(commands, `gh variable set DEPENDABOT_MERGE_RUNNER --repo meseer/demo --body ["self-hosted","macOS","ARM64"]`) {
		t.Error("missing merge runner")
	}
	for _, name := range []string{"STEWARD_RUNNER", "REVIEW_RUNNER", "REVIEW_RETRY_RUNNER"} {
		if strings.Contains(commands, "gh variable set "+name+" ") {
			t.Errorf("unexpected change to %s", name)
		}
	}
}

func TestOnboardSetsUpRunnerLoginsOnPrivateRepo(t *testing.T) {
	missing := func(names ...string) *authStubExec {
		fx := &authStubExec{errs: map[string]error{}}
		for _, n := range names {
			l, _ := macos.FindReviewerLogin(n)
			for _, f := range []string{l.File, l.AltFile} {
				fx.errs["test -s /Users/ci/"+f] = errors.New("exit status 1")
			}
		}
		return fx
	}

	// Everything present: no prompt, no sudo, no repository secret.
	fx := missing()
	out := onboardDemo(t, fx, true, "")
	if strings.Contains(strings.Join(fx.runs, "\n"), "sudo") || strings.Contains(out, "now?") {
		t.Errorf("expected no sudo or prompts when logins exist:\n%s", out)
	}

	// Only Claude missing: Enter stores the token for the runner user, not on the repository.
	fx = missing("claude")
	out = onboardDemo(t, fx, true, "\n")
	if fx.capturedIn[storeClaudeCmd] != testClaudeToken+"\n" {
		t.Errorf("expected token stored for ci; captured=%v\n%s", fx.capturedIn, out)
	}
	if _, ok := fx.capturedIn["gh secret set CLAUDE_CODE_OAUTH_TOKEN --repo meseer/demo"]; ok {
		t.Error("private repo with a runner must not get a repository secret")
	}

	// --yes and --dry-run never start a login.
	for _, flag := range []string{"--yes", "--dry-run"} {
		fx = missing("agy", "claude", "codex")
		out = onboardDemo(t, fx, true, "", flag)
		if strings.Contains(strings.Join(fx.runs, "\n"), "login") || !strings.Contains(out, "gaffer auth agy") {
			t.Errorf("%s: expected hints only:\n%s", flag, out)
		}
	}

	// A failed login warns and onboarding still finishes.
	fx = missing("claude")
	fx.lookups = map[string]error{"claude": os.ErrNotExist}
	if out = onboardDemo(t, fx, true, "\n"); !strings.Contains(out, "Re-run later: gaffer auth claude") || !strings.Contains(out, "Doctor check") {
		t.Errorf("expected warning and doctor run:\n%s", out)
	}

	// Opt-in Codex must NOT prompt during onboard (prints a dim tip instead).
	fx = missing("codex")
	out = onboardDemo(t, fx, true, "")
	if strings.Contains(out, "Log ci in to Codex") || !strings.Contains(out, "gaffer auth codex") {
		t.Errorf("expected opt-in codex tip without prompt:\n%s", out)
	}
}

func TestOnboardStoresRepoSecretForPublicRepo(t *testing.T) {
	const setSecret = "gh secret set CLAUDE_CODE_OAUTH_TOKEN --repo meseer/demo"
	fx := &authStubExec{}
	if out := onboardDemo(t, fx, false, "\n"); fx.capturedIn[setSecret] != testClaudeToken {
		t.Errorf("expected repository secret on a public repo; captured=%v\n%s", fx.capturedIn, out)
	}
	for _, tc := range []struct {
		stdin string
		extra []string
	}{{"n\n", nil}, {"", []string{"--yes"}}, {"", []string{"--dry-run"}}} {
		fx = &authStubExec{}
		if out := onboardDemo(t, fx, false, tc.stdin, tc.extra...); fx.capturedIn[setSecret] != "" {
			t.Errorf("%v: stored a secret unexpectedly:\n%s", tc.extra, out)
		}
	}
}

func TestClaudeCredentialFollowsWhereClaudeRuns(t *testing.T) {
	const setSecret = "gh secret set CLAUDE_CODE_OAUTH_TOKEN --repo meseer/demo"
	defer func() { demoVars = macVars }()
	// A private repo with a Mac runner still runs Claude on ubuntu-latest in all of these.
	for _, vars := range []string{
		`[]`,
		`[{"name":"REVIEW_RUNNER","value":"\"ubuntu-latest\""}]`,
		`[{"name":"REVIEW_RUNNER","value":"[\"self-hosted\",\"macOS\"]"},{"name":"CLAUDE_RUNNER","value":"\"ubuntu-latest\""}]`,
	} {
		demoVars = vars
		fx := &authStubExec{}
		out := onboardDemo(t, fx, true, "\n")
		if fx.capturedIn[setSecret] != testClaudeToken || strings.Contains(out, "Claude login ready") {
			t.Errorf("%s: expected the repository secret, captured=%v\n%s", vars, fx.capturedIn, out)
		}
		if !strings.Contains(out, "Claude reviews on GitHub-hosted runners cannot sign in") {
			t.Errorf("%s: expected doctor to warn about the missing secret:\n%s", vars, out)
		}
	}
	for raw, want := range map[string]bool{`["self-hosted","x"]`: true, `"self-hosted"`: true, `"ubuntu-latest"`: false, ``: false, `bad`: false} {
		if got := claudeRunsSelfHosted(map[string]string{"REVIEW_RUNNER": raw}); got != want {
			t.Errorf("claudeRunsSelfHosted(%s) = %v, want %v", raw, got, want)
		}
	}
}

func TestOnboardInstallsAgyHooksWhenOnlyCustomStatusLineExists(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()

	// Seed Antigravity CLI with a custom statusLine and NO gaffer-runner plugin symlink.
	agyCLIDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(agyCLIDir, 0o755); err != nil {
		t.Fatal(err)
	}
	agySettings := filepath.Join(agyCLIDir, "settings.json")
	if err := os.WriteFile(agySettings,
		[]byte(`{"statusLine":{"type":"command","command":"~/my-status.sh","enabled":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	fx := &authStubExec{
		lookups: map[string]error{"claude": os.ErrNotExist},
		outputs: map[string]string{
			"git -C " + dir + " remote get-url origin":                         "https://github.com/meseer/demo.git\n",
			"gh auth status":                                                   "Logged in\n",
			"gh api repos/meseer/demo":                                         `{"id":1,"full_name":"meseer/demo","private":false,"default_branch":"main","owner":{"id":2,"type":"User"}}`,
			"gh secret list --repo meseer/demo --json name":                    `[{"name":"GAFFER_APP_ID"},{"name":"GAFFER_APP_PRIVATE_KEY"},{"name":"CLAUDE_CODE_OAUTH_TOKEN"}]`,
			"gh variable list --repo meseer/demo --json name,value":            `[]`,
			"gh api repos/meseer/demo/actions/runners":                         `{"runners":[]}`,
			"gh api repos/meseer/demo/labels --paginate --jq .[].name":         "",
		},
	}

	var out, errBuf bytes.Buffer
	app := &App{
		Version:          "test",
		HomeDir:          home,
		LaunchDaemonsDir: t.TempDir(),
		Exec:             fx,
		Out:              &out,
		Err:              &errBuf,
	}
	if err := app.Run(context.Background(), []string{"onboard", "--dir", dir, "--modules", "review", "--yes"}); err != nil {
		t.Fatalf("onboard failed: %v\nOut:\n%s\nErr:\n%s", err, out.String(), errBuf.String())
	}

	agyLink := filepath.Join(home, ".gemini", "config", "plugins", "gaffer-runner")
	if _, err := os.Lstat(agyLink); err != nil {
		t.Fatalf("F5: expected onboard to install gaffer-runner symlink when only custom statusLine existed: %v\nOut:\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "TUI runner status plugins already installed") {
		t.Errorf("F5: onboard falsely reported plugins already installed:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "Kept existing custom statusLine") {
		t.Errorf("F5: expected custom statusLine tip during onboard:\n%s", out.String())
	}
	raw, _ := os.ReadFile(agySettings)
	if !strings.Contains(string(raw), "~/my-status.sh") {
		t.Fatalf("F5: onboard overwrote custom statusLine:\n%s", string(raw))
	}
}

// onboardHybridExec wraps hybridGitExec with OS-independent stubs for runner user checks
// and optional gh command errors so onboard PR-order tests pass on Linux CI and macOS alike.
type onboardHybridExec struct {
	hybridGitExec
	ghErr map[string]error
}

func (o *onboardHybridExec) LookPath(file string) (string, error) {
	if file == "claude" || file == "agy" {
		return "", os.ErrNotExist
	}
	return o.hybridGitExec.LookPath(file)
}

func (o *onboardHybridExec) Output(ctx context.Context, name string, args ...string) (string, error) {
	if name == "id" {
		return "uid=502(ci)\n", nil
	}
	if name == "gh" {
		key := strings.Join(args, " ")
		o.ghCalls = append(o.ghCalls, key)
		bestErrLen := -1
		var bestErr error
		for prefix, err := range o.ghErr {
			if strings.HasPrefix(key, prefix) && len(prefix) > bestErrLen {
				bestErrLen = len(prefix)
				bestErr = err
			}
		}
		bestOutLen := -1
		var bestOut string
		for prefix, val := range o.ghOut {
			if strings.HasPrefix(key, prefix) && len(prefix) > bestOutLen {
				bestOutLen = len(prefix)
				bestOut = val
			}
		}
		if bestErrLen >= 0 && bestErrLen >= bestOutLen {
			return "", bestErr
		}
		if bestOutLen >= 0 {
			return bestOut, nil
		}
		return "", nil
	}
	return o.hybridGitExec.Output(ctx, name, args...)
}

func (o *onboardHybridExec) Run(ctx context.Context, opts executil.RunOptions, name string, args ...string) error {
	if name == "test" {
		return nil
	}
	if name == "gh" {
		key := strings.Join(args, " ")
		for prefix, err := range o.ghErr {
			if strings.HasPrefix(key, prefix) {
				o.ghCalls = append(o.ghCalls, key)
				return err
			}
		}
	}
	return o.hybridGitExec.Run(ctx, opts, name, args...)
}

func TestOnboardConfiguresCredentialsAndPublicVarsBeforeOpeningPR(t *testing.T) {
	makeRepo := func(t *testing.T) string {
		t.Helper()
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
		if err := os.WriteFile(filepath.Join(work, "README.md"), []byte("# demo\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(work, "add", "README.md")
		runGit(work, "commit", "-m", "initial")
		runGit(work, "remote", "add", "origin", bare)
		runGit(work, "push", "-u", "origin", "main")
		return work
	}

	// 1. Private repo: saved review App secrets must be applied BEFORE `gh pr create`.
	t.Run("private_repo_sets_app_before_pr", func(t *testing.T) {
		work := makeRepo(t)
		home := t.TempDir()
		store := ghapp.FileStore{HomeDir: home}
		if err := store.Save(context.Background(), "meseer", ghapp.AppCredentials{
			ID:       101,
			ClientID: "Iv23liREVIEW",
			Slug:     "meseer-gaffer",
			PEM:      "-----BEGIN RSA PRIVATE KEY-----\nKEY\n-----END RSA PRIVATE KEY-----\n",
		}); err != nil {
			t.Fatal(err)
		}
		hx := &onboardHybridExec{
			hybridGitExec: hybridGitExec{
				ghOut: map[string]string{
					"auth status":                           "Logged in",
					"api repos/meseer/demo/labels":          "dependencies\n",
					"api repos/meseer/demo/actions/runners": `{"runners":[{"id":1,"name":"demo-ci","status":"online","labels":[{"name":"self-hosted"},{"name":"macOS"},{"name":"ARM64"}]}]}`,
					"api repos/meseer/demo":                 `{"id":1,"full_name":"meseer/demo","private":true,"default_branch":"main","owner":{"id":2,"type":"User"}}`,
					"variable list":                         `[{"name":"REVIEW_RUNNER","value":"[\"self-hosted\",\"macOS\",\"ARM64\"]"}]`,
					"secret list":                           `[]`,
					"pr create":                             "https://github.com/meseer/demo/pull/1\n",
				},
			},
			ghErr: map[string]error{
				"api repos/meseer/demo/contents/.github/dependabot": errors.New("HTTP 404"),
			},
		}
		var out, errBuf bytes.Buffer
		app := &App{
			Version:          "test",
			HomeDir:          home,
			LaunchDaemonsDir: t.TempDir(),
			Exec:             hx,
			Out:              &out,
			Err:              &errBuf,
		}
		if err := app.Run(context.Background(), []string{"onboard", "--dir", work, "--modules", "review", "--no-plugins", "--yes"}); err != nil {
			t.Fatalf("private onboard failed: %v\nOut:\n%s\nErr:\n%s", err, out.String(), errBuf.String())
		}
		secretIdx, prIdx := -1, -1
		for i, call := range hx.ghCalls {
			if strings.HasPrefix(call, "secret set GAFFER_APP_ID") && secretIdx < 0 {
				secretIdx = i
			}
			if strings.HasPrefix(call, "pr create") && prIdx < 0 {
				prIdx = i
			}
		}
		if secretIdx < 0 || prIdx < 0 || secretIdx > prIdx {
			t.Fatalf("expected GAFFER_APP_ID secret set before pr create (secretIdx=%d, prIdx=%d); calls=%v", secretIdx, prIdx, hx.ghCalls)
		}
	})

	// 2. Public repo: REVIEW_BACKEND, REVIEW_RETRY_RUNNER, and STEWARD_BACKEND must be set
	// BEFORE `gh pr create`, never mutated under --dry-run, and never overwritten when set.
	t.Run("public_repo_sets_vars_before_pr", func(t *testing.T) {
		work := makeRepo(t)
		hx := &onboardHybridExec{
			hybridGitExec: hybridGitExec{
				ghOut: map[string]string{
					"auth status":                  "Logged in",
					"api repos/meseer/demo/labels": "",
					"api repos/meseer/demo":        `{"id":1,"full_name":"meseer/demo","private":false,"default_branch":"main","owner":{"id":2,"type":"User"}}`,
					"variable list":                `[]`,
					"secret list":                  `[{"name":"CLAUDE_CODE_OAUTH_TOKEN"}]`,
					"pr create":                    "https://github.com/meseer/demo/pull/2\n",
				},
			},
			ghErr: map[string]error{
				"api repos/meseer/demo/contents/.github/dependabot": errors.New("HTTP 404"),
			},
		}
		var out, errBuf bytes.Buffer
		app := &App{
			Version:          "test",
			HomeDir:          t.TempDir(),
			LaunchDaemonsDir: t.TempDir(),
			Exec:             hx,
			Out:              &out,
			Err:              &errBuf,
		}
		// Dry-run must preview without calling gh variable set or gh pr create.
		if err := app.Run(context.Background(), []string{"onboard", "--dir", work, "--modules", "review,steward", "--no-plugins", "--yes", "--dry-run"}); err != nil {
			t.Fatalf("public dry-run onboard failed: %v\nOut:\n%s", err, out.String())
		}
		for _, call := range hx.ghCalls {
			if strings.HasPrefix(call, "variable set") || strings.HasPrefix(call, "pr create") {
				t.Fatalf("dry-run must not mutate variables or open PR; call=%q", call)
			}
		}
		if !strings.Contains(out.String(), "Would set REVIEW_BACKEND=claude") ||
			!strings.Contains(out.String(), `Would set REVIEW_RETRY_RUNNER="ubuntu-latest"`) ||
			!strings.Contains(out.String(), "Would set STEWARD_BACKEND=claude") {
			t.Errorf("expected public repo variable dry-run preview:\n%s", out.String())
		}

		// Real run sets all three variables strictly before gh pr create.
		out.Reset()
		hx.ghCalls = nil
		if err := app.Run(context.Background(), []string{"onboard", "--dir", work, "--modules", "review,steward", "--no-plugins", "--yes"}); err != nil {
			t.Fatalf("public onboard failed: %v\nOut:\n%s\nErr:\n%s", err, out.String(), errBuf.String())
		}
		backendIdx, retryIdx, stewardIdx, prIdx := -1, -1, -1, -1
		for i, call := range hx.ghCalls {
			if strings.HasPrefix(call, "variable set REVIEW_BACKEND") && backendIdx < 0 {
				backendIdx = i
			}
			if strings.HasPrefix(call, "variable set REVIEW_RETRY_RUNNER") && retryIdx < 0 {
				retryIdx = i
			}
			if strings.HasPrefix(call, "variable set STEWARD_BACKEND") && stewardIdx < 0 {
				stewardIdx = i
			}
			if strings.HasPrefix(call, "pr create") && prIdx < 0 {
				prIdx = i
			}
		}
		if backendIdx < 0 || retryIdx < 0 || stewardIdx < 0 || prIdx < 0 ||
			backendIdx > prIdx || retryIdx > prIdx || stewardIdx > prIdx {
			t.Fatalf("expected REVIEW_BACKEND, REVIEW_RETRY_RUNNER & STEWARD_BACKEND set before pr create (backend=%d, retry=%d, steward=%d, pr=%d); calls=%v",
				backendIdx, retryIdx, stewardIdx, prIdx, hx.ghCalls)
		}

		// Existing values must not be overwritten.
		out.Reset()
		hx.ghCalls = nil
		hx.ghOut["variable list"] = `[{"name":"REVIEW_BACKEND","value":"claude"},{"name":"REVIEW_RETRY_RUNNER","value":"\"ubuntu-latest\""},{"name":"STEWARD_BACKEND","value":"claude"}]`
		hx.ghOut["pr list"] = "https://github.com/meseer/demo/pull/2\n"
		if err := app.Run(context.Background(), []string{"onboard", "--dir", work, "--modules", "review,steward", "--no-plugins", "--yes"}); err != nil {
			t.Fatalf("second public onboard failed: %v\nOut:\n%s", err, out.String())
		}
		for _, call := range hx.ghCalls {
			if strings.HasPrefix(call, "variable set ") {
				t.Fatalf("must not overwrite already-set variables; call=%q", call)
			}
		}
	})

	// 3. F1: Public repo variable list/set failures must warn visibly with exact next commands.
	t.Run("public_repo_var_errors_warn_with_commands", func(t *testing.T) {
		work := makeRepo(t)
		hx := &onboardHybridExec{
			hybridGitExec: hybridGitExec{
				ghOut: map[string]string{
					"auth status":                  "Logged in",
					"api repos/meseer/demo/labels": "",
					"api repos/meseer/demo":        `{"id":1,"full_name":"meseer/demo","private":false,"default_branch":"main","owner":{"id":2,"type":"User"}}`,
					"secret list":                  `[{"name":"CLAUDE_CODE_OAUTH_TOKEN"}]`,
					"pr create":                    "https://github.com/meseer/demo/pull/3\n",
				},
			},
			ghErr: map[string]error{
				"api repos/meseer/demo/contents/.github/dependabot": errors.New("HTTP 404"),
				"variable list": errors.New("HTTP 403 forbidden"),
			},
		}
		var out, errBuf bytes.Buffer
		app := &App{
			Version:          "test",
			HomeDir:          t.TempDir(),
			LaunchDaemonsDir: t.TempDir(),
			Exec:             hx,
			Out:              &out,
			Err:              &errBuf,
		}
		if err := app.Run(context.Background(), []string{"onboard", "--dir", work, "--modules", "review,steward", "--no-plugins", "--yes", "--dry-run"}); err != nil {
			t.Fatalf("public onboard with variable list error failed: %v\nOut:\n%s", err, out.String())
		}
		got := out.String()
		for _, want := range []string{
			"HTTP 403 forbidden",
			"gh variable set REVIEW_BACKEND --body 'claude' --repo meseer/demo",
			`gh variable set REVIEW_RETRY_RUNNER --body '"ubuntu-latest"' --repo meseer/demo`,
			"gh variable set STEWARD_BACKEND --body 'claude' --repo meseer/demo",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("F1: expected warning with %q on variable list failure:\n%s", want, got)
			}
		}

		// Also verify SetVariable failure includes the exact next command.
		out.Reset()
		delete(hx.ghErr, "variable list")
		hx.ghOut["variable list"] = `[]`
		hx.ghErr["variable set"] = errors.New("HTTP 403 write denied")
		hx.ghOut["pr list"] = "https://github.com/meseer/demo/pull/3\n"
		if err := app.Run(context.Background(), []string{"onboard", "--dir", work, "--modules", "review,steward", "--no-plugins", "--yes"}); err != nil {
			t.Fatalf("public onboard with variable set error failed: %v\nOut:\n%s", err, out.String())
		}
		got = out.String()
		for _, want := range []string{
			"HTTP 403 write denied",
			"gh variable set REVIEW_BACKEND --body 'claude' --repo meseer/demo",
			`gh variable set REVIEW_RETRY_RUNNER --body '"ubuntu-latest"' --repo meseer/demo`,
			"gh variable set STEWARD_BACKEND --body 'claude' --repo meseer/demo",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("F1: expected warning with %q on variable set failure:\n%s", want, got)
			}
		}
	})
}

func TestOnboardAdoptsExistingGafferWorkflowsWithoutOpeningPR(t *testing.T) {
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
	for _, d := range []string{bare, filepath.Join(work, ".github", "workflows")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	runGit(bare, "init", "--bare", "-b", "main")
	runGit(work, "init", "-b", "main")
	runGit(work, "config", "user.email", "test@example.com")
	runGit(work, "config", "user.name", "Test User")

	seed := map[string]string{
		".github/workflows/self-review.yml":           "jobs:\n  r:\n    uses: meseer/gaffer/.github/workflows/review.yml@v0\n",
		".github/workflows/self-review-retry.yml":     "jobs:\n  rr:\n    uses: meseer/gaffer/.github/workflows/review-retry.yml@v0\n",
		".github/workflows/self-steward.yml":          "jobs:\n  s:\n    uses: meseer/gaffer/.github/workflows/steward.yml@v0\n",
		".github/workflows/self-dependabot-merge.yml": "jobs:\n  d:\n    uses: meseer/gaffer/.github/workflows/dependabot-merge.yml@v0\n",
		".github/dependabot.yml":                      "version: 2\nupdates: []\n",
		"AGENTS.md":                                   "# Agents\n",
		"CLAUDE.md":                                   "@AGENTS.md\n",
	}
	for rel, body := range seed {
		if err := os.WriteFile(filepath.Join(work, rel), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGit(work, "add", ".")
	runGit(work, "commit", "-m", "initial")
	runGit(work, "remote", "add", "origin", bare)
	runGit(work, "push", "-u", "origin", "main")

	hx := &onboardHybridExec{
		hybridGitExec: hybridGitExec{
			ghOut: map[string]string{
				"auth status":                  "Logged in",
				"api repos/meseer/demo/labels": "",
				"api repos/meseer/demo":        `{"id":1,"full_name":"meseer/demo","private":false,"default_branch":"main","owner":{"id":2,"type":"User"}}`,
				"api repos/meseer/demo/actions/runners": `{"runners":[]}`,
				"variable list": `[{"name":"REVIEW_BACKEND","value":"claude"},{"name":"REVIEW_RETRY_RUNNER","value":"\"ubuntu-latest\""},{"name":"STEWARD_BACKEND","value":"claude"}]`,
				"secret list":   `[{"name":"CLAUDE_CODE_OAUTH_TOKEN"},{"name":"DEPENDABOT_APP_ID"},{"name":"DEPENDABOT_APP_PRIVATE_KEY"}]`,
			},
		},
	}
	var out, errBuf bytes.Buffer
	app := &App{Version: "test", HomeDir: t.TempDir(), LaunchDaemonsDir: t.TempDir(), Exec: hx, Out: &out, Err: &errBuf}
	if err := app.Run(context.Background(), []string{"onboard", "--dir", work, "--no-plugins", "--yes"}); err != nil {
		t.Fatalf("onboard adopt failed: %v\nOut:\n%s\nErr:\n%s", err, out.String(), errBuf.String())
	}
	for _, call := range hx.ghCalls {
		if strings.HasPrefix(call, "pr create") {
			t.Fatalf("must not open PR when all gaffer workflows are already adopted; calls=%v", hx.ghCalls)
		}
	}
	if !strings.Contains(out.String(), "Adopted existing gaffer review workflow (.github/workflows/self-review.yml)") ||
		!strings.Contains(out.String(), "no PR needed") {
		t.Errorf("expected adoption + no PR needed:\n%s", out.String())
	}
}

func TestOnboardCustomDependabotWorkflowDiffReplaceAndKeep(t *testing.T) {
	makeRepo := func(t *testing.T) (string, string) {
		t.Helper()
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
		for _, d := range []string{bare, filepath.Join(work, ".github", "workflows")} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		runGit(bare, "init", "--bare", "-b", "main")
		runGit(work, "init", "-b", "main")
		runGit(work, "config", "user.email", "test@example.com")
		runGit(work, "config", "user.name", "Test User")
		files := map[string]string{
			".github/workflows/ci.yml":                    "name: CI\non:\n  pull_request:\n",
			".github/workflows/dependabot-auto-merge.yml": sampleMonarchDependabotWF,
			".github/dependabot.yml":                      "version: 2\nupdates: []\n",
			"AGENTS.md":                                   "# Agents\n",
			"CLAUDE.md":                                   "@AGENTS.md\n",
			// A guard test that names every workflow, as monarch-uploader has.
			"guard.test.js": "expect(files).toContain('.github/workflows/dependabot-auto-merge.yml');\n",
		}
		for rel, body := range files {
			if err := os.WriteFile(filepath.Join(work, rel), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		runGit(work, "add", ".")
		runGit(work, "commit", "-m", "initial")
		runGit(work, "remote", "add", "origin", bare)
		runGit(work, "push", "-u", "origin", "main")
		return bare, work
	}

	// 1. Interactive: press 'c' (compare) then 'r' (replace) -> replaces old workflow via git rm + writes dependabot-merge.yml.
	t.Run("diff_then_replace", func(t *testing.T) {
		bare, work := makeRepo(t)
		hx := &onboardHybridExec{
			hybridGitExec: hybridGitExec{
				ghOut: map[string]string{
					"auth status":                           "Logged in",
					"api repos/meseer/demo/labels":          "",
					"api repos/meseer/demo":                 `{"id":1,"full_name":"meseer/demo","private":false,"default_branch":"main","owner":{"id":2,"type":"User"}}`,
					"api repos/meseer/demo/actions/runners": `{"runners":[]}`,
					"variable list":                         `[{"name":"REVIEW_BACKEND","value":"claude"}]`,
					"secret list":                           `[{"name":"CLAUDE_CODE_OAUTH_TOKEN"},{"name":"DEPENDABOT_APP_ID"},{"name":"DEPENDABOT_APP_PRIVATE_KEY"}]`,
					"pr create":                             "https://github.com/meseer/demo/pull/9\n",
				},
			},
		}
		var out, errBuf bytes.Buffer
		// Answers: c (compare), r (replace).
		app := &App{Version: "test", HomeDir: t.TempDir(), LaunchDaemonsDir: t.TempDir(), Exec: hx, In: strings.NewReader("c\nr\n"), Out: &out, Err: &errBuf}
		if err := app.Run(context.Background(), []string{"onboard", "--dir", work, "--no-plugins"}); err != nil {
			t.Fatalf("diff+replace failed: %v\nOut:\n%s\nErr:\n%s", err, out.String(), errBuf.String())
		}
		treeOut, err := exec.Command("git", "-C", bare, "ls-tree", "-r", "--name-only", "refs/heads/gaffer/enable-review-steward-dependabot").CombinedOutput()
		if err != nil {
			t.Fatalf("expected pushed branch: %v\n%s", err, string(treeOut))
		}
		if strings.Contains(string(treeOut), "dependabot-auto-merge.yml") {
			t.Errorf("replaced workflow should have been removed from PR branch:\n%s", string(treeOut))
		}
		if !strings.Contains(string(treeOut), ".github/workflows/dependabot-merge.yml") {
			t.Errorf("expected dependabot-merge.yml in PR branch:\n%s", string(treeOut))
		}
		depContent, err := exec.Command("git", "-C", bare, "show", "refs/heads/gaffer/enable-review-steward-dependabot:.github/workflows/dependabot-merge.yml").CombinedOutput()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(depContent), "Dependabot Auto-Merge") || !strings.Contains(string(depContent), "[Review, CI]") {
			t.Errorf("dependabot-merge.yml should watch [Review, CI] only:\n%s", string(depContent))
		}
		guard, err := exec.Command("git", "-C", bare, "show", "refs/heads/gaffer/enable-review-steward-dependabot:guard.test.js").CombinedOutput()
		if err != nil {
			t.Fatal(err)
		}
		if want := "expect(files).toContain('.github/workflows/dependabot-merge.yml');\n"; string(guard) != want {
			t.Errorf("the PR should point the guard test at the new workflow, got:\n%s", string(guard))
		}
		if calls := strings.Join(hx.ghCalls, "\n"); !strings.Contains(calls, "### Updated references") || !strings.Contains(calls, "- `guard.test.js`") {
			t.Errorf("the PR description should list the updated reference:\n%s", calls)
		}
	})

	// 2. Interactive: press 'k' (keep) -> keeps existing workflow, skips dependabot-merge.yml and merge App prompt.
	t.Run("keep_existing", func(t *testing.T) {
		bare, work := makeRepo(t)
		hx := &onboardHybridExec{
			hybridGitExec: hybridGitExec{
				ghOut: map[string]string{
					"auth status":                           "Logged in",
					"api repos/meseer/demo/labels":          "",
					"api repos/meseer/demo":                 `{"id":1,"full_name":"meseer/demo","private":false,"default_branch":"main","owner":{"id":2,"type":"User"}}`,
					"api repos/meseer/demo/actions/runners": `{"runners":[]}`,
					"variable list":                         `[{"name":"REVIEW_BACKEND","value":"claude"}]`,
					"secret list":                           `[{"name":"CLAUDE_CODE_OAUTH_TOKEN"}]`,
					"pr create":                             "https://github.com/meseer/demo/pull/10\n",
				},
			},
		}
		var out, errBuf bytes.Buffer
		app := &App{
			Version: "test", HomeDir: t.TempDir(), LaunchDaemonsDir: t.TempDir(), Exec: hx,
			In: strings.NewReader("k\n"), Out: &out, Err: &errBuf,
			CreateAppFunc: func(_ context.Context, _ ghapp.ManifestSpec, _ ghapp.CreateOptions) (ghapp.AppCredentials, error) {
				t.Fatalf("keeping existing Dependabot workflow must NOT launch Dependabot merge App creation")
				return ghapp.AppCredentials{}, nil
			},
		}
		if err := app.Run(context.Background(), []string{"onboard", "--dir", work, "--no-plugins"}); err != nil {
			t.Fatalf("keep existing failed: %v\nOut:\n%s\nErr:\n%s", err, out.String(), errBuf.String())
		}
		treeOut, err := exec.Command("git", "-C", bare, "ls-tree", "-r", "--name-only", "refs/heads/gaffer/enable-review-steward").CombinedOutput()
		if err != nil {
			t.Fatalf("expected pushed branch gaffer/enable-review-steward: %v\n%s", err, string(treeOut))
		}
		if !strings.Contains(string(treeOut), "dependabot-auto-merge.yml") || strings.Contains(string(treeOut), "dependabot-merge.yml") {
			t.Errorf("expected existing dependabot-auto-merge.yml kept and no dependabot-merge.yml:\n%s", string(treeOut))
		}
		if !strings.Contains(out.String(), "required checks") {
			t.Errorf("expected branch-protection tip when keeping --auto workflow:\n%s", out.String())
		}
	})

	// 3. F1: Custom workflow at the EXACT target path (.github/workflows/dependabot-merge.yml)
	// must be replaced with gaffer's workflow (not deleted) in both PR mode and --local mode.
	t.Run("replace_same_filename_dependabot_merge_yml", func(t *testing.T) {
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
		for _, d := range []string{bare, filepath.Join(work, ".github", "workflows")} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		runGit(bare, "init", "--bare", "-b", "main")
		runGit(work, "init", "-b", "main")
		runGit(work, "config", "user.email", "test@example.com")
		runGit(work, "config", "user.name", "Test User")
		for rel, body := range map[string]string{
			".github/workflows/ci.yml":               "name: CI\non:\n  pull_request:\n",
			".github/workflows/dependabot-merge.yml": sampleMonarchDependabotWF,
			".github/dependabot.yml":                 "version: 2\nupdates: []\n",
			"AGENTS.md":                              "# Agents\n",
			"CLAUDE.md":                              "@AGENTS.md\n",
		} {
			if err := os.WriteFile(filepath.Join(work, rel), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		runGit(work, "add", ".")
		runGit(work, "commit", "-m", "initial")
		runGit(work, "remote", "add", "origin", bare)
		runGit(work, "push", "-u", "origin", "main")

		hx := &onboardHybridExec{
			hybridGitExec: hybridGitExec{
				ghOut: map[string]string{
					"auth status":                           "Logged in",
					"api repos/meseer/demo/labels":          "",
					"api repos/meseer/demo":                 `{"id":1,"full_name":"meseer/demo","private":false,"default_branch":"main","owner":{"id":2,"type":"User"}}`,
					"api repos/meseer/demo/actions/runners": `{"runners":[]}`,
					"variable list":                         `[{"name":"REVIEW_BACKEND","value":"claude"}]`,
					"secret list":                           `[{"name":"CLAUDE_CODE_OAUTH_TOKEN"},{"name":"DEPENDABOT_APP_ID"},{"name":"DEPENDABOT_APP_PRIVATE_KEY"}]`,
					"pr create":                             "https://github.com/meseer/demo/pull/11\n",
				},
			},
		}
		var out, errBuf bytes.Buffer
		app := &App{Version: "test", HomeDir: t.TempDir(), LaunchDaemonsDir: t.TempDir(), Exec: hx, In: strings.NewReader("r\n"), Out: &out, Err: &errBuf}
		if err := app.Run(context.Background(), []string{"onboard", "--dir", work, "--no-plugins"}); err != nil {
			t.Fatalf("F1 PR replace failed: %v\nOut:\n%s\nErr:\n%s", err, out.String(), errBuf.String())
		}
		depContent, err := exec.Command("git", "-C", bare, "show", "refs/heads/gaffer/enable-review-steward-dependabot:.github/workflows/dependabot-merge.yml").CombinedOutput()
		if err != nil {
			t.Fatalf("F1: dependabot-merge.yml was deleted instead of replaced in PR branch: %v\n%s", err, string(depContent))
		}
		if !strings.Contains(string(depContent), "meseer/gaffer/.github/workflows/dependabot-merge.yml@v0") {
			t.Fatalf("F1: dependabot-merge.yml does not contain gaffer template:\n%s", string(depContent))
		}

		// Also verify --local mode replaces it in place rather than deleting it.
		out.Reset()
		appLocal := &App{Version: "test", HomeDir: t.TempDir(), LaunchDaemonsDir: t.TempDir(), Exec: hx, In: strings.NewReader("r\n"), Out: &out, Err: &errBuf}
		if err := appLocal.Run(context.Background(), []string{"onboard", "--dir", work, "--local", "--no-plugins"}); err != nil {
			t.Fatalf("F1 --local replace failed: %v\nOut:\n%s", err, out.String())
		}
		localBytes, err := os.ReadFile(filepath.Join(work, ".github", "workflows", "dependabot-merge.yml"))
		if err != nil || !strings.Contains(string(localBytes), "meseer/gaffer/.github/workflows/dependabot-merge.yml@v0") {
			t.Fatalf("F1: --local replace left missing or unreplaced dependabot-merge.yml: %v\n%s", err, string(localBytes))
		}
	})

	// 4. F2: Multi-job CI workflow with embedded auto-merge job is kept intact (never deleted).
	t.Run("multi_job_ci_embedded_automerge_kept_intact", func(t *testing.T) {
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
		for _, d := range []string{bare, filepath.Join(work, ".github", "workflows")} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		runGit(bare, "init", "--bare", "-b", "main")
		runGit(work, "init", "-b", "main")
		runGit(work, "config", "user.email", "test@example.com")
		runGit(work, "config", "user.name", "Test User")
		multiJobCI := "name: CI\non:\n  pull_request:\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - run: npm test\n  automerge:\n    needs: test\n    if: github.actor == 'dependabot[bot]'\n    runs-on: ubuntu-latest\n    steps:\n      - run: gh pr merge --auto --squash\n"
		for rel, body := range map[string]string{
			".github/workflows/ci.yml": multiJobCI,
			".github/dependabot.yml":   "version: 2\nupdates: []\n",
			"AGENTS.md":                "# Agents\n",
			"CLAUDE.md":                "@AGENTS.md\n",
		} {
			if err := os.WriteFile(filepath.Join(work, rel), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		runGit(work, "add", ".")
		runGit(work, "commit", "-m", "initial")
		runGit(work, "remote", "add", "origin", bare)
		runGit(work, "push", "-u", "origin", "main")

		hx := &onboardHybridExec{
			hybridGitExec: hybridGitExec{
				ghOut: map[string]string{
					"auth status":                           "Logged in",
					"api repos/meseer/demo/labels":          "",
					"api repos/meseer/demo":                 `{"id":1,"full_name":"meseer/demo","private":false,"default_branch":"main","owner":{"id":2,"type":"User"}}`,
					"api repos/meseer/demo/actions/runners": `{"runners":[]}`,
					"variable list":                         `[{"name":"REVIEW_BACKEND","value":"claude"}]`,
					"secret list":                           `[{"name":"CLAUDE_CODE_OAUTH_TOKEN"},{"name":"DEPENDABOT_APP_ID"},{"name":"DEPENDABOT_APP_PRIVATE_KEY"}]`,
					"pr create":                             "https://github.com/meseer/demo/pull/12\n",
				},
			},
		}
		var out, errBuf bytes.Buffer
		app := &App{Version: "test", HomeDir: t.TempDir(), LaunchDaemonsDir: t.TempDir(), Exec: hx, In: strings.NewReader("y\n"), Out: &out, Err: &errBuf}
		if err := app.Run(context.Background(), []string{"onboard", "--dir", work, "--no-plugins"}); err != nil {
			t.Fatalf("F2 onboard failed: %v\nOut:\n%s", err, out.String())
		}
		treeOut, err := exec.Command("git", "-C", bare, "ls-tree", "-r", "--name-only", "refs/heads/gaffer/enable-review-steward-dependabot").CombinedOutput()
		if err != nil {
			t.Fatalf("expected pushed branch: %v\n%s", err, string(treeOut))
		}
		if !strings.Contains(string(treeOut), ".github/workflows/ci.yml") {
			t.Fatalf("F2: multi-job ci.yml must never be deleted:\n%s", string(treeOut))
		}
		if !strings.Contains(out.String(), "automerge") {
			t.Errorf("F2: expected notice naming the embedded automerge job:\n%s", out.String())
		}
	})

	// 5. F6: onboard --skip-workflows still offers the merge App when repo already uses gaffer dependabot-merge.
	t.Run("skip_workflows_still_offers_merge_app_for_adopted_repo", func(t *testing.T) {
		dir := t.TempDir()
		wfDir := filepath.Join(dir, ".github", "workflows")
		if err := os.MkdirAll(wfDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wfDir, "dependabot-merge.yml"),
			[]byte("jobs:\n  merge:\n    uses: meseer/gaffer/.github/workflows/dependabot-merge.yml@v0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		fx := &authStubExec{
			lookups: map[string]error{"claude": os.ErrNotExist},
			outputs: map[string]string{
				"git -C " + dir + " remote get-url origin":                         "https://github.com/meseer/demo.git\n",
				"gh auth status":                                                   "Logged in\n",
				"id ci":                                                            "uid=502(ci)\n",
				"df -h /":                                                          "Filesystem Size Used Avail\n/dev/disk3 500Gi 200Gi 300Gi\n",
				"gh api repos/meseer/demo":                                         `{"id":1,"full_name":"meseer/demo","private":false,"default_branch":"main","owner":{"id":2,"type":"User"}}`,
				"gh api repos/meseer/demo/actions/runners":                         `{"runners":[]}`,
				"gh variable list --repo meseer/demo --json name,value":            `[{"name":"REVIEW_BACKEND","value":"claude"}]`,
				"gh secret list --repo meseer/demo --json name":                    `[{"name":"CLAUDE_CODE_OAUTH_TOKEN"}]`,
				"gh secret list --app dependabot --repo meseer/demo --json name":   `[{"name":"CLAUDE_CODE_OAUTH_TOKEN"}]`,
			},
		}
		var out, errBuf bytes.Buffer
		app := &App{Version: "test", HomeDir: t.TempDir(), LaunchDaemonsDir: t.TempDir(), Exec: fx, Out: &out, Err: &errBuf}
		if err := app.Run(context.Background(), []string{"onboard", "--dir", dir, "--skip-workflows", "--no-plugins", "--yes"}); err != nil {
			t.Fatalf("F6 onboard --skip-workflows failed: %v\nOut:\n%s", err, out.String())
		}
		if !strings.Contains(out.String(), "gaffer auth dependabot meseer/demo") {
			t.Errorf("F6: expected dependabot merge App reminder under --skip-workflows:\n%s", out.String())
		}
	})
}
