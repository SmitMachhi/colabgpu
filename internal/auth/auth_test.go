package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGetCredentialsAndRefresh(t *testing.T) {
	t.Setenv("COLAB_QUOTA_PROJECT", "")
	t.Setenv("GOOGLE_CLOUD_PROJECT", "")
	tmp := t.TempDir()
	oauthFile := filepath.Join(tmp, "oauth.json")
	_ = os.WriteFile(oauthFile, []byte(`{"installed":{"client_id":"cid-1","project_id":"proj-from-oauth"}}`), 0600)
	cache := filepath.Join(tmp, "token.json")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "new-tok", "expires_in": 3600})
	}))
	defer srv.Close()

	creds, err := GetCredentials(context.Background(), Config{AccessTokenEnv: "env-tok", OAuthConfigPath: oauthFile})
	if err != nil || creds.AccessToken != "env-tok" || creds.QuotaProject != "proj-from-oauth" {
		t.Fatalf("env creds = (%+v, %v)", creds, err)
	}

	_ = writeCachedToken(cache, cachedToken{
		AccessToken: "stale", RefreshToken: "rt-1", ClientID: "cid-1",
		TokenURI: srv.URL, Expiry: time.Now().Add(-1 * time.Minute),
	})
	creds, err = GetCredentials(context.Background(), Config{TokenCachePath: cache, OAuthConfigPath: oauthFile, HTTPClient: srv.Client()})
	if err != nil || creds.AccessToken != "new-tok" || creds.QuotaProject != "proj-from-oauth" {
		t.Fatalf("refreshed creds = (%+v, %v)", creds, err)
	}
}

func TestImportOAuthJSONAndCallback(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "client_secret.json")
	dest := filepath.Join(tmp, "sub", "oauth.json")
	_ = os.WriteFile(src, []byte(`{"installed":{"client_id":"abc.apps.googleusercontent.com","project_id":"p1"}}`), 0600)
	if err := ImportOAuthJSON(`"`+src+`"`, dest); err != nil {
		t.Fatalf("ImportOAuthJSON err: %v", err)
	}
	if _, err := loadOAuthClientConfig(dest); err != nil {
		t.Fatalf("imported file invalid: %v", err)
	}

	codeCh, errCh := make(chan string, 1), make(chan error, 1)
	mux := callbackMux("st-1", codeCh, errCh)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/callback?state=bad&code=x", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on CSRF mismatch, got %d", rec.Code)
	}
	<-errCh

	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/callback?state=st-1&code=ok-code", nil))
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), "Signed in") {
		t.Fatalf("valid callback = (%d, %q)", rec2.Code, rec2.Body.String())
	}
	if <-codeCh != "ok-code" {
		t.Fatal("expected ok-code")
	}
}
