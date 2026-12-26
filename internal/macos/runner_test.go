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

	"github.com/meseer/gaffer/internal/executil"
	"github.com/meseer/gaffer/internal/gh"
)

type fakeExec struct {
	outputs map[string]string
	errs    map[string]error
	runs    []string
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

func (f *fakeExec) Run(_ context.Context, _ executil.RunOptions, name string, args ...string) error {
	k := keyOf(name, args...)
	f.runs = append(f.runs, k)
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
			"gh api repos/meseer/fistful-api":                                                       `{"full_name":"meseer/fistful-api","private":true,"default_branch":"main"}`,
			"id ci":                                                                                 "uid=502(ci)",
			"gh api repos/actions/runner/releases/latest":                                           releaseJSON,
			"gh api --method POST repos/meseer/fistful-api/actions/runners/registration-token --jq .token": "REG_TOK_123\n",
			"gh api repos/meseer/fistful-api/actions/runners":                                       `{"runners":[{"id":1,"name":"fistful-api-ci","status":"online"}]}`,
		},
		errs: map[string]error{
			"sudo -u ci test -f " + cachedPath: fmt.Errorf("not cached"),
		},
	}

	mgr := Manager{Exec: fx, GH: gh.Client{Exec: fx}, LaunchDaemonsDir: t.TempDir(), Arch: "arm64"}
	var out bytes.Buffer
	if err := mgr.Add(context.Background(), AddOptions{
		Repo:       "meseer/fistful-api",
		Out:        &out,
		HTTPClient: srv.Client(),
	}); err != nil {
		t.Fatalf("Add failed: %v\nOutput:\n%s", err, out.String())
	}

	// Verify F3 critical ordering: config.sh MUST happen BEFORE copying .path and runsvc.sh,
	// and launchctl bootstrap happens AFTER install plist.
	idxConfig, idxCopyPath, idxCopyRunsvc, idxBootstrap, idxVar := -1, -1, -1, -1, -1
	for i, cmd := range fx.runs {
		switch {
		case strings.Contains(cmd, "./config.sh"):
			idxConfig = i
		case strings.Contains(cmd, "cp /Users/ci/actions-runner/.path /Users/ci/runners/fistful-api/.path"):
			idxCopyPath = i
		case strings.Contains(cmd, "cp /Users/ci/runners/fistful-api/bin/runsvc.sh /Users/ci/runners/fistful-api/runsvc.sh"):
			idxCopyRunsvc = i
		case strings.Contains(cmd, "launchctl bootstrap system"):
			idxBootstrap = i
		case strings.Contains(cmd, "gh variable set REVIEW_RUNNER"):
			idxVar = i
		}
	}
	if idxConfig < 0 || idxCopyPath < 0 || idxCopyRunsvc < 0 || idxBootstrap < 0 || idxVar < 0 {
		t.Fatalf("missing expected command(s): config=%d path=%d runsvc=%d bootstrap=%d var=%d\nruns:\n%s",
			idxConfig, idxCopyPath, idxCopyRunsvc, idxBootstrap, idxVar, strings.Join(fx.runs, "\n"))
	}
	if !(idxConfig < idxCopyPath && idxCopyPath < idxCopyRunsvc && idxCopyRunsvc < idxBootstrap) {
		t.Fatalf("wrong step order: config=%d path=%d runsvc=%d bootstrap=%d",
			idxConfig, idxCopyPath, idxCopyRunsvc, idxBootstrap)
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
