// token.go resolves, caches, and refreshes Google OAuth tokens and ADC credentials.
// Honest limits: token files use 0600 permissions under UserConfigDir/colabllm (no OS keychain).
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
	"time"
)

const (
	defaultGoogleAuthURI  = "https://accounts.google.com/o/oauth2/auth"
	defaultGoogleTokenURI = "https://oauth2.googleapis.com/token"
)

// ErrNotAuthenticated is returned when no env token, cache, or ADC exists.
var ErrNotAuthenticated = errors.New("not authenticated: run `colabllm login` or `gcloud auth application-default login` with colaboratory scope")

// Config configures token resolution and OAuth login without global state.
type Config struct {
	OAuthConfigPath, TokenCachePath, AccessTokenEnv string
	HTTPClient                                      *http.Client
}

type cachedToken struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	Expiry       time.Time `json:"expiry"`
	ClientID     string    `json:"client_id"`
	ClientSecret string    `json:"client_secret"`
	TokenURI     string    `json:"token_uri"`
}

type tokenEndpointResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	Error        string `json:"error"`
	ErrorDesc    string `json:"error_description"`
}

func defaultConfigDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locate user config dir: %w", err)
	}
	return filepath.Join(base, "colabllm"), nil
}

func tokenCachePath(cfg Config) (string, error) {
	if cfg.TokenCachePath != "" {
		return cfg.TokenCachePath, nil
	}
	dir, err := defaultConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "token.json"), nil
}

// GetAccessToken returns a valid bearer token from env, local cache, or Google ADC.
func GetAccessToken(ctx context.Context, cfg Config) (string, error) {
	if cfg.AccessTokenEnv != "" {
		return cfg.AccessTokenEnv, nil
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	if path, err := tokenCachePath(cfg); err == nil {
		if tok, ok, err := readOrRefreshCached(ctx, client, path); err != nil || ok {
			return tok, err
		}
	}
	if tok, ok, err := readADCToken(ctx, client); err != nil || ok {
		return tok, err
	}
	return "", ErrNotAuthenticated
}

func readOrRefreshCached(ctx context.Context, client *http.Client, path string) (string, bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false, nil
	}
	var c cachedToken
	if json.Unmarshal(raw, &c) != nil || c.AccessToken == "" {
		return "", false, nil
	}
	if time.Now().Add(60 * time.Second).Before(c.Expiry) {
		return c.AccessToken, true, nil
	}
	if c.RefreshToken == "" || c.ClientID == "" {
		return "", false, nil
	}
	resp, err := refreshWithToken(ctx, client, c.TokenURI, c.ClientID, c.ClientSecret, c.RefreshToken)
	if err != nil {
		return "", false, fmt.Errorf("refresh cached token (rerun `colabllm login`): %w", err)
	}
	c.AccessToken = resp.AccessToken
	if resp.RefreshToken != "" {
		c.RefreshToken = resp.RefreshToken
	}
	c.Expiry = time.Now().Add(time.Duration(resp.ExpiresIn) * time.Second)
	_ = writeCachedToken(path, c)
	return c.AccessToken, true, nil
}

func readADCToken(ctx context.Context, client *http.Client) (string, bool, error) {
	path := defaultADCPath()
	raw, err := os.ReadFile(path)
	if path == "" || err != nil {
		return "", false, nil
	}
	var adc cachedToken
	if json.Unmarshal(raw, &adc) != nil || adc.RefreshToken == "" || adc.ClientID == "" {
		return "", false, nil
	}
	resp, err := refreshWithToken(ctx, client, defaultGoogleTokenURI, adc.ClientID, adc.ClientSecret, adc.RefreshToken)
	if err != nil {
		return "", false, fmt.Errorf("refresh ADC from %s: %w", path, err)
	}
	return resp.AccessToken, true, nil
}

func defaultADCPath() string {
	if p := os.Getenv("GOOGLE_APPLICATION_CREDENTIALS"); p != "" {
		return p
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

func writeCachedToken(path string, tok cachedToken) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("create token dir: %w", err)
	}
	data, err := json.MarshalIndent(tok, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal token: %w", err)
	}
	return os.WriteFile(path, data, 0600)
}
