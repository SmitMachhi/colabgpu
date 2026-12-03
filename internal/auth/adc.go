// adc.go resolves Google Application Default Credentials and exchanges OAuth2 refresh/auth tokens.
package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func readADCToken(ctx context.Context, client *http.Client, explicitProj string) (Credentials, bool, error) {
	path := defaultADCPath()
	raw, err := os.ReadFile(path)
	if path == "" || err != nil {
		return Credentials{}, false, nil
	}
	var adc cachedToken
	if json.Unmarshal(raw, &adc) != nil || adc.RefreshToken == "" || adc.ClientID == "" {
		return Credentials{}, false, nil
	}
	resp, err := refreshWithToken(ctx, client, defaultGoogleTokenURI, adc.ClientID, adc.ClientSecret, adc.RefreshToken)
	if err != nil {
		return Credentials{}, false, fmt.Errorf("refresh ADC from %s: %w", path, err)
	}
	return Credentials{resp.AccessToken, resolveQuotaProject(explicitProj, adc.QuotaProject)}, true, nil
}

func defaultADCPath() string {
	if p := os.Getenv("GOOGLE_APPLICATION_CREDENTIALS"); p != "" {
		return p
	}
	if cfgDir := os.Getenv("CLOUDSDK_CONFIG"); cfgDir != "" {
		return filepath.Join(cfgDir, "application_default_credentials.json")
	}
	if runtime.GOOS == "windows" {
		if appData := os.Getenv("APPDATA"); appData != "" {
			return filepath.Join(appData, "gcloud", "application_default_credentials.json")
		}
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".config", "gcloud", "application_default_credentials.json")
	}
	return ""
}

func resolveOAuthConfigPath(cfg Config) (string, bool) {
	candidates := []string{cfg.OAuthConfigPath, os.Getenv("COLABLLM_OAUTH_CONFIG")}
	if dir, err := defaultConfigDir(); err == nil {
		candidates = append(candidates, filepath.Join(dir, "oauth.json"))
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); p != "" && err == nil && !info.IsDir() {
			return p, true
		}
	}
	return "", false
}

func loadOAuthClientConfig(path string) (oauthClientConfig, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return oauthClientConfig{}, fmt.Errorf("read OAuth config %s: %w", path, err)
	}
	var parsed struct {
		Installed *oauthClientConfig `json:"installed"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return oauthClientConfig{}, fmt.Errorf("parse OAuth config %s: %w", path, err)
	}
	if parsed.Installed == nil || parsed.Installed.ClientID == "" {
		return oauthClientConfig{}, fmt.Errorf("OAuth config %s missing installed.client_id", path)
	}
	cc := *parsed.Installed
	if cc.AuthURI == "" {
		cc.AuthURI = defaultGoogleAuthURI
	}
	if cc.TokenURI == "" {
		cc.TokenURI = defaultGoogleTokenURI
	}
	return cc, nil
}

func refreshWithToken(ctx context.Context, client *http.Client, tokenURI, clientID, secret, refresh string) (tokenEndpointResponse, error) {
	if tokenURI == "" {
		tokenURI = defaultGoogleTokenURI
	}
	form := url.Values{"client_id": {clientID}, "refresh_token": {refresh}, "grant_type": {"refresh_token"}}
	if secret != "" {
		form.Set("client_secret", secret)
	}
	return postTokenForm(ctx, client, tokenURI, form)
}

func postTokenForm(ctx context.Context, client *http.Client, tokenURI string, form url.Values) (tokenEndpointResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return tokenEndpointResponse{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return tokenEndpointResponse{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return tokenEndpointResponse{}, fmt.Errorf("read token response: %w", err)
	}
	var parsed tokenEndpointResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return tokenEndpointResponse{}, fmt.Errorf("decode token response (HTTP %d): %w", resp.StatusCode, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || parsed.Error != "" {
		return tokenEndpointResponse{}, fmt.Errorf("token endpoint error: %s %s (HTTP %d)", parsed.Error, parsed.ErrorDesc, resp.StatusCode)
	}
	if parsed.AccessToken == "" {
		return tokenEndpointResponse{}, errors.New("token endpoint returned empty access_token")
	}
	return parsed, nil
}
