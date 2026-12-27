package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/meseer/gaffer/internal/executil"
	"github.com/meseer/gaffer/internal/ghapp"
)

type authStubExec struct {
	lookups    map[string]error
	outputs    map[string]string
	errs       map[string]error
	runOut     map[string]string
	runs       []string
	capturedIn map[string]string
}

func (s *authStubExec) LookPath(file string) (string, error) {
	if err, ok := s.lookups[file]; ok {
		return "", err
	}
	return "/usr/bin/" + file, nil
}

func (s *authStubExec) Output(_ context.Context, name string, args ...string) (string, error) {
	k := strings.TrimSpace(name + " " + strings.Join(args, " "))
	s.runs = append(s.runs, k)
	if err, ok := s.errs[k]; ok {
		return "", err
	}
	return s.outputs[k], nil
}

func (s *authStubExec) Run(_ context.Context, opts executil.RunOptions, name string, args ...string) error {
	k := strings.TrimSpace(name + " " + strings.Join(args, " "))
	s.runs = append(s.runs, k)
	if opts.Stdin != nil {
		raw, _ := io.ReadAll(opts.Stdin)
		if s.capturedIn == nil {
			s.capturedIn = map[string]string{}
		}
		s.capturedIn[k] = string(raw)
	}
	if text, ok := s.runOut[k]; ok && opts.Stdout != nil {
		_, _ = io.WriteString(opts.Stdout, text)
	}
	return s.errs[k]
}

func TestExtractClaudeOAuthTokenHandlesANSIAndPTYWrap(t *testing.T) {
	// Realistic 108-char token wrapping across an 80-col PTY boundary.
	tok := "sk-ant-oat01-" + strings.Repeat("AbCdEf0123456789_-", 5) + "xyz99"
	// S2: Line 1 fills 80 cols -> line 2 joins; line 2 is short -> line 3 ("Done") must NOT join!
	wrapped := "\x1b[32mYour OAuth token:\x1b[0m\r\n" +
		"\x1b[1m" + tok[:80] + "\r\n" + tok[80:] + "\x1b[0m\r\nDone\r\n"
	if got := extractClaudeOAuthToken(wrapped); got != tok {
		t.Fatalf("extractClaudeOAuthToken(wrapped) = %q, want %q", got, tok)
	}

	// Unwrapped full token followed by a blank line and trailing text stays exact.
	withBlankAndWord := "Opening browser...\n" + tok + "\n\nDone\n"
	if got := extractClaudeOAuthToken(withBlankAndWord); got != tok {
		t.Fatalf("extractClaudeOAuthToken(withBlankAndWord) = %q, want %q", got, tok)
	}

	// S3: Narrow 60-col PTY wrap cannot safely reconstruct a truncated prefix; reject (<80 chars) so user is prompted to paste.
	narrow60 := "Your token:\r\n" + tok[:60] + "\r\n" + tok[60:] + "\r\nDone\r\n"
	if got := extractClaudeOAuthToken(narrow60); got != "" {
		t.Fatalf("S3: expected truncated 60-col token to be rejected (empty), got %q", got)
	}

	// S1/S3: tokenMaskWriter must also hide both halves of a 60-col wrapped token.
	var masked bytes.Buffer
	mw := newTokenMaskWriter(&masked)
	_, _ = mw.Write([]byte(narrow60))
	mw.Flush()
	if strings.Contains(masked.String(), tok[:30]) || strings.Contains(masked.String(), tok[60:]) {
		t.Fatalf("S3: narrow wrapped token leaked to scrollback:\n%s", masked.String())
	}

	if got := extractClaudeOAuthToken("no token here"); got != "" {
		t.Fatalf("expected empty token for unrelated text, got %q", got)
	}
}

