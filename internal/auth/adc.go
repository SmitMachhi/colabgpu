// adc.go reads Google Cloud Application Default Credentials and runs verified gcloud login.
package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const gcloudScopes = "openid,https://www.googleapis.com/auth/cloud-platform,https://www.googleapis.com/auth/userinfo.email,https://www.googleapis.com/auth/colaboratory"

type adcFile struct {
	Type         string `json:"type"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RefreshToken string `json:"refresh_token"`
	QuotaProject string `json:"quota_project_id"`
	TokenURI     string `json:"token_uri"`
}

// HasGcloud reports whether Google Cloud CLI is installed on PATH.
func HasGcloud() bool {
	_, err := exec.LookPath("gcloud")
	return err == nil
}

// ADCPath returns the active Google Application Default Credentials JSON path.
func ADCPath() string {
	if p := strings.TrimSpace(os.Getenv("GOOGLE_APPLICATION_CREDENTIALS")); p != "" {
		return p
	}
	if runtime.GOOS == "windows" {
		if base, err := os.UserConfigDir(); err == nil {
			return filepath.Join(base, "gcloud", "application_default_credentials.json")
		}
		return ""
	}
	if cfgDir := strings.TrimSpace(os.Getenv("CLOUDSDK_CONFIG")); cfgDir != "" {
		return filepath.Join(cfgDir, "application_default_credentials.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "gcloud", "application_default_credentials.json")
}

func credentialsFromADC(ctx context.Context, client *http.Client, cfg Config, oauthProj string) (Credentials, error) {
	path := ADCPath()
	if path == "" {
		return Credentials{}, ErrNotAuthenticated
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Credentials{}, ErrNotAuthenticated
	}
	var adc adcFile
	if json.Unmarshal(raw, &adc) != nil || adc.Type != "authorized_user" || adc.RefreshToken == "" || adc.ClientID == "" {
		return Credentials{}, ErrNotAuthenticated
	}
	uri := strings.TrimSpace(adc.TokenURI)
	if uri == "" {
		uri = defaultGoogleTokenURI
	}
	form := url.Values{"client_id": {adc.ClientID}, "refresh_token": {adc.RefreshToken}, "grant_type": {"refresh_token"}}
	if adc.ClientSecret != "" {
		form.Set("client_secret", adc.ClientSecret)
	}
	resp, err := postTokenForm(ctx, client, uri, form)
	if err != nil {
		return Credentials{}, fmt.Errorf("refresh gcloud ADC (rerun `colabgpu login --adc`): %w", err)
	}
	qp := resolveQuotaProject(cfg.QuotaProject, adc.QuotaProject, oauthProj)
	cachePath := cfg.TokenCachePath
	if cachePath == "" {
		cachePath = defaultTokenPath()
	}
	exp := time.Now().Add(time.Duration(resp.ExpiresIn) * time.Second)
	_ = writeCachedToken(cachePath, cachedToken{resp.AccessToken, adc.RefreshToken, exp, adc.ClientID, adc.ClientSecret, uri, qp})
	return Credentials{AccessToken: resp.AccessToken, QuotaProject: qp}, nil
}

// LoginWithGcloud runs verified Google Cloud SDK browser login with Colab scopes.
func LoginWithGcloud(ctx context.Context, project string, in io.Reader, out io.Writer) error {
	if !HasGcloud() {
		return fmt.Errorf("gcloud CLI not found on PATH")
	}
	cmd := exec.CommandContext(ctx, "gcloud", "auth", "application-default", "login", "--scopes="+gcloudScopes)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("gcloud ADC login: %w", err)
	}
	if p := strings.TrimSpace(project); p != "" {
		for _, args := range [][]string{
			{"services", "enable", "colaboratory.googleapis.com", "--project", p},
			{"auth", "application-default", "set-quota-project", p},
		} {
			c := exec.CommandContext(ctx, "gcloud", args...)
			c.Stdout, c.Stderr = out, out
			if err := c.Run(); err != nil {
				return fmt.Errorf("gcloud %s: %w", args[0], err)
			}
		}
	}
	return nil
}
