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

func resolveOAuthPath(cfg Config) string {
	for _, p := range []string{cfg.OAuthConfigPath, os.Getenv("COLABLLM_OAUTH_CONFIG"), DefaultOAuthPath()} {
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
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return oauthClientConfig{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if parsed.Installed == nil || parsed.Installed.ClientID == "" {
		return oauthClientConfig{}, fmt.Errorf("%s missing installed.client_id", path)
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