func TestAuthClaudeStdinAndDryRun(t *testing.T) {
	tok := "sk-ant-oat01-" + strings.Repeat("AbCdEf0123456789_-", 5) + "xyz99"
	fx := &authStubExec{
		errs: map[string]error{
			"gh api repos/meseer/gaffer/contents/.github/dependabot.yml --jq .type":  fmt.Errorf("404"),
			"gh api repos/meseer/gaffer/contents/.github/dependabot.yaml --jq .type": fmt.Errorf("404"),
		},
	}
	var out, errBuf bytes.Buffer

	app := &App{Version: "test", Exec: fx, In: strings.NewReader(tok + "\n"), Out: &out, Err: &errBuf}
	if err := app.Run(context.Background(), []string{"auth", "claude", "meseer/gaffer", "--dry-run", "--dir", t.TempDir()}); err != nil {
		t.Fatalf("auth claude --dry-run failed: %v", err)
	}
	for _, r := range fx.runs {
		if strings.HasPrefix(r, "gh secret set") || strings.Contains(r, "claude setup-token") {
			t.Fatalf("dry-run should not mutate secrets or run claude, ran: %v", fx.runs)
		}
	}

	out.Reset()
	if err := app.Run(context.Background(), []string{"auth", "claude", "meseer/gaffer", "--stdin", "--dir", t.TempDir()}); err != nil {
		t.Fatalf("auth claude --stdin failed: %v", err)
	}
	wantCmd := "gh secret set CLAUDE_CODE_OAUTH_TOKEN --repo meseer/gaffer"
	if got := fx.capturedIn[wantCmd]; got != tok {
		t.Fatalf("secret stdin for %q = %q, want %q", wantCmd, got, tok)
	}
	depCmd := "gh secret set CLAUDE_CODE_OAUTH_TOKEN --app dependabot --repo meseer/gaffer"
	if _, mirrored := fx.capturedIn[depCmd]; mirrored {
		t.Fatalf("should not mirror to Dependabot when dependabot.yml is absent")
	}
	if strings.Contains(out.String(), tok) {
		t.Fatalf("token must never be echoed back to stdout")
	}
}

func TestAuthClaudeAutoMirrorsToDependabotAndHonorsNoDependabot(t *testing.T) {
	tok := "sk-ant-oat01-" + strings.Repeat("AbCdEf0123456789_-", 5) + "xyz99"
	fx := &authStubExec{
		outputs: map[string]string{
			"gh api repos/meseer/gaffer/contents/.github/dependabot.yml --jq .type": "file\n",
		},
	}
	var out, errBuf bytes.Buffer
	app := &App{Version: "test", Exec: fx, In: strings.NewReader(tok + "\n"), Out: &out, Err: &errBuf}
	if err := app.Run(context.Background(), []string{"auth", "claude", "meseer/gaffer", "--stdin", "--dir", t.TempDir()}); err != nil {
		t.Fatalf("auth claude auto-mirror failed: %v", err)
	}
	actionsCmd := "gh secret set CLAUDE_CODE_OAUTH_TOKEN --repo meseer/gaffer"
	depCmd := "gh secret set CLAUDE_CODE_OAUTH_TOKEN --app dependabot --repo meseer/gaffer"
	if fx.capturedIn[actionsCmd] != tok || fx.capturedIn[depCmd] != tok {
		t.Fatalf("expected token in both Actions and Dependabot secrets, captured: %v", fx.capturedIn)
	}
	if !strings.Contains(out.String(), "(Actions + Dependabot)") {
		t.Fatalf("expected combined confirmation, got:\n%s", out.String())
	}

	// Verify --no-dependabot skips Dependabot even when dependabot.yml exists.
	fxNo := &authStubExec{
		outputs: map[string]string{
			"gh api repos/meseer/gaffer/contents/.github/dependabot.yml --jq .type": "file\n",
		},
	}
	appNo := &App{Version: "test", Exec: fxNo, In: strings.NewReader(tok + "\n"), Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}
	if err := appNo.Run(context.Background(), []string{"auth", "claude", "meseer/gaffer", "--stdin", "--no-dependabot", "--dir", t.TempDir()}); err != nil {
		t.Fatalf("auth claude --no-dependabot failed: %v", err)
	}
	if _, mirrored := fxNo.capturedIn[depCmd]; mirrored {
		t.Fatalf("--no-dependabot must skip mirroring to Dependabot")
	}
}

