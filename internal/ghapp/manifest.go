package ghapp

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/meseer/gaffer/internal/executil"
)

const (
	DefaultGitHubHost = "github.com"
	DefaultAPIBaseURL = "https://api.github.com"
	MaxAppNameLen     = 34
)

// ManifestSpec describes a GitHub App to create via the 1-click App Manifest flow.
type ManifestSpec struct {
	Name         string
	HomepageURL  string
	Organization string // if non-empty, creates the App under /organizations/<org>/settings/apps/new
	Permissions  map[string]string
	GitHubHost   string // default: github.com
	APIBaseURL   string // default: https://api.github.com
}

// AppCredentials holds the credentials returned by GitHub's manifest conversion API.
type AppCredentials struct {
	ID       int64  `json:"id"`
	ClientID string `json:"client_id"`
	Slug     string `json:"slug"`
	Name     string `json:"name"`
	PEM      string `json:"pem"`
	HTMLURL  string `json:"html_url,omitempty"`
}

// Identifier returns the preferred App identifier for GAFFER_APP_ID / DEPENDABOT_APP_ID.
func (c AppCredentials) Identifier() string {
	if c.ClientID != "" {
		return c.ClientID
	}
	if c.ID > 0 {
		return fmt.Sprintf("%d", c.ID)
	}
	return ""
}

// BotLogin returns the GitHub bot username (e.g. meseer-gaffer[bot]).
func (c AppCredentials) BotLogin() string {
	if c.Slug == "" {
		return ""
	}
	return c.Slug + "[bot]"
}

// CreateOptions controls the local manifest server and browser handoff.
type CreateOptions struct {
	Out                  io.Writer
	HTTPClient           *http.Client
	Timeout              time.Duration // default: 5 minutes
	OpenURL              func(ctx context.Context, rawURL string) error
	RedirectToRepo       bool   // redirect browser directly to the App installation page after creation
	InstallTargetID      int64  // optional GitHub user/org ID for suggested_target_id
	InstallRepoID        int64  // optional GitHub repo ID for repository_ids[] (pre-selects single repo)
	InstallInstruction   string // clear in-browser instruction shown before redirecting to GitHub Install
	RedirectDelaySeconds int    // countdown seconds before auto-redirect when InstallInstruction is set (default: 6)
}

var nonAppNameCharRe = regexp.MustCompile(`[^A-Za-z0-9 _-]+`)

// SanitizeAppName normalizes a GitHub App name to valid characters and <= 34 chars.
func SanitizeAppName(raw string) string {
	s := nonAppNameCharRe.ReplaceAllString(strings.TrimSpace(raw), "-")
	s = strings.Trim(s, "-_ ")
	if len(s) > MaxAppNameLen {
		s = strings.TrimRight(s[:MaxAppNameLen], "-_ ")
	}
	if s == "" {
		return "gaffer-app"
	}
	return s
}

// DefaultMergeAppName builds a descriptive per-repo Dependabot merge App name within GitHub's 34-char limit.
func DefaultMergeAppName(owner, repoName string) string {
	full := nonAppNameCharRe.ReplaceAllString(strings.TrimSpace(owner+"-gaffer-dependabot-"+repoName), "-")
	full = strings.Trim(full, "-_ ")
	if len(full) <= MaxAppNameLen && full != "" {
		return full
	}
	return SanitizeAppName(owner + "-gaffer-dep-" + repoName)
}

// InstallURL returns the GitHub page where the user installs the newly created App.
func InstallURL(host, slug string) string {
	if host == "" {
		host = DefaultGitHubHost
	}
	return fmt.Sprintf("https://%s/apps/%s/installations/new", host, url.PathEscape(slug))
}

// InstallURLForRepo returns a GitHub App installation URL pre-selecting the target account
// and, when repoID > 0, pre-selecting only that single repository.
func InstallURLForRepo(host, slug string, targetID, repoID int64) string {
	if host == "" {
		host = DefaultGitHubHost
	}
	if targetID > 0 && repoID > 0 {
		return fmt.Sprintf("https://%s/apps/%s/installations/new/permissions?suggested_target_id=%d&repository_ids[]=%d",
			host, url.PathEscape(slug), targetID, repoID)
	}
	if targetID > 0 {
		return fmt.Sprintf("https://%s/apps/%s/installations/new/permissions?suggested_target_id=%d",
			host, url.PathEscape(slug), targetID)
	}
	return InstallURL(host, slug)
}

