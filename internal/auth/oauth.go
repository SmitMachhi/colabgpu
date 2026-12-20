// Package auth resolves, caches, and refreshes Google OAuth2 tokens for the Colab API.
// Honest limits: token files use 0600 permissions under UserConfigDir/colabgpu (no OS keychain).
package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/pqc"
)

const (
	defaultGoogleAuthURI  = "https://accounts.google.com/o/oauth2/auth"
	defaultGoogleTokenURI = "https://oauth2.googleapis.com/token"
)

var ErrNotAuthenticated = errors.New("not signed in (run: colabgpu login)")

type Credentials struct {
	AccessToken  string
	QuotaProject string
}

type Config struct {
	OAuthConfigPath     string
	TokenCachePath      string
	AccessTokenEnv      string
	QuotaProject        string
	CRMBaseURL          string
	ServiceUsageBaseURL string
	HTTPClient          *http.Client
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

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	Error        string `json:"error"`
	ErrorDesc    string `json:"error_description"`
}

func DefaultDir() string {
	base, err := os.UserConfigDir()
	if err != nil {
		return "."
	}
	return filepath.Join(base, "colabgpu")
}

func DefaultOAuthPath() string { return filepath.Join(DefaultDir(), "oauth.json") }
func defaultTokenPath() string { return filepath.Join(DefaultDir(), "token.json") }

// NewHTTPClient returns an HTTPS client honoring HTTP(S)_PROXY, SSL_CERT_FILE, and PQC TLS 1.3.
func NewHTTPClient(timeout time.Duration) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	tr.TLSClientConfig = pqc.ClientTLSConfig("", "")
	return &http.Client{Timeout: timeout, Transport: tr}
}

// GetCredentials returns valid bearer credentials from env or token.json, refreshing if expired.
func GetCredentials(ctx context.Context, cfg Config) (Credentials, error) {
	oauthProj := readOAuthProjectID(resolveOAuthPath(cfg))
	if cfg.AccessTokenEnv != "" {
		return Credentials{cfg.AccessTokenEnv, resolveQuotaProject(cfg.QuotaProject, "", oauthProj)}, nil
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	path := cfg.TokenCachePath
	if path == "" {
		path = defaultTokenPath()
	}
	raw, err := readTokenFile(path)
	if err != nil {
		return credentialsFromADC(ctx, client, cfg, oauthProj)
	}
	var c cachedToken
	if json.Unmarshal(raw, &c) != nil || c.AccessToken == "" {
		return Credentials{}, ErrNotAuthenticated
	}
	qp := resolveQuotaProject(cfg.QuotaProject, c.QuotaProject, oauthProj)
	if time.Now().Add(60 * time.Second).Before(c.Expiry) {
		return Credentials{c.AccessToken, qp}, nil
	}
	if c.RefreshToken == "" || c.ClientID == "" {
		return Credentials{}, ErrNotAuthenticated
	}
	form := url.Values{"client_id": {c.ClientID}, "refresh_token": {c.RefreshToken}, "grant_type": {"refresh_token"}}
	if c.ClientSecret != "" {
		form.Set("client_secret", c.ClientSecret)
	}
	uri := c.TokenURI
	if uri == "" {
		uri = defaultGoogleTokenURI
	}
	resp, err := postTokenForm(ctx, client, uri, form)
	if err != nil {
		return Credentials{}, fmt.Errorf("refresh token (rerun `colabgpu login`): %w", err)
	}
	c.AccessToken, c.QuotaProject = resp.AccessToken, qp
	if resp.RefreshToken != "" {
		c.RefreshToken = resp.RefreshToken
	}
	c.Expiry = time.Now().Add(time.Duration(resp.ExpiresIn) * time.Second)
	_ = writeCachedToken(path, c)
	return Credentials{c.AccessToken, qp}, nil
}

func resolveQuotaProject(explicit, cached, oauthProj string) string {
	vals := []string{explicit, os.Getenv("COLAB_QUOTA_PROJECT"), os.Getenv("GOOGLE_CLOUD_PROJECT"), cached, oauthProj}
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func readOAuthProjectID(path string) string {
	if path == "" {
		return ""
	}
	cc, err := loadOAuthClientConfig(path)
	if err != nil {
		return ""
	}
	return cc.ProjectID
}

func postTokenForm(ctx context.Context, client *http.Client, tokenURI string, form url.Values) (tokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return tokenResponse{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return tokenResponse{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return tokenResponse{}, fmt.Errorf("read token response: %w", err)
	}
	var parsed tokenResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return tokenResponse{}, fmt.Errorf("decode token (HTTP %d): %w", resp.StatusCode, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || parsed.Error != "" {
		return tokenResponse{}, fmt.Errorf("token error: %s %s (HTTP %d)", parsed.Error, parsed.ErrorDesc, resp.StatusCode)
	}
	if parsed.AccessToken == "" {
		return tokenResponse{}, errors.New("empty access_token")
	}
	return parsed, nil
}

func writeCachedToken(path string, tok cachedToken) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(tok, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}
