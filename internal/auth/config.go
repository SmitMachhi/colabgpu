// config.go resolves and imports the user's Google OAuth Desktop JSON file.
package auth

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type oauthClientConfig struct {
	ClientID     string `json:"client_id"`
	ProjectID    string `json:"project_id"`
	ClientSecret string `json:"client_secret"`
	AuthURI      string `json:"auth_uri"`
	TokenURI     string `json:"token_uri"`
}

// ImportOAuthJSON copies and validates a user's Desktop OAuth JSON into destPath.
func ImportOAuthJSON(srcPath, destPath string) error {
	clean := strings.Trim(strings.TrimSpace(srcPath), `"'`)
	if _, err := loadOAuthClientConfig(clean); err != nil {
		return err
	}
	raw, err := os.ReadFile(clean)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0700); err != nil {
		return err
	}
	return os.WriteFile(destPath, raw, 0600)
}

func legacyPath(name string) string {
	base, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, "colabllm", name)
}

func isUserADC(path string) bool {
	if path == "" {
		return false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var hdr struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(raw, &hdr) == nil && hdr.Type == "authorized_user"
}

// Logout removes cached tokens and user ADC (plus oauth.json, CA, and caches on fullReset).
func Logout(fullReset bool) ([]string, error) {
	targets := []string{defaultTokenPath(), legacyPath("token.json")}
	if adc := ADCPath(); isUserADC(adc) {
		targets = append(targets, adc)
	}
	if fullReset {
		targets = append(targets, DefaultOAuthPath(), legacyPath("oauth.json"))
		for _, name := range []string{"session.json", "bench.json", "hf-cache.json", "ca.pem", "ca.key"} {
			targets = append(targets, filepath.Join(DefaultDir(), name))
		}
	}
	var removed []string
	for _, p := range targets {
		if p == "" {
			continue
		}
		if err := os.Remove(p); err == nil {
			removed = append(removed, p)
		} else if !os.IsNotExist(err) {
			return removed, err
		}
	}
	return removed, nil
}

func readTokenFile(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) && path == defaultTokenPath() {
		if legacy := legacyPath("token.json"); legacy != "" {
			return os.ReadFile(legacy)
		}
	}
	return raw, err
}

func colabCLIOAuthPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".colab-cli-oauth-config.json")
}

func resolveOAuthPath(cfg Config) string {
	candidates := []string{
		cfg.OAuthConfigPath,
		os.Getenv("COLABGPU_OAUTH_CONFIG"),
		os.Getenv("COLABLLM_OAUTH_CONFIG"),
		DefaultOAuthPath(),
		legacyPath("oauth.json"),
		colabCLIOAuthPath(),
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); p != "" && err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

func loadOAuthClientConfig(path string) (oauthClientConfig, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return oauthClientConfig{}, fmt.Errorf("read %s: %w", path, err)
	}
	var parsed struct {
		Installed *oauthClientConfig `json:"installed"`
		ClientID  string             `json:"client_id"`
		ProjectID string             `json:"project_id"`
		Secret    string             `json:"client_secret"`
		AuthURI   string             `json:"auth_uri"`
		TokenURI  string             `json:"token_uri"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return oauthClientConfig{}, fmt.Errorf("parse %s: %w", path, err)
	}
	var cc oauthClientConfig
	switch {
	case parsed.Installed != nil && parsed.Installed.ClientID != "":
		cc = *parsed.Installed
	case parsed.ClientID != "":
		cc = oauthClientConfig{ClientID: parsed.ClientID, ProjectID: parsed.ProjectID, ClientSecret: parsed.Secret, AuthURI: parsed.AuthURI, TokenURI: parsed.TokenURI}
	default:
		return oauthClientConfig{}, fmt.Errorf("%s missing client_id", path)
	}
	if cc.AuthURI == "" {
		cc.AuthURI = defaultGoogleAuthURI
	}
	if cc.TokenURI == "" {
		cc.TokenURI = defaultGoogleTokenURI
	}
	return cc, nil
}
