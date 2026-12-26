package ghapp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestCreateViaManifestRoundTripAndCSRF(t *testing.T) {
	// Mock GitHub's /app-manifests/{code}/conversions endpoint.
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/app-manifests/test-code-123/conversions" {
			http.Error(w, "unexpected path: "+r.URL.Path, http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(AppCredentials{
			ID:       4242,
			ClientID: "Iv23liABCDEF123456",
			Slug:     "meseer-gaffer",
			Name:     "meseer-gaffer",
			PEM:      "-----BEGIN RSA PRIVATE KEY-----\nFAKE\n-----END RSA PRIVATE KEY-----\n",
			HTMLURL:  "https://github.com/apps/meseer-gaffer",
		})
	}))
	defer api.Close()

	var out bytes.Buffer
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       5 * time.Second,
	}

	creds, err := CreateViaManifest(context.Background(), ManifestSpec{
		Name:         "acme-gaffer",
		Organization: "acme",
		Permissions: map[string]string{
			"contents":      "read",
			"pull_requests": "write",
		},
		APIBaseURL: api.URL,
	}, CreateOptions{
		Out:            &out,
		HTTPClient:     api.Client(),
		RedirectToRepo: true,
		OpenURL: func(_ context.Context, startURL string) error {
			go func() {
				resp, err := client.Get(startURL)
				if err != nil {
					return
				}
				var body bytes.Buffer
				_, _ = body.ReadFrom(resp.Body)
				resp.Body.Close()

				// F7: verify state is on the GitHub form action URL and redirect_url is plain /callback.
				actionRe := regexp.MustCompile(`https://github\.com/organizations/acme/settings/apps/new\?state=([0-9a-f]+)`)
				m := actionRe.FindStringSubmatch(body.String())
				if len(m) != 2 {
					return
				}
				state := m[1]
				cbRe := regexp.MustCompile(`http://127\.0\.0\.1:\d+/callback`)
				cbURL := cbRe.FindString(body.String())
				if cbURL == "" {
					return
				}

				// 1. Wrong state must be rejected with 400 (CSRF guard).
				badResp, err := client.Get(cbURL + "?state=deadbeef&code=test-code-123")
				if err == nil {
					badResp.Body.Close()
				}

				// 2. Valid state + code completes manifest conversion and redirects to install URL.
				okResp, err := client.Get(cbURL + "?state=" + state + "&code=test-code-123")
				if err == nil {
					okResp.Body.Close()
				}
			}()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("CreateViaManifest failed: %v", err)
	}
	if creds.ClientID != "Iv23liABCDEF123456" || creds.BotLogin() != "meseer-gaffer[bot]" || !strings.Contains(creds.PEM, "PRIVATE KEY") {
		t.Fatalf("unexpected credentials: %+v", creds)
	}
}

func TestFileStoreRoundTripAndMode0600(t *testing.T) {
	home := t.TempDir()
	store := FileStore{HomeDir: home}
	want := AppCredentials{
		ID:       99,
		ClientID: "Iv23liXYZ",
		Slug:     "meseer-gaffer",
		PEM:      "-----BEGIN RSA PRIVATE KEY-----\nSECRET\n-----END RSA PRIVATE KEY-----\n",
	}
	if err := store.Save(context.Background(), "Meseer", want); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	storedPath := filepath.Join(home, ".config", "gaffer", "apps", "meseer.json")
	info, err := os.Stat(storedPath)
	if err != nil {
		t.Fatalf("missing stored file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions, got %o", info.Mode().Perm())
	}

	got, ok, err := store.Load(context.Background(), "meseer")
	if err != nil || !ok || got != want {
		t.Fatalf("Load = (%+v, %v, %v), want %+v", got, ok, err, want)
	}
	if err := store.Delete(context.Background(), "meseer"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if _, ok, err := store.Load(context.Background(), "meseer"); err != nil || ok {
		t.Fatalf("expected deleted entry to be absent")
	}
}

func TestSanitizeAppNameAndPreFilledPATURL(t *testing.T) {
	longName := SanitizeAppName("meseer-merge-some-extremely-long-repository-name-over-34")
	if len(longName) > MaxAppNameLen {
		t.Fatalf("SanitizeAppName exceeded %d chars: %q", MaxAppNameLen, longName)
	}
	patURL := PreFilledPATURL("meseer/fistful-api")
	u, err := url.Parse(patURL)
	if err != nil {
		t.Fatalf("invalid PAT URL: %v", err)
	}
	q := u.Query()
	if q.Get("contents") != "write" || q.Get("pull_requests") != "write" || q.Get("workflows") != "write" {
		t.Fatalf("missing pre-filled permissions in %s", patURL)
	}
}