func TestAuthDependabotPerRepoAppAndPATFallback(t *testing.T) {
	// 1. Default flow: 1-click per-repo GitHub App Manifest (PEM kept in memory, never written to disk).
	home := t.TempDir()
	fxApp := &authStubExec{
		outputs: map[string]string{
			"gh secret list --repo meseer/fistful-api --json name":                  `[{"name":"DEPENDABOT_MERGE_TOKEN"}]`,
			"gh secret list --app dependabot --repo meseer/fistful-api --json name": `[{"name":"DEPENDABOT_MERGE_TOKEN"}]`,
			"gh api repos/meseer/fistful-api":                                       `{"id":9001,"full_name":"meseer/fistful-api","private":true,"default_branch":"main","owner":{"id":5001,"type":"User"}}`,
		},
	}
	var outApp bytes.Buffer
	var gotSpec ghapp.ManifestSpec
	var gotOpts ghapp.CreateOptions
	app := &App{
		Version: "test",
		HomeDir: home,
		Exec:    fxApp,
		In:      strings.NewReader(""),
		Out:     &outApp,
		Err:     &bytes.Buffer{},
		CreateAppFunc: func(_ context.Context, spec ghapp.ManifestSpec, opts ghapp.CreateOptions) (ghapp.AppCredentials, error) {
			gotSpec = spec
			gotOpts = opts
			return ghapp.AppCredentials{
				ID:       777,
				ClientID: "Iv23liMERGE123",
				Slug:     "meseer-gaffer-dep-fistful-api",
				PEM:      "-----BEGIN RSA PRIVATE KEY-----\nMERGE_KEY\n-----END RSA PRIVATE KEY-----\n",
			}, nil
		},
	}
	if err := app.Run(context.Background(), []string{"auth", "dependabot", "meseer/fistful-api"}); err != nil {
		t.Fatalf("auth dependabot (App) failed: %v", err)
	}
	if gotSpec.Name != "meseer-gaffer-dep-fistful-api" || gotSpec.Organization != "" || gotSpec.Permissions["workflows"] != "write" || gotSpec.Permissions["contents"] != "write" {
		t.Fatalf("unexpected merge App manifest spec: %+v", gotSpec)
	}
	if gotOpts.InstallTargetID != 5001 || gotOpts.InstallRepoID != 9001 {
		t.Fatalf("expected pre-selected target/repo IDs (5001, 9001), got (%d, %d)", gotOpts.InstallTargetID, gotOpts.InstallRepoID)
	}
	if !strings.Contains(outApp.String(), "suggested_target_id=5001&repository_ids[]=9001") {
		t.Fatalf("expected pre-scoped install URL in output:\n%s", outApp.String())
	}
	if !strings.Contains(outApp.String(), "https://github.com/settings/apps/meseer-gaffer-dep-fistful-api") {
		t.Fatalf("expected direct App settings URL for avatar upload:\n%s", outApp.String())
	}
	// F1: warn when an existing DEPENDABOT_MERGE_TOKEN PAT shadows the newly configured merge App.
	if !strings.Contains(outApp.String(), "gh secret delete DEPENDABOT_MERGE_TOKEN --repo meseer/fistful-api") ||
		!strings.Contains(outApp.String(), "gh secret delete DEPENDABOT_MERGE_TOKEN --app dependabot --repo meseer/fistful-api") {
		t.Fatalf("F1: expected PAT deletion warning in output:\n%s", outApp.String())
	}
	if fxApp.capturedIn["gh secret set DEPENDABOT_APP_ID --repo meseer/fistful-api"] != "Iv23liMERGE123" {
		t.Fatalf("missing DEPENDABOT_APP_ID secret: %v", fxApp.capturedIn)
	}
	if !strings.Contains(fxApp.capturedIn["gh secret set DEPENDABOT_APP_PRIVATE_KEY --repo meseer/fistful-api"], "MERGE_KEY") {
		t.Fatalf("missing DEPENDABOT_APP_PRIVATE_KEY secret")
	}
	// Ensure merge App PEM was NOT written to FileStore on disk.
	if _, ok, _ := (ghapp.FileStore{HomeDir: home}).Load(context.Background(), "meseer"); ok {
		t.Fatalf("per-repo merge App PEM must never be saved to local store")
	}

	// 2. --pat --dry-run prints pre-filled PAT URL without mutating secrets.
	var patDryOut bytes.Buffer
	appDry := &App{Version: "test", HomeDir: home, Exec: &authStubExec{}, In: strings.NewReader(""), Out: &patDryOut, Err: &bytes.Buffer{}}
	if err := appDry.Run(context.Background(), []string{"auth", "dependabot", "--pat", "--dry-run", "meseer/fistful-api"}); err != nil {
		t.Fatalf("auth dependabot --pat --dry-run failed: %v", err)
	}
	if !strings.Contains(patDryOut.String(), "workflows=write") {
		t.Fatalf("expected pre-filled PAT URL in --pat --dry-run:\n%s", patDryOut.String())
	}

	// 3. --stdin PAT fallback stores DEPENDABOT_MERGE_TOKEN in both Actions and Dependabot secrets.
	pat := "github_pat_11ABCDEFG0123456789_abcdefghijklmnop"
	fx := &authStubExec{
		outputs: map[string]string{
			"gh secret list --repo meseer/gaffer --json name":      `[]`,
			"gh secret list --repo meseer/fistful-api --json name": `[]`,
			"gh api users/meseer --jq .type":                       "User\n",
		},
	}
	var out, errBuf bytes.Buffer
	appPAT := &App{Version: "test", Exec: fx, In: strings.NewReader(pat + "\n"), Out: &out, Err: &errBuf}
	if err := appPAT.Run(context.Background(), []string{"auth", "dependabot", "meseer/fistful-api", "--stdin"}); err != nil {
		t.Fatalf("auth dependabot --stdin failed: %v", err)
	}
	actionsCmd := "gh secret set DEPENDABOT_MERGE_TOKEN --repo meseer/fistful-api"
	depCmd := "gh secret set DEPENDABOT_MERGE_TOKEN --app dependabot --repo meseer/fistful-api"
	if fx.capturedIn[actionsCmd] != pat || fx.capturedIn[depCmd] != pat {
		t.Fatalf("expected PAT in both Actions and Dependabot secrets, captured: %v", fx.capturedIn)
	}
	if strings.Contains(out.String(), pat) {
		t.Fatalf("PAT must never be echoed to stdout")
	}
}

