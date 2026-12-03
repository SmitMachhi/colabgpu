package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestGetCredentialsEnvAndQuotaPrecedence(t *testing.T) {
	t.Setenv("COLAB_QUOTA_PROJECT", "env-colab-proj")
	t.Setenv("GOOGLE_CLOUD_PROJECT", "env-gcp-proj")

	creds, err := GetCredentials(context.Background(), Config{AccessTokenEnv: "tok-env", QuotaProject: "flag-proj"})
	if err != nil || creds.AccessToken != "tok-env" || creds.QuotaProject != "flag-proj" {
		t.Fatalf("explicit project precedence failed: %+v err=%v", creds, err)
	}

	creds, err = GetCredentials(context.Background(), Config{AccessTokenEnv: "tok-env"})
	if err != nil || creds.QuotaProject != "env-colab-proj" {
		t.Fatalf("COLAB_QUOTA_PROJECT precedence failed: %+v err=%v", creds, err)
	}

	t.Setenv("COLAB_QUOTA_PROJECT", "")
	creds, err = GetCredentials(context.Background(), Config{AccessTokenEnv: "tok-env"})
	if err != nil || creds.QuotaProject != "env-gcp-proj" {
		t.Fatalf("GOOGLE_CLOUD_PROJECT precedence failed: %+v err=%v", creds, err)
	}
}

func TestGetCredentialsCacheAndRefresh(t *testing.T) {
	t.Setenv("COLAB_QUOTA_PROJECT", "")
	t.Setenv("GOOGLE_CLOUD_PROJECT", "")
	cache := filepath.Join(t.TempDir(), "token.json")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "refreshed-tok",
			"expires_in":   3600,
		})
	}))
	defer srv.Close()

	if err := writeCachedToken(cache, cachedToken{
		AccessToken: "fresh-tok", QuotaProject: "cached-proj", Expiry: time.Now().Add(10 * time.Minute),
	}); err != nil {
		t.Fatalf("writeCachedToken err: %v", err)
	}
	creds, err := GetCredentials(context.Background(), Config{TokenCachePath: cache, HTTPClient: srv.Client()})
	if err != nil || creds.AccessToken != "fresh-tok" || creds.QuotaProject != "cached-proj" {
		t.Fatalf("fresh cache read = (%+v, %v)", creds, err)
	}

	if err := writeCachedToken(cache, cachedToken{
		AccessToken: "old-tok", RefreshToken: "rt-1", ClientID: "cid-1",
		TokenURI: srv.URL, QuotaProject: "cached-proj", Expiry: time.Now().Add(-5 * time.Minute),
	}); err != nil {
		t.Fatalf("writeCachedToken expired err: %v", err)
	}
	creds, err = GetCredentials(context.Background(), Config{TokenCachePath: cache, HTTPClient: srv.Client()})
	if err != nil || creds.AccessToken != "refreshed-tok" {
		t.Fatalf("expired cache refresh = (%+v, %v)", creds, err)
	}
}

func TestDefaultADCPathResolution(t *testing.T) {
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "/tmp/gac.json")
	if got := defaultADCPath(); got != "/tmp/gac.json" {
		t.Fatalf("defaultADCPath GOOGLE_APPLICATION_CREDENTIALS = %q", got)
	}

	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")
	customCfg := filepath.Join(t.TempDir(), "gcloud-cfg")
	t.Setenv("CLOUDSDK_CONFIG", customCfg)
	if got, want := defaultADCPath(), filepath.Join(customCfg, "application_default_credentials.json"); got != want {
		t.Fatalf("defaultADCPath CLOUDSDK_CONFIG = %q, want %q", got, want)
	}
}

func TestOAuthCallbackMux(t *testing.T) {
	codeCh := make(chan string, 1)
	errCh := make(chan error, 1)
	mux := oauthCallbackMux("st-123", codeCh, errCh)

	reqBad := httptest.NewRequest(http.MethodGet, "/callback?state=wrong&code=abc", nil)
	recBad := httptest.NewRecorder()
	mux.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("state mismatch HTTP = %d, want 400", recBad.Code)
	}
	select {
	case <-errCh:
	default:
		t.Fatal("expected state mismatch error on errCh")
	}

	reqErr := httptest.NewRequest(http.MethodGet, "/callback?error=access_denied", nil)
	recErr := httptest.NewRecorder()
	mux.ServeHTTP(recErr, reqErr)
	if recErr.Code != http.StatusBadRequest {
		t.Fatalf("error param HTTP = %d, want 400", recErr.Code)
	}
	select {
	case <-errCh:
	default:
		t.Fatal("expected oauth error on errCh")
	}

	reqOK := httptest.NewRequest(http.MethodGet, "/callback?state=st-123&code=auth-code-9", nil)
	recOK := httptest.NewRecorder()
	mux.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK || !strings.Contains(recOK.Body.String(), "Signed in") {
		t.Fatalf("valid callback HTTP=%d body=%q", recOK.Code, recOK.Body.String())
	}
	if got := <-codeCh; got != "auth-code-9" {
		t.Fatalf("codeCh = %q, want auth-code-9", got)
	}
	_ = os.RemoveAll(t.TempDir())
}

func TestConfigureGcloudProject(t *testing.T) {
	t.Setenv("COLAB_QUOTA_PROJECT", "")
	t.Setenv("GOOGLE_CLOUD_PROJECT", "")

	var calls [][]string
	mockRun := func(_ context.Context, args ...string) (string, error) {
		calls = append(calls, append([]string(nil), args...))
		switch args[0] {
		case "config":
			return "(unset)", nil
		case "projects":
			return "auto-proj-123\n", nil
		default:
			return "", nil
		}
	}

	var out bytes.Buffer
	got := configureGcloudProject(context.Background(), mockRun, "", &out)
	if got != "auto-proj-123" || !strings.Contains(out.String(), "Configured quota project: auto-proj-123") {
		t.Fatalf("got=%q out=%q", got, out.String())
	}
	wantCalls := [][]string{
		{"config", "get-value", "core/project", "--quiet"},
		{"projects", "list", "--format=value(projectId)", "--limit=1", "--quiet"},
		{"auth", "application-default", "set-quota-project", "auto-proj-123", "--quiet"},
		{"services", "enable", "colaboratory.googleapis.com", "--project", "auto-proj-123", "--quiet"},
	}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("calls = %v, want %v", calls, wantCalls)
	}

	calls = nil
	out.Reset()
	emptyRun := func(_ context.Context, args ...string) (string, error) {
		calls = append(calls, args)
		return "", nil
	}
	if got := configureGcloudProject(context.Background(), emptyRun, "", &out); got != "" || !strings.Contains(out.String(), "No Google Cloud project found") {
		t.Fatalf("expected empty project hint, got=%q out=%q", got, out.String())
	}
}
