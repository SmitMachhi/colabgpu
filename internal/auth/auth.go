// auth.go resolves, caches, and refreshes Google OAuth2 tokens and ADC credentials with quota project support.
// Honest limits: token files use 0600 permissions under UserConfigDir/colabllm (no OS keychain).
package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	defaultGoogleAuthURI  = "https://accounts.google.com/o/oauth2/auth"
	defaultGoogleTokenURI = "https://oauth2.googleapis.com/token"
)

// ErrNotAuthenticated is returned when no env token, cache, or ADC exists.
var ErrNotAuthenticated = errors.New("not signed in (run: colabllm login)")

// Credentials carries a valid Google OAuth2 bearer token and optional billing quota project.
type Credentials struct {
	AccessToken, QuotaProject string
}

// Config configures token resolution and OAuth login without global state.
type Config struct {
	OAuthConfigPath, TokenCachePath, AccessTokenEnv, QuotaProject string
	HTTPClient                                                    *http.Client
}

type cachedToken struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	Expiry       time.Time `json:"expiry"`
	ClientID     string    `json:"client_id"`
	ClientSecret string    `json:"client_secret"`
	TokenURI     string    `json:"token_uri"`
	QuotaProject string    `json:"quota_project_id"`
}

type tokenEndpointResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	Error        string `json:"error"`
	ErrorDesc    string `json:"error_description"`
}

// GetCredentials returns a valid bearer token and quota project from env, cache, or Google ADC.
func GetCredentials(ctx context.Context, cfg Config) (Credentials, error) {
	if cfg.AccessTokenEnv != "" {
		return Credentials{cfg.AccessTokenEnv, resolveQuotaProject(cfg.QuotaProject, "")}, nil
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	if path, err := tokenCachePath(cfg); err == nil {
		if creds, ok, err := readOrRefreshCached(ctx, client, cfg.QuotaProject, path); err != nil || ok {
			return creds, err
		}
	}
	if creds, ok, err := readADCToken(ctx, client, cfg.QuotaProject); err != nil || ok {
		return creds, err
	}
	return Credentials{}, ErrNotAuthenticated
}

func resolveQuotaProject(explicit, fallback string) string {
	for _, v := range []string{explicit, os.Getenv("COLAB_QUOTA_PROJECT"), os.Getenv("GOOGLE_CLOUD_PROJECT"), fallback} {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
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

func readOrRefreshCached(ctx context.Context, client *http.Client, explicitProj, path string) (Credentials, bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Credentials{}, false, nil
	}
	var c cachedToken
	if json.Unmarshal(raw, &c) != nil || c.AccessToken == "" {
		return Credentials{}, false, nil
	}
	qp := resolveQuotaProject(explicitProj, c.QuotaProject)
	if time.Now().Add(60 * time.Second).Before(c.Expiry) {
		return Credentials{c.AccessToken, qp}, true, nil
	}
	if c.RefreshToken == "" || c.ClientID == "" {
		return Credentials{}, false, nil
	}
	resp, err := refreshWithToken(ctx, client, c.TokenURI, c.ClientID, c.ClientSecret, c.RefreshToken)
	if err != nil {
		return Credentials{}, false, fmt.Errorf("refresh cached token (rerun `colabllm login`): %w", err)
	}
	c.AccessToken, c.QuotaProject = resp.AccessToken, qp
	if resp.RefreshToken != "" {
		c.RefreshToken = resp.RefreshToken
	}
	c.Expiry = time.Now().Add(time.Duration(resp.ExpiresIn) * time.Second)
	_ = writeCachedToken(path, c)
	return Credentials{c.AccessToken, qp}, true, nil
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