func TestAuthAppCreatesOnceAndReusesAcrossRepos(t *testing.T) {
	home := t.TempDir()
	createdCalls := 0
	fx := &authStubExec{
		outputs: map[string]string{
			"gh secret list --repo meseer/gaffer --json name":      `[]`,
			"gh secret list --repo meseer/fistful-api --json name": `[]`,
			"gh api users/meseer --jq .type":                       "User\n",
		},
	}
	var out bytes.Buffer
	app := &App{
		Version: "test",
		HomeDir: home,
		Exec:    fx,
		In:      strings.NewReader(""),
		Out:     &out,
		Err:     &bytes.Buffer{},
		CreateAppFunc: func(_ context.Context, spec ghapp.ManifestSpec, _ ghapp.CreateOptions) (ghapp.AppCredentials, error) {
			createdCalls++
			if spec.Permissions["contents"] != "read" || spec.Permissions["workflows"] != "" {
				t.Errorf("review App must keep contents:read and zero workflows permission: %+v", spec.Permissions)
			}
			return ghapp.AppCredentials{
				ID:       101,
				ClientID: "Iv23liREVIEW",
				Slug:     "meseer-gaffer",
				PEM:      "-----BEGIN RSA PRIVATE KEY-----\nREVIEW_KEY\n-----END RSA PRIVATE KEY-----\n",
			}, nil
		},
	}

	// First repo creates and saves the App.
	if err := app.Run(context.Background(), []string{"auth", "app", "meseer/gaffer"}); err != nil {
		t.Fatalf("first auth app failed: %v", err)
	}
	if createdCalls != 1 {
		t.Fatalf("expected 1 manifest creation, got %d", createdCalls)
	}
	if fx.capturedIn["gh secret set GAFFER_APP_ID --repo meseer/gaffer"] != "Iv23liREVIEW" {
		t.Fatalf("missing GAFFER_APP_ID on meseer/gaffer")
	}
	// Second repo reuses saved App with zero browser clicks.
	if err := app.Run(context.Background(), []string{"auth", "app", "meseer/fistful-api"}); err != nil {
		t.Fatalf("second auth app failed: %v", err)
	}
	if createdCalls != 1 {
		t.Fatalf("expected saved App to be reused without creating a second App, got %d creations", createdCalls)
	}
	if fx.capturedIn["gh secret set GAFFER_APP_ID --repo meseer/fistful-api"] != "Iv23liREVIEW" {
		t.Fatalf("missing GAFFER_APP_ID on meseer/fistful-api")
	}
	// F5: reuse output reminds user to install the App if not installed on All repositories.
	if !strings.Contains(out.String(), "installations/new") {
		t.Fatalf("F5: expected install URL note on reuse:\n%s", out.String())
	}

	// F2: org-owned repos pass Organization to ManifestSpec.
	fxOrg := &authStubExec{
		outputs: map[string]string{
			"gh secret list --repo acme/api --json name": `[]`,
			"gh api repos/acme/api":                      `{"id":8888,"full_name":"acme/api","private":true,"default_branch":"main","owner":{"id":4444,"type":"Organization"}}`,
		},
	}
	var gotOrg string
	appOrg := &App{
		Version: "test",
		HomeDir: t.TempDir(),
		Exec:    fxOrg,
		In:      strings.NewReader(""),
		Out:     &bytes.Buffer{},
		Err:     &bytes.Buffer{},
		CreateAppFunc: func(_ context.Context, spec ghapp.ManifestSpec, _ ghapp.CreateOptions) (ghapp.AppCredentials, error) {
			gotOrg = spec.Organization
			return ghapp.AppCredentials{ID: 202, ClientID: "Iv23liORG", Slug: "acme-gaffer", PEM: "PEM"}, nil
		},
	}
	if err := appOrg.Run(context.Background(), []string{"auth", "app", "acme/api"}); err != nil {
		t.Fatalf("org auth app failed: %v", err)
	}
	if gotOrg != "acme" {
		t.Fatalf("F2: expected Organization=acme in ManifestSpec, got %q", gotOrg)
	}

	// Verify GAFFER_APP_* auto-mirrors to Dependabot secrets when .github/dependabot.yml exists.
	fxDep := &authStubExec{
		outputs: map[string]string{
			"gh secret list --repo meseer/gaffer --json name":                       `[]`,
			"gh api repos/meseer/gaffer/contents/.github/dependabot.yml --jq .type": "file\n",
		},
	}
	var outDep bytes.Buffer
	appDep := &App{Version: "test", HomeDir: home, Exec: fxDep, In: strings.NewReader(""), Out: &outDep, Err: &bytes.Buffer{}}
	if err := appDep.Run(context.Background(), []string{"auth", "app", "meseer/gaffer", "--dir", t.TempDir()}); err != nil {
		t.Fatalf("auth app dependabot mirror failed: %v", err)
	}
	if fxDep.capturedIn["gh secret set GAFFER_APP_ID --app dependabot --repo meseer/gaffer"] != "Iv23liREVIEW" {
		t.Fatalf("expected GAFFER_APP_ID mirrored to Dependabot secrets, captured: %v", fxDep.capturedIn)
	}
	if !strings.Contains(fxDep.capturedIn["gh secret set GAFFER_APP_PRIVATE_KEY --app dependabot --repo meseer/gaffer"], "REVIEW_KEY") {
		t.Fatalf("expected GAFFER_APP_PRIVATE_KEY mirrored to Dependabot secrets")
	}
	if !strings.Contains(outDep.String(), "Actions + Dependabot") {
		t.Fatalf("expected Actions + Dependabot confirmation, got:\n%s", outDep.String())
	}
}

