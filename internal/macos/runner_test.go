package macos

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/meseer/gaffer/internal/executil"
	"github.com/meseer/gaffer/internal/gh"
)

type fakeExec struct {
	outputs map[string]string
	errs    map[string]error
	runs    []string
	runDirs map[string]string
	stdins  map[string]string
	// dynamicOutput overrides static outputs when set.
	dynamicOutput func(k string) (string, error, bool)
}

func keyOf(name string, args ...string) string {
	return strings.TrimSpace(name + " " + strings.Join(args, " "))
}

func (f *fakeExec) LookPath(file string) (string, error) {
	return "/usr/bin/" + file, nil
}

func (f *fakeExec) Output(_ context.Context, name string, args ...string) (string, error) {
	k := keyOf(name, args...)
	f.runs = append(f.runs, k)
	if f.dynamicOutput != nil {
		if out, err, ok := f.dynamicOutput(k); ok {
			return out, err
		}
	}
	if err, ok := f.errs[k]; ok {
		return "", err
	}
	if out, ok := f.outputs[k]; ok {
		return out, nil
	}
	for prefix, out := range f.outputs {
		if strings.HasPrefix(k, prefix) {
			return out, nil
		}
	}
	return "", fmt.Errorf("unexpected Output call: %s", k)
}

func (f *fakeExec) Run(_ context.Context, opts executil.RunOptions, name string, args ...string) error {
	k := keyOf(name, args...)
	f.runs = append(f.runs, k)
	if f.runDirs == nil {
		f.runDirs = map[string]string{}
	}
	f.runDirs[k] = opts.Dir
	if opts.Stdin != nil {
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(opts.Stdin)
		if f.stdins == nil {
			f.stdins = map[string]string{}
		}
		f.stdins[k] = buf.String()
	}
	if err, ok := f.errs[k]; ok {
		return err
	}
	return nil
}

func TestAddRefusesPublicRepoWithoutFlag(t *testing.T) {
	fx := &fakeExec{
		outputs: map[string]string{
			"gh api repos/meseer/monarch-uploader": `{"full_name":"meseer/monarch-uploader","private":false,"default_branch":"main"}`,
		},
	}
	mgr := Manager{Exec: fx, GH: gh.Client{Exec: fx}, Arch: "arm64"}
	err := mgr.Add(context.Background(), AddOptions{
		Repo: "meseer/monarch-uploader",
		Out:  &bytes.Buffer{},
	})
	if err == nil || !strings.Contains(err.Error(), "--allow-public") {
		t.Fatalf("expected --allow-public refusal error, got: %v", err)
	}
}