// AppSettingsURL returns the GitHub settings page where the App owner can upload an avatar or manage settings.
func AppSettingsURL(host, org, slug string) string {
	if host == "" {
		host = DefaultGitHubHost
	}
	if strings.TrimSpace(org) != "" {
		return fmt.Sprintf("https://%s/organizations/%s/settings/apps/%s", host, url.PathEscape(org), url.PathEscape(slug))
	}
	return fmt.Sprintf("https://%s/settings/apps/%s", host, url.PathEscape(slug))
}

// PreFilledPATURL returns a GitHub fine-grained PAT creation URL with name, expiry,
// and Dependabot auto-merge permissions pre-filled.
func PreFilledPATURL(repo string) string {
	repoName := repo
	if parts := strings.Split(repo, "/"); len(parts) == 2 {
		repoName = parts[1]
	}
	name := "gaffer-merge-" + repoName
	if len(name) > 40 {
		name = name[:40]
	}
	q := url.Values{}
	q.Set("name", name)
	q.Set("description", fmt.Sprintf("Auto-merge green minor/patch Dependabot PRs for %s", repo))
	q.Set("expires_in", "365")
	q.Set("contents", "write")
	q.Set("pull_requests", "write")
	q.Set("workflows", "write")
	return "https://github.com/settings/personal-access-tokens/new?" + q.Encode()
}

// OpenBrowser launches rawURL in the system's default browser.
func OpenBrowser(ctx context.Context, execRunner executil.Runner, rawURL string) error {
	if execRunner == nil {
		execRunner = executil.OSRunner{}
	}
	switch runtime.GOOS {
	case "darwin":
		return execRunner.Run(ctx, executil.RunOptions{Stdout: io.Discard, Stderr: io.Discard}, "open", rawURL)
	case "linux":
		return execRunner.Run(ctx, executil.RunOptions{Stdout: io.Discard, Stderr: io.Discard}, "xdg-open", rawURL)
	default:
		return fmt.Errorf("automatic browser open is unsupported on %s", runtime.GOOS)
	}
}

var startPageTmpl = template.Must(template.New("start").Parse(`<!doctype html>
<html>
<head><meta charset="utf-8"><title>Create GitHub App — gaffer</title></head>
<body style="font-family: -apple-system, BlinkMacSystemFont, sans-serif; max-width: 540px; margin: 4rem auto; padding: 0 1rem; color: #1f2328;">
  <h2>Creating GitHub App: {{.Name}}</h2>
  <p>Redirecting to GitHub with least-privilege permissions pre-filled…</p>
  <form id="manifest-form" action="{{.ActionURL}}" method="post">
    <input type="hidden" name="manifest" value="{{.ManifestJSON}}">
    <button type="submit" style="padding: 10px 18px; font-size: 15px; cursor: pointer;">Continue to GitHub</button>
  </form>
  <script>document.getElementById('manifest-form').submit();</script>
</body>
</html>
`))