func TestAuthClaudeInteractiveCapturesTokenFromClaudeSetupToken(t *testing.T) {
	tok := "sk-ant-oat01-" + strings.Repeat("AbCdEf0123456789_-", 5) + "xyz99"
	fx := &authStubExec{
		lookups: map[string]error{"script": fmt.Errorf("missing")},
		runOut: map[string]string{
			"claude setup-token": "Opening browser...\n" + tok + "\n\nDone.\n",
		},
	}
	var out, errBuf bytes.Buffer
	app := &App{Version: "test", Exec: fx, In: strings.NewReader(""), Out: &out, Err: &errBuf}
	if err := app.Run(context.Background(), []string{"auth", "claude", "meseer/gaffer"}); err != nil {
		t.Fatalf("interactive auth claude failed: %v", err)
	}
	wantCmd := "gh secret set CLAUDE_CODE_OAUTH_TOKEN --repo meseer/gaffer"
	if got := fx.capturedIn[wantCmd]; got != tok {
		t.Fatalf("expected captured token piped to gh secret set, got %q", got)
	}
	// S1: Token must be masked before hitting terminal stdout/scrollback.
	if strings.Contains(out.String(), tok) {
		t.Fatalf("S1: raw token leaked to stdout:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "sk-ant-oat01-***REDACTED***") {
		t.Fatalf("S1: expected redacted placeholder in stdout:\n%s", out.String())
	}
}

func TestEnableDependabotPrintsSecretParityHints(t *testing.T) {
	dir := t.TempDir()
	fx := &authStubExec{
		outputs: map[string]string{
			"git -C " + dir + " remote get-url origin":                         "https://github.com/meseer/gaffer.git\n",
			"gh secret list --repo meseer/gaffer --json name":                  `[{"name":"CLAUDE_CODE_OAUTH_TOKEN"}]`,
			"gh secret list --app dependabot --repo meseer/gaffer --json name": `[]`,
		},
	}
	var out, errBuf bytes.Buffer
	app := &App{Version: "test", Exec: fx, In: strings.NewReader(""), Out: &out, Err: &errBuf}
	if err := app.Run(context.Background(), []string{"enable", "dependabot", "--dir", dir}); err != nil {
		t.Fatalf("enable dependabot failed: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "gaffer auth dependabot meseer/gaffer") {
		t.Errorf("expected DEPENDABOT_MERGE_TOKEN hint, got:\n%s", got)
	}
	if !strings.Contains(got, "gaffer auth claude --dependabot meseer/gaffer") {
		t.Errorf("expected CLAUDE_CODE_OAUTH_TOKEN Dependabot mirror hint, got:\n%s", got)
	}

	// F2: Repos using DEPENDABOT_APP_* should not be warned about missing DEPENDABOT_MERGE_TOKEN.
	dirApp := t.TempDir()
	fxApp := &authStubExec{
		outputs: map[string]string{
			"git -C " + dirApp + " remote get-url origin":                      "https://github.com/meseer/gaffer.git\n",
			"gh secret list --repo meseer/gaffer --json name":                  `[{"name":"DEPENDABOT_APP_ID"},{"name":"DEPENDABOT_APP_PRIVATE_KEY"}]`,
			"gh secret list --app dependabot --repo meseer/gaffer --json name": `[]`,
		},
	}
	var outApp bytes.Buffer
	app2 := &App{Version: "test", Exec: fxApp, In: strings.NewReader(""), Out: &outApp, Err: &bytes.Buffer{}}
	if err := app2.Run(context.Background(), []string{"enable", "dependabot", "--dir", dirApp}); err != nil {
		t.Fatalf("enable dependabot (merge app) failed: %v", err)
	}
	if strings.Contains(outApp.String(), "gaffer auth dependabot") {
		t.Errorf("F2: should not warn about DEPENDABOT_MERGE_TOKEN when DEPENDABOT_APP_* is set:\n%s", outApp.String())
	}
}

func TestReadSecretLineRespectsContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	pr, pw := io.Pipe()
	defer pr.Close()
	defer pw.Close()
	cancel()
	if _, err := readSecretLine(ctx, pr, &bytes.Buffer{}); err == nil {
		t.Fatalf("F3: expected context cancellation error from readSecretLine")
	}
}