func TestAddCommandOrderingAndSHA256(t *testing.T) {
	tarContent := []byte("fake-tarball-payload")
	sum := sha256.Sum256(tarContent)
	sumHex := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(tarContent)
	}))
	defer srv.Close()

	releaseJSON := fmt.Sprintf(`{
		"tag_name": "v2.323.0",
		"body": "",
		"assets": [{
			"name": "actions-runner-osx-arm64-2.323.0.tar.gz",
			"browser_download_url": %q,
			"digest": "sha256:%s"
		}]
	}`, srv.URL+"/runner.tar.gz", sumHex)

	cachedPath := "/Users/ci/.cache/actions-runner/actions-runner-osx-arm64-2.323.0.tar.gz"
	fx := &fakeExec{
		outputs: map[string]string{
			"gh api repos/meseer/fistful-api": `{"full_name":"meseer/fistful-api","private":true,"default_branch":"main"}`,
			"id ci":                           "uid=502(ci)",
			"gh api repos/actions/runner/releases/latest":                                                  releaseJSON,
			"gh api --method POST repos/meseer/fistful-api/actions/runners/registration-token --jq .token": "REG_TOK_123\n",
			"gh api repos/meseer/fistful-api/actions/runners":                                              `{"runners":[{"id":1,"name":"fistful-api-ci","status":"online"}]}`,
		},
		errs: map[string]error{
			"sudo -u ci test -f /Users/ci/runners/fistful-api/.runner": fmt.Errorf("not configured"),
			"sudo -u ci test -f " + cachedPath:                         fmt.Errorf("not cached"),
			"launchctl print system/gaffer.runner.fistful-api":         fmt.Errorf("not loaded"),
			"launchctl print system/gaffer.prune":                      fmt.Errorf("not loaded"),
		},
	}

	daemonsDir := t.TempDir()
	mgr := Manager{Exec: fx, GH: gh.Client{Exec: fx}, LaunchDaemonsDir: daemonsDir, Arch: "arm64"}
	var out bytes.Buffer
	if err := mgr.Add(context.Background(), AddOptions{
		Repo:          "meseer/fistful-api",
		Out:           &out,
		HTTPClient:    srv.Client(),
		OnlineTimeout: 2 * time.Second,
		PollInterval:  10 * time.Millisecond,
	}); err != nil {
		t.Fatalf("Add failed: %v\nOutput:\n%s", err, out.String())
	}

	// Verify F3 + F4 ordering: config.sh < copy .path < copy runsvc.sh < bootstrap < runners poll < set REVIEW_RUNNER.
	idxConfig, idxCopyPath, idxCopyRunsvc, idxBootstrap, idxPoll, idxVar := -1, -1, -1, -1, -1, -1
	for i, cmd := range fx.runs {
		switch {
		case strings.Contains(cmd, "./config.sh"):
			idxConfig = i
		case strings.Contains(cmd, "cp /Users/ci/actions-runner/.path /Users/ci/runners/fistful-api/.path"):
			idxCopyPath = i
		case strings.Contains(cmd, "cp /Users/ci/runners/fistful-api/bin/runsvc.sh /Users/ci/runners/fistful-api/runsvc.sh"):
			idxCopyRunsvc = i
		case strings.Contains(cmd, "launchctl bootstrap system "+filepath.Join(daemonsDir, "gaffer.runner.fistful-api.plist")):
			idxBootstrap = i
		case cmd == "gh api repos/meseer/fistful-api/actions/runners":
			idxPoll = i
		case strings.Contains(cmd, "gh variable set REVIEW_RUNNER"):
			idxVar = i
		}
	}
	if idxConfig < 0 || idxCopyPath < 0 || idxCopyRunsvc < 0 || idxBootstrap < 0 || idxPoll < 0 || idxVar < 0 {
		t.Fatalf("missing expected command(s): config=%d path=%d runsvc=%d bootstrap=%d poll=%d var=%d\nruns:\n%s",
			idxConfig, idxCopyPath, idxCopyRunsvc, idxBootstrap, idxPoll, idxVar, strings.Join(fx.runs, "\n"))
	}
	if !(idxConfig < idxCopyPath && idxCopyPath < idxCopyRunsvc && idxCopyRunsvc < idxBootstrap && idxBootstrap < idxPoll && idxPoll < idxVar) {
		t.Fatalf("wrong step order: config=%d path=%d runsvc=%d bootstrap=%d poll=%d var=%d",
			idxConfig, idxCopyPath, idxCopyRunsvc, idxBootstrap, idxPoll, idxVar)
	}
	// Verify every sudo invocation runs from Dir="/" and sudo -v is the first sudo command.
	firstSudo := ""
	for _, cmd := range fx.runs {
		if strings.HasPrefix(cmd, "sudo ") {
			if firstSudo == "" {
				firstSudo = cmd
			}
			if got := fx.runDirs[cmd]; got != "/" {
				t.Errorf("sudo command %q ran with Dir=%q, want \"/\"", cmd, got)
			}
		}
	}
	if firstSudo != "sudo -v" {
		t.Errorf("expected first sudo command to be \"sudo -v\", got %q", firstSudo)
	}
	if !strings.Contains(out.String(), "sudo is required to install and start the headless LaunchDaemon runner") {
		t.Errorf("expected upfront sudo explanation in output:\n%s", out.String())
	}
	// Verify daily disk prune LaunchDaemon was auto-installed too.
	pruneBootstrapped := false
	for _, cmd := range fx.runs {
		if strings.Contains(cmd, "launchctl bootstrap system "+filepath.Join(daemonsDir, "gaffer.prune.plist")) {
			pruneBootstrapped = true
		}
	}
	if !pruneBootstrapped {
		t.Errorf("expected daily disk prune LaunchDaemon to be auto-installed during Add; runs:\n%s", strings.Join(fx.runs, "\n"))
	}
}