var callbackPageTmpl = template.Must(template.New("callback").Parse(`<!doctype html>
<html>
<head>
  <meta charset="utf-8">
  <title>GitHub App created — gaffer</title>
  <style>
    body { font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; max-width: 580px; margin: 4rem auto; padding: 0 1.25rem; color: #1f2328; line-height: 1.5; }
    .card { border: 1px solid #d0d7de; border-radius: 12px; padding: 1.5rem 1.75rem; background: #fff; box-shadow: 0 1px 3px rgba(31,35,40,0.06); }
    .callout { background: #ddf4ff; border: 1px solid #54aeff; border-radius: 8px; padding: 0.9rem 1.1rem; margin: 1rem 0 1.25rem; font-size: 15px; }
    .actions { display: flex; align-items: center; gap: 0.75rem; flex-wrap: wrap; margin-top: 1rem; }
    .btn { display: inline-block; background: #1f883d; color: #fff; text-decoration: none; font-weight: 600; padding: 0.6rem 1.1rem; border-radius: 6px; border: none; cursor: pointer; font-size: 14px; }
    .btn:hover { background: #1a7f37; }
    .btn-secondary { background: #f6f8fa; color: #24292f; border: 1px solid #d0d7de; font-weight: 500; }
    .btn-secondary:hover { background: #eaeef2; }
    .muted { color: #57606a; font-size: 13px; margin-top: 1rem; }
    code { background: #f6f8fa; padding: 0.15rem 0.35rem; border-radius: 4px; font-size: 0.92em; }
  </style>
</head>
<body>
  <div class="card">
    <h2 style="margin-top:0;">✓ GitHub App created: <code>{{.Slug}}</code></h2>
    <p>Credentials have been handed back to <code>gaffer</code>.</p>
    {{if .Instruction}}
    <div class="callout">
      <strong>Next step:</strong> {{.Instruction}}
    </div>
    {{end}}
    <div class="actions">
      <a id="continue-btn" class="btn" href="{{.InstallURL}}">Continue to GitHub Install →</a>
      {{if .AutoRedirect}}
      <button id="pause-btn" type="button" class="btn btn-secondary">Pause</button>
      <span id="countdown-text" class="muted" style="margin-top:0;">Redirecting in <strong id="secs">{{.DelaySeconds}}</strong>s…</span>
      {{end}}
    </div>
    {{if .SettingsURL}}
    <p class="muted">Optional: GitHub's API doesn't allow setting avatars automatically. After installing, you can pick a mascot from <a href="https://github.com/meseer/gaffer/tree/main/assets/avatars" target="_blank" rel="noopener">gaffer's avatar pack</a> and upload it in <a href="{{.SettingsURL}}" target="_blank" rel="noopener">App settings</a>.</p>
    {{end}}
  </div>
  {{if .AutoRedirect}}
  <script>
    (function () {
      var remaining = {{.DelaySeconds}};
      var paused = false;
      var secsEl = document.getElementById('secs');
      var textEl = document.getElementById('countdown-text');
      var pauseBtn = document.getElementById('pause-btn');
      var target = document.getElementById('continue-btn').href;
      pauseBtn.addEventListener('click', function () {
        paused = !paused;
        pauseBtn.textContent = paused ? 'Resume' : 'Pause';
        if (paused) {
          textEl.textContent = 'Auto-redirect paused.';
        } else {
          textEl.innerHTML = 'Redirecting in <strong id="secs">' + remaining + '</strong>s…';
          secsEl = document.getElementById('secs');
        }
      });
      var timer = setInterval(function () {
        if (paused) return;
        remaining -= 1;
        if (remaining <= 0) {
          clearInterval(timer);
          window.location.href = target;
          return;
        }
        if (secsEl) secsEl.textContent = String(remaining);
      }, 1000);
    })();
  </script>
  {{end}}
</body>
</html>
`))