func TestAddCustomCIUserUsesDynamicHomeForSourceRunnerAndFallbackPath(t *testing.T) {
	releaseJSON := `{"tag_name":"v2.323.0","assets":[{"name":"actions-runner-osx-arm64-2.323.0.tar.gz","browser_download_url":"https://example.test/r.tar.gz","digest":"sha256:` + strings.Repeat("a", 64) + `"}]}`
	fx := &fakeExec{
		outputs: map[string]string{
			"gh api repos/meseer/fistful-api":                 `{"full_name":"meseer/fistful-api","private":true,"default_branch":"main"}`,
			"id runnerbot":                                    "uid=505(runnerbot)",
			"dscl . -read /Users/runnerbot NFSHomeDirectory":  "NFSHomeDirectory: /Users/runnerbot\n",
			"gh api repos/actions/runner/releases/latest":     releaseJSON,
			"gh api repos/meseer/fistful-api/actions/runners": `{"runners":[{"id":1,"name":"fistful-api-ci","status":"online"}]}`,
		},
		errs: map[string]error{
			"sudo -u runnerbot test -f /Users/runnerbot/actions-runner/.path": fmt.Errorf("missing"),
			"sudo -u runnerbot test -f /Users/runnerbot/actions-runner/.env":  fmt.Errorf("missing"),
			"launchctl print system/gaffer.runner.fistful-api":                fmt.Errorf("not loaded"),
			"launchctl print system/gaffer.prune":                             fmt.Errorf("not loaded"),
		},
	}
	mgr := Manager{Exec: fx, GH: gh.Client{Exec: fx}, LaunchDaemonsDir: t.TempDir(), Arch: "arm64"}
	if err := mgr.Add(context.Background(), AddOptions{
		Repo:            "meseer/fistful-api",
		CIUser:          "runnerbot",
		NoPruneSchedule: true,
		Out:             &bytes.Buffer{},
		OnlineTimeout:   time.Second,
		PollInterval:    10 * time.Millisecond,
	}); err != nil {
		t.Fatalf("Add with custom ci-user failed: %v", err)
	}
	for _, cmd := range fx.runs {
		if strings.Contains(cmd, "gaffer.prune") {
			t.Fatalf("NoPruneSchedule=true should skip installing gaffer.prune: %s", cmd)
		}
	}
	teeKey := "sudo -u runnerbot tee /Users/runnerbot/runners/fistful-api/.path"
	gotPath, ok := fx.stdins[teeKey]
	if !ok {
		t.Fatalf("expected fallback .path write (%s); runs:\n%s", teeKey, strings.Join(fx.runs, "\n"))
	}
	if !strings.Contains(gotPath, "/Users/runnerbot/.local/bin") || strings.Contains(gotPath, "/Users/ci/") {
		t.Errorf("fallback .path should use custom user's home, got %q", gotPath)
	}
}

func TestAddResolvesRelativeSourceRunnerToAbsPath(t *testing.T) {
	releaseJSON := `{"tag_name":"v2.323.0","assets":[{"name":"actions-runner-osx-arm64-2.323.0.tar.gz","browser_download_url":"https://example.test/r.tar.gz","digest":"sha256:` + strings.Repeat("a", 64) + `"}]}`
	relDir := "./custom-runner"
	wantAbs, err := filepath.Abs(relDir)
	if err != nil {
		t.Fatal(err)
	}
	fx := &fakeExec{
		outputs: map[string]string{
			"gh api repos/meseer/fistful-api": `{"full_name":"meseer/fistful-api","private":true,"default_branch":"main"}`,
			"id ci":                           "uid=502(ci)",
			"gh api repos/actions/runner/releases/latest":     releaseJSON,
			"gh api repos/meseer/fistful-api/actions/runners": `{"runners":[{"id":1,"name":"fistful-api-ci","status":"online"}]}`,
		},
		errs: map[string]error{
			"launchctl print system/gaffer.runner.fistful-api": fmt.Errorf("not loaded"),
			"launchctl print system/gaffer.prune":              fmt.Errorf("not loaded"),
		},
	}
	mgr := Manager{Exec: fx, GH: gh.Client{Exec: fx}, LaunchDaemonsDir: t.TempDir(), Arch: "arm64"}
	if err := mgr.Add(context.Background(), AddOptions{
		Repo:            "meseer/fistful-api",
		SourceRunnerDir: relDir,
		NoPruneSchedule: true,
		Out:             &bytes.Buffer{},
		OnlineTimeout:   time.Second,
		PollInterval:    10 * time.Millisecond,
	}); err != nil {
		t.Fatalf("Add with relative SourceRunnerDir failed: %v", err)
	}
	wantCmd := "sudo -u ci cp " + filepath.Join(wantAbs, ".path") + " /Users/ci/runners/fistful-api/.path"
	found := false
	for _, cmd := range fx.runs {
		if cmd == wantCmd {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected absolute source-runner copy %q; runs:\n%s", wantCmd, strings.Join(fx.runs, "\n"))
	}
}

func TestAddFailsWithoutSettingReviewRunnerWhenNeverOnline(t *testing.T) {
	releaseJSON := `{"tag_name":"v2.323.0","assets":[{"name":"actions-runner-osx-arm64-2.323.0.tar.gz","browser_download_url":"https://example.test/r.tar.gz","digest":"sha256:` + strings.Repeat("a", 64) + `"}]}`
	fx := &fakeExec{
		outputs: map[string]string{
			"gh api repos/meseer/fistful-api": `{"full_name":"meseer/fistful-api","private":true,"default_branch":"main"}`,
			"id ci":                           "uid=502(ci)",
			"gh api repos/actions/runner/releases/latest":     releaseJSON,
			"gh api repos/meseer/fistful-api/actions/runners": `{"runners":[{"id":1,"name":"fistful-api-ci","status":"offline"}]}`,
		},
		errs: map[string]error{
			"launchctl print system/gaffer.runner.fistful-api": fmt.Errorf("not loaded"),
			"launchctl print system/gaffer.prune":              fmt.Errorf("not loaded"),
		},
	}
	mgr := Manager{Exec: fx, GH: gh.Client{Exec: fx}, LaunchDaemonsDir: t.TempDir(), Arch: "arm64"}
	err := mgr.Add(context.Background(), AddOptions{
		Repo:            "meseer/fistful-api",
		NoPruneSchedule: true,
		Out:             &bytes.Buffer{},
		OnlineTimeout:   30 * time.Millisecond,
		PollInterval:    10 * time.Millisecond,
	})
	if err == nil || !strings.Contains(err.Error(), "stdout.log") || !strings.Contains(err.Error(), "stderr.log") {
		t.Fatalf("expected timeout error mentioning log files, got: %v", err)
	}
	for _, cmd := range fx.runs {
		if strings.Contains(cmd, "gh variable set REVIEW_RUNNER") {
			t.Fatalf("REVIEW_RUNNER must not be set when runner never comes online")
		}
		if strings.Contains(cmd, "./config.sh") {
			t.Fatalf("F5: existing .runner should skip unpack and config.sh")
		}
	}
}

func TestRemoveRejectsTraversalAndMismatchedRepoWithoutSudo(t *testing.T) {
	dir := t.TempDir()
	plist := "<!-- gaffer-repo: meseer/fistful-api -->\n"
	if err := os.WriteFile(filepath.Join(dir, "gaffer.runner.fistful-api.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, bad := range []string{"meseer/..", "meseer/.", "../fistful-api", "typo-owner/fistful-api", "meseer/nonexistent"} {
		fx := &fakeExec{}
		mgr := Manager{Exec: fx, GH: gh.Client{Exec: fx}, LaunchDaemonsDir: dir, Arch: "arm64"}
		err := mgr.Remove(context.Background(), RemoveOptions{Repo: bad, Out: &bytes.Buffer{}})
		if err == nil {
			t.Fatalf("expected error removing %q, got nil", bad)
		}
		for _, cmd := range fx.runs {
			if strings.HasPrefix(cmd, "sudo ") {
				t.Fatalf("Remove(%q) must not run sudo before validation: %s", bad, cmd)
			}
		}
	}
}

func TestRemoveDeletesMatchingReviewRunnerAndSurfacesErrors(t *testing.T) {
	dir := t.TempDir()
	plist := "<!-- gaffer-repo: meseer/fistful-api -->\n"
	if err := os.WriteFile(filepath.Join(dir, "gaffer.runner.fistful-api.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}

	printCalls := 0
	fx := &fakeExec{
		outputs: map[string]string{
			"gh api --method POST repos/meseer/fistful-api/actions/runners/remove-token --jq .token": "RM_TOK\n",
			"gh variable list --repo meseer/fistful-api --json name,value":                           `[{"name":"REVIEW_RUNNER","value":"[\"self-hosted\",\"macOS\",\"ARM64\",\"fistful-api-ci\"]"}]`,
		},
		dynamicOutput: func(k string) (string, error, bool) {
			if k == "launchctl print system/gaffer.runner.fistful-api" {
				printCalls++
				if printCalls == 1 {
					return "state = running", nil, true
				}
				return "", fmt.Errorf("not loaded"), true
			}
			return "", nil, false
		},
	}
	mgr := Manager{Exec: fx, GH: gh.Client{Exec: fx}, LaunchDaemonsDir: dir, Arch: "arm64"}
	if err := mgr.Remove(context.Background(), RemoveOptions{Repo: "meseer/fistful-api", Out: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Remove failed: %v", err)
	}
	deletedVar := false
	idxRmDir, idxRmPlist := -1, -1
	for i, cmd := range fx.runs {
		if cmd == "gh variable delete REVIEW_RUNNER --repo meseer/fistful-api" {
			deletedVar = true
		}
		if cmd == "sudo rm -rf /Users/ci/runners/fistful-api" {
			idxRmDir = i
		}
		if cmd == "sudo rm -f "+filepath.Join(dir, "gaffer.runner.fistful-api.plist") {
			idxRmPlist = i
		}
	}
	if !deletedVar {
		t.Fatalf("expected REVIEW_RUNNER to be deleted; runs:\n%s", strings.Join(fx.runs, "\n"))
	}
	if idxRmDir < 0 || idxRmPlist < 0 || idxRmPlist <= idxRmDir {
		t.Fatalf("F6: plist must be deleted LAST (after runner dir): rmDir=%d rmPlist=%d", idxRmDir, idxRmPlist)
	}
}

func TestRemoveRetryAfterFailedRemoveTokenSucceeds(t *testing.T) {
	dir := t.TempDir()
	plistPath := filepath.Join(dir, "gaffer.runner.fistful-api.plist")
	if err := os.WriteFile(plistPath, []byte("<!-- gaffer-repo: meseer/fistful-api -->\n<!-- gaffer-runner: custom-ci -->\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tokenCalls := 0
	fx := &fakeExec{
		outputs: map[string]string{
			"gh variable list --repo meseer/fistful-api --json name,value": `[{"name":"REVIEW_RUNNER","value":"[\"self-hosted\",\"macOS\",\"ARM64\",\"custom-ci\"]"}]`,
		},
		errs: map[string]error{
			"launchctl print system/gaffer.runner.fistful-api": fmt.Errorf("not loaded"),
		},
		dynamicOutput: func(k string) (string, error, bool) {
			if k == "gh api --method POST repos/meseer/fistful-api/actions/runners/remove-token --jq .token" {
				tokenCalls++
				if tokenCalls == 1 {
					return "", fmt.Errorf("transient API error"), true
				}
				return "RM_TOK_2\n", nil, true
			}
			return "", nil, false
		},
	}

	mgr := Manager{Exec: fx, GH: gh.Client{Exec: fx}, LaunchDaemonsDir: dir, Arch: "arm64"}
	if err := mgr.Remove(context.Background(), RemoveOptions{Repo: "meseer/fistful-api", Out: &bytes.Buffer{}}); err == nil {
		t.Fatalf("expected first Remove to fail on RemoveToken error")
	}
	// Plist must still exist on disk so a second Remove attempt works!
	if _, err := os.Stat(plistPath); err != nil {
		t.Fatalf("F6: plist was deleted before failure completed: %v", err)
	}
	if err := mgr.Remove(context.Background(), RemoveOptions{Repo: "meseer/fistful-api", Out: &bytes.Buffer{}}); err != nil {
		t.Fatalf("F6: second Remove attempt should succeed, got: %v", err)
	}
	deletedVar := false
	for _, cmd := range fx.runs {
		if cmd == "gh variable delete REVIEW_RUNNER --repo meseer/fistful-api" {
			deletedVar = true
		}
	}
	if !deletedVar {
		t.Fatalf("expected REVIEW_RUNNER (for custom-ci) to be deleted on retry")
	}
}

func TestPruneGuardsActiveJobsAndNeverTouchesWorkTemp(t *testing.T) {
	fx := &fakeExec{}
	mgr := Manager{Exec: fx, GH: gh.Client{Exec: fx}, Arch: "arm64"}
	if err := mgr.Prune(context.Background(), PruneOptions{Days: 7, Out: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Prune failed: %v", err)
	}
	var script string
	for k, v := range fx.stdins {
		if strings.Contains(k, "/bin/bash -s") {
			script = v
			break
		}
	}
	if script == "" {
		t.Fatalf("expected prune script piped on stdin; runs:\n%s", strings.Join(fx.runs, "\n"))
	}
	if strings.Contains(script, "_temp") {
		t.Fatalf("Prune must never delete _work/_temp:\n%s", script)
	}
	for _, want := range []string{"pgrep -qx Runner.Worker", "settled", "_diag", ".bun/install/cache", ".npm/_npx"} {
		if !strings.Contains(script, want) {
			t.Errorf("prune script missing %q", want)
		}
	}
}

func TestListIgnoresPrunePlist(t *testing.T) {
	dir := t.TempDir()
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!-- gaffer-repo: meseer/fistful-api -->
<plist version="1.0"><dict>
  <key>WorkingDirectory</key><string>/Users/ci/runners/fistful-api</string>
</dict></plist>`
	if err := os.WriteFile(filepath.Join(dir, "gaffer.runner.fistful-api.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gaffer.prune.plist"), []byte("<plist/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	fx := &fakeExec{
		outputs: map[string]string{
			"launchctl print system/gaffer.runner.fistful-api": "state = running",
			"gh api repos/meseer/fistful-api/actions/runners":  `{"runners":[{"id":7,"name":"fistful-api-ci","status":"online","busy":false}]}`,
		},
	}
	mgr := Manager{Exec: fx, GH: gh.Client{Exec: fx}, LaunchDaemonsDir: dir, Arch: "arm64"}
	items, err := mgr.List(context.Background())
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(items) != 1 || items[0].Label != "gaffer.runner.fistful-api" {
		t.Fatalf("expected List to return only repo runner (ignoring gaffer.prune.plist), got: %+v", items)
	}
}

func TestListReadsPlistWithoutSudo(t *testing.T) {
	dir := t.TempDir()
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!-- gaffer-repo: meseer/fistful-api -->
<plist version="1.0"><dict>
  <key>WorkingDirectory</key><string>/Users/ci/runners/fistful-api</string>
</dict></plist>`
	if err := os.WriteFile(filepath.Join(dir, "gaffer.runner.fistful-api.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	fx := &fakeExec{
		outputs: map[string]string{
			"launchctl print system/gaffer.runner.fistful-api": "state = running",
			"gh api repos/meseer/fistful-api/actions/runners":  `{"runners":[{"id":7,"name":"fistful-api-ci","status":"online","busy":false}]}`,
		},
	}
	mgr := Manager{Exec: fx, GH: gh.Client{Exec: fx}, LaunchDaemonsDir: dir, Arch: "arm64"}
	items, err := mgr.List(context.Background())
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(items) != 1 || items[0].Repo != "meseer/fistful-api" || !items[0].DaemonUp || items[0].GitHub == nil || items[0].GitHub.Status != "online" {
		t.Fatalf("unexpected List result: %+v", items)
	}
}

type fakeExitErr int

func (e fakeExitErr) Error() string { return fmt.Sprintf("exit status %d", int(e)) }
func (e fakeExitErr) ExitCode() int { return int(e) }

func TestPruneReportsSkippedWhenJobRunning(t *testing.T) {
	fx := &fakeExec{
		errs: map[string]error{
			"sudo -u ci env HOME=/Users/ci CI_HOME=/Users/ci /bin/bash -s": fakeExitErr(PruneSkippedExitCode),
		},
	}
	mgr := Manager{Exec: fx, GH: gh.Client{Exec: fx}, Arch: "arm64"}
	var out bytes.Buffer
	if err := mgr.Prune(context.Background(), PruneOptions{Out: &out}); err != nil {
		t.Fatalf("Prune skipped returned error: %v", err)
	}
	if strings.Contains(out.String(), "Pruned runner caches") {
		t.Fatalf("F2: skipped prune must not report success:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "Prune skipped") {
		t.Fatalf("F2: expected skipped notice, got:\n%s", out.String())
	}
}

func TestAddPublicRepoRefusesWeakForkApprovalPolicy(t *testing.T) {
	fx := &fakeExec{
		outputs: map[string]string{
			"gh api repos/meseer/gaffer": `{"full_name":"meseer/gaffer","private":false,"default_branch":"main"}`,
			"gh api repos/meseer/gaffer/actions/permissions/fork-pr-contributor-approval --jq .approval_policy": "first_time_contributors\n",
		},
	}
	mgr := Manager{Exec: fx, GH: gh.Client{Exec: fx}, Arch: "arm64"}
	err := mgr.Add(context.Background(), AddOptions{
		Repo:        "meseer/gaffer",
		AllowPublic: true,
		Out:         &bytes.Buffer{},
	})
	if err == nil || !strings.Contains(err.Error(), "all_external_contributors") {
		t.Fatalf("F3: expected refusal on weak fork approval policy, got: %v", err)
	}
}

func TestAddPublicRepoSetsModelRunnerVarsNotReviewRunner(t *testing.T) {
	releaseJSON := `{"tag_name":"v2.323.0","assets":[{"name":"actions-runner-osx-arm64-2.323.0.tar.gz","browser_download_url":"https://example.test/r.tar.gz","digest":"sha256:` + strings.Repeat("a", 64) + `"}]}`
	fx := &fakeExec{
		outputs: map[string]string{
			"gh api repos/meseer/gaffer": `{"full_name":"meseer/gaffer","private":false,"default_branch":"main"}`,
			"gh api repos/meseer/gaffer/actions/permissions/fork-pr-contributor-approval --jq .approval_policy": "all_external_contributors\n",
			"id ci": "uid=502(ci)",
			"gh api repos/actions/runner/releases/latest": releaseJSON,
			"gh api repos/meseer/gaffer/actions/runners":  `{"runners":[{"id":1,"name":"gaffer-ci","status":"online"}]}`,
		},
		errs: map[string]error{
			"launchctl print system/gaffer.runner.gaffer": fmt.Errorf("not loaded"),
			"launchctl print system/gaffer.prune":         fmt.Errorf("not loaded"),
		},
	}
	daemonsDir := t.TempDir()
	hookPath := filepath.Join(t.TempDir(), "gaffer-reject-forks.sh")
	mgr := Manager{
		Exec:                  fx,
		GH:                    gh.Client{Exec: fx},
		LaunchDaemonsDir:      daemonsDir,
		RejectForksScriptPath: hookPath,
		Arch:                  "arm64",
	}
	if err := mgr.Add(context.Background(), AddOptions{
		Repo:            "meseer/gaffer",
		AllowPublic:     true,
		NoPruneSchedule: true,
		Out:             &bytes.Buffer{},
		OnlineTimeout:   time.Second,
		PollInterval:    10 * time.Millisecond,
	}); err != nil {
		t.Fatalf("Add public repo failed: %v", err)
	}
	var setReview, setAgy, setClaude, installedHook bool
	for _, cmd := range fx.runs {
		switch {
		case strings.Contains(cmd, "gh variable set REVIEW_RUNNER"):
			setReview = true
		case strings.Contains(cmd, "gh variable set ANTIGRAVITY_RUNNER"):
			setAgy = true
		case strings.Contains(cmd, "gh variable set CLAUDE_RUNNER"):
			setClaude = true
		case strings.Contains(cmd, "install -o root -g wheel -m 0755") && strings.Contains(cmd, hookPath):
			installedHook = true
		}
	}
	if setReview {
		t.Errorf("public repo Add should NOT set REVIEW_RUNNER (Prepare/Verdict stay on ubuntu-latest)")
	}
	if !setAgy || !setClaude {
		t.Errorf("public repo Add should set ANTIGRAVITY_RUNNER (%v) and CLAUDE_RUNNER (%v); runs:\n%s",
			setAgy, setClaude, strings.Join(fx.runs, "\n"))
	}
	if !installedHook {
		t.Errorf("F3: public repo Add should install root-owned fork-rejection hook %s; runs:\n%s",
			hookPath, strings.Join(fx.runs, "\n"))
	}

	// Verify Remove cleans up ANTIGRAVITY_RUNNER and CLAUDE_RUNNER too.
	plist := "<!-- gaffer-repo: meseer/gaffer -->\n<!-- gaffer-runner: gaffer-ci -->\n"
	if err := os.WriteFile(filepath.Join(daemonsDir, "gaffer.runner.gaffer.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	fxRem := &fakeExec{
		outputs: map[string]string{
			"gh variable list --repo meseer/gaffer --json name,value": `[{"name":"ANTIGRAVITY_RUNNER","value":"[\"self-hosted\",\"macOS\",\"ARM64\",\"gaffer-ci\"]"},{"name":"CLAUDE_RUNNER","value":"[\"self-hosted\",\"macOS\",\"ARM64\",\"gaffer-ci\"]"}]`,
		},
		errs: map[string]error{
			"launchctl print system/gaffer.runner.gaffer":         fmt.Errorf("not loaded"),
			"sudo -u ci test -f /Users/ci/runners/gaffer/.runner": fmt.Errorf("missing"),
		},
	}
	mgrRem := Manager{Exec: fxRem, GH: gh.Client{Exec: fxRem}, LaunchDaemonsDir: daemonsDir, Arch: "arm64"}
	if err := mgrRem.Remove(context.Background(), RemoveOptions{Repo: "meseer/gaffer", Out: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Remove public repo failed: %v", err)
	}
	var delAgy, delClaude bool
	for _, cmd := range fxRem.runs {
		if strings.Contains(cmd, "gh variable delete ANTIGRAVITY_RUNNER") {
			delAgy = true
		}
		if strings.Contains(cmd, "gh variable delete CLAUDE_RUNNER") {
			delClaude = true
		}
	}
	if !delAgy || !delClaude {
		t.Errorf("Remove should delete ANTIGRAVITY_RUNNER (%v) and CLAUDE_RUNNER (%v); runs:\n%s",
			delAgy, delClaude, strings.Join(fxRem.runs, "\n"))
	}
}

func TestAddUpdatesStalePruneScriptAndWarnsOnPruneFailure(t *testing.T) {
	releaseJSON := `{"tag_name":"v2.323.0","assets":[{"name":"actions-runner-osx-arm64-2.323.0.tar.gz","browser_download_url":"https://example.test/r.tar.gz","digest":"sha256:` + strings.Repeat("a", 64) + `"}]}`
	daemonsDir := t.TempDir()
	pruneScript := filepath.Join(t.TempDir(), "gaffer-ci-prune.sh")
	// Pretend gaffer.prune.plist exists and is loaded, but the script on disk is stale.
	if err := os.WriteFile(filepath.Join(daemonsDir, "gaffer.prune.plist"), []byte("<plist/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pruneScript, []byte("#!/bin/bash\n# old version\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	fx := &fakeExec{
		outputs: map[string]string{
			"gh api repos/meseer/fistful-api": `{"full_name":"meseer/fistful-api","private":true,"default_branch":"main"}`,
			"id ci":                           "uid=502(ci)",
			"gh api repos/actions/runner/releases/latest":     releaseJSON,
			"gh api repos/meseer/fistful-api/actions/runners": `{"runners":[{"id":1,"name":"fistful-api-ci","status":"online"}]}`,
			"launchctl print system/gaffer.prune":             "state = running",
		},
		errs: map[string]error{
			"launchctl print system/gaffer.runner.fistful-api":                                   fmt.Errorf("not loaded"),
			"sudo launchctl bootstrap system " + filepath.Join(daemonsDir, "gaffer.prune.plist"): fmt.Errorf("bootstrap failed"),
		},
	}
	mgr := Manager{
		Exec:             fx,
		GH:               gh.Client{Exec: fx},
		LaunchDaemonsDir: daemonsDir,
		PruneScriptPath:  pruneScript,
		Arch:             "arm64",
	}
	var out bytes.Buffer
	if err := mgr.Add(context.Background(), AddOptions{
		Repo:          "meseer/fistful-api",
		Out:           &out,
		OnlineTimeout: time.Second,
		PollInterval:  10 * time.Millisecond,
	}); err != nil {
		t.Fatalf("S3: Add should warn and succeed when prune install fails after runner starts, got: %v", err)
	}
	if !strings.Contains(out.String(), "Daily disk prune daemon skipped") {
		t.Errorf("S2/S3: expected stale prune script update attempt and warning, got:\n%s", out.String())
	}
	setReview := false
	for _, cmd := range fx.runs {
		if strings.Contains(cmd, "gh variable set REVIEW_RUNNER") {
			setReview = true
		}
	}
	if !setReview {
		t.Errorf("S3: REVIEW_RUNNER should still be set after prune warning")
	}
}

func TestSelectRunnerAssetBodyFallback(t *testing.T) {
	sha := strings.Repeat("a", 64)
	rel := gh.Release{
		TagName: "v2.323.0",
		Body:    fmt.Sprintf("<!-- BEGIN SHA osx-arm64 -->%s<!-- END SHA osx-arm64 --> actions-runner-osx-arm64-2.323.0.tar.gz", sha),
		Assets: []gh.ReleaseAsset{
			{Name: "actions-runner-osx-arm64-2.323.0.tar.gz", BrowserDownloadURL: "https://example.test/a.tar.gz"},
		},
	}
	asset, got, err := SelectRunnerAsset(rel, "osx-arm64")
	if err != nil || got != sha || asset.Name == "" {
		t.Fatalf("SelectRunnerAsset failed: asset=%+v sha=%q err=%v", asset, got, err)
	}
}