// CreateViaManifest runs GitHub's 1-click App Manifest flow over a temporary 127.0.0.1
// HTTP listener and returns the minted App credentials directly in memory.
func CreateViaManifest(ctx context.Context, spec ManifestSpec, opts CreateOptions) (AppCredentials, error) {
	host := spec.GitHubHost
	if host == "" {
		host = DefaultGitHubHost
	}
	apiBase := strings.TrimRight(spec.APIBaseURL, "/")
	if apiBase == "" {
		apiBase = DefaultAPIBaseURL
	}
	homepage := spec.HomepageURL
	if homepage == "" {
		homepage = "https://github.com/meseer/gaffer"
	}
	appName := SanitizeAppName(spec.Name)

	stateBytes := make([]byte, 16)
	if _, err := rand.Read(stateBytes); err != nil {
		return AppCredentials{}, fmt.Errorf("generate CSRF state: %w", err)
	}
	state := hex.EncodeToString(stateBytes)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return AppCredentials{}, fmt.Errorf("bind local callback listener: %w", err)
	}
	defer ln.Close()

	addr := ln.Addr().(*net.TCPAddr)
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", addr.Port)
	callbackURL := baseURL + "/callback"

	actionURL := fmt.Sprintf("https://%s/settings/apps/new?state=%s", host, state)
	if org := strings.TrimSpace(spec.Organization); org != "" {
		actionURL = fmt.Sprintf("https://%s/organizations/%s/settings/apps/new?state=%s", host, url.PathEscape(org), state)
	}

	manifestPayload := map[string]any{
		"name":         appName,
		"url":          homepage,
		"redirect_url": callbackURL,
		"public":       false,
		"hook_attributes": map[string]any{
			"url":    homepage,
			"active": false,
		},
		"default_permissions": spec.Permissions,
		"default_events":      []string{},
	}
	manifestBytes, err := json.Marshal(manifestPayload)
	if err != nil {
		return AppCredentials{}, fmt.Errorf("marshal app manifest: %w", err)
	}

	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}

	type result struct {
		creds AppCredentials
		err   error
	}
	resCh := make(chan result, 1)
	var once sync.Once
	finish := func(c AppCredentials, err error) {
		once.Do(func() {
			resCh <- result{creds: c, err: err}
		})
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/start", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = startPageTmpl.Execute(w, struct {
			Name         string
			ActionURL    string
			ManifestJSON string
		}{
			Name:         appName,
			ActionURL:    actionURL,
			ManifestJSON: string(manifestBytes),
		})
	})

	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		gotState := r.URL.Query().Get("state")
		if subtle.ConstantTimeCompare([]byte(gotState), []byte(state)) != 1 {
			http.Error(w, "invalid state parameter", http.StatusBadRequest)
			return
		}
		code := strings.TrimSpace(r.URL.Query().Get("code"))
		if code == "" {
			http.Error(w, "missing manifest code", http.StatusBadRequest)
			return
		}
		creds, convErr := convertManifestCode(r.Context(), httpClient, apiBase, code)
		if convErr != nil {
			http.Error(w, "Failed to complete GitHub App creation: "+convErr.Error(), http.StatusBadGateway)
			finish(AppCredentials{}, convErr)
			return
		}
		installURL := InstallURLForRepo(host, creds.Slug, opts.InstallTargetID, opts.InstallRepoID)
		if opts.RedirectToRepo && creds.Slug != "" && strings.TrimSpace(opts.InstallInstruction) == "" {
			http.Redirect(w, r, installURL, http.StatusFound)
		} else {
			delay := opts.RedirectDelaySeconds
			if delay <= 0 {
				delay = 6
			}
			settingsURL := ""
			if creds.Slug != "" {
				settingsURL = AppSettingsURL(host, spec.Organization, creds.Slug)
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_ = callbackPageTmpl.Execute(w, struct {
				Slug         string
				Instruction  string
				InstallURL   string
				SettingsURL  string
				AutoRedirect bool
				DelaySeconds int
			}{
				Slug:         creds.Slug,
				Instruction:  strings.TrimSpace(opts.InstallInstruction),
				InstallURL:   installURL,
				SettingsURL:  settingsURL,
				AutoRedirect: opts.RedirectToRepo && creds.Slug != "",
				DelaySeconds: delay,
			})
		}
		finish(creds, nil)
	})

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = srv.Serve(ln)
	}()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	startURL := baseURL + "/start"
	if opts.Out != nil {
		fmt.Fprintf(opts.Out, "   Manifest setup URL: %s\n", startURL)
	}
	if opts.OpenURL != nil {
		if err := opts.OpenURL(ctx, startURL); err != nil && opts.Out != nil {
			fmt.Fprintf(opts.Out, "   (Could not auto-open browser: %v — open the URL above manually.)\n", err)
		}
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return AppCredentials{}, ctx.Err()
	case <-timer.C:
		return AppCredentials{}, fmt.Errorf("timed out after %s waiting for GitHub App creation callback", timeout)
	case r := <-resCh:
		return r.creds, r.err
	}
}

func convertManifestCode(ctx context.Context, client *http.Client, apiBase, code string) (AppCredentials, error) {
	endpoint := fmt.Sprintf("%s/app-manifests/%s/conversions", apiBase, url.PathEscape(code))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return AppCredentials{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := client.Do(req)
	if err != nil {
		return AppCredentials{}, fmt.Errorf("exchange manifest code: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return AppCredentials{}, fmt.Errorf("read manifest response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return AppCredentials{}, fmt.Errorf("GitHub manifest conversion returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var creds AppCredentials
	if err := json.Unmarshal(body, &creds); err != nil {
		return AppCredentials{}, fmt.Errorf("decode manifest conversion response: %w", err)
	}
	if creds.PEM == "" || creds.Slug == "" || creds.Identifier() == "" {
		return AppCredentials{}, fmt.Errorf("incomplete GitHub App credentials returned (slug=%q, id=%d)", creds.Slug, creds.ID)
	}
	return creds, nil
}
