// login.go runs the loopback PKCE OAuth2 browser login flow for Google Colab.
// Honest limits: Google restricts the `colaboratory` scope on unapproved third-party apps.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

type oauthClientConfig struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	AuthURI      string `json:"auth_uri"`
	TokenURI     string `json:"token_uri"`
}

func resolveOAuthConfigPath(cfg Config) (string, error) {
	candidates := []string{cfg.OAuthConfigPath, os.Getenv("COLABLLM_OAUTH_CONFIG")}
	if dir, err := defaultConfigDir(); err == nil {
		candidates = append(candidates, filepath.Join(dir, "oauth.json"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".colab-cli-oauth-config.json"))
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); p != "" && err == nil && !info.IsDir() {
			return p, nil
		}
	}
	dir, _ := defaultConfigDir()
	return "", fmt.Errorf(
		"no OAuth client config found.\nSave a Google OAuth Desktop JSON to %s and rerun `colabllm login`,\nor run: gcloud auth application-default login --scopes=openid,https://www.googleapis.com/auth/cloud-platform,https://www.googleapis.com/auth/userinfo.email,https://www.googleapis.com/auth/colaboratory",
		filepath.Join(dir, "oauth.json"),
	)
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

func randomB64(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func oauthCallbackMux(state string, codeCh chan<- string, errCh chan<- error) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if e := q.Get("error"); e != "" {
			http.Error(w, "Auth failed: "+e, http.StatusBadRequest)
			errCh <- fmt.Errorf("oauth error: %s", e)
			return
		}
		if q.Get("state") != state || q.Get("code") == "" {
			http.Error(w, "Invalid state or missing code", http.StatusBadRequest)
			errCh <- errors.New("oauth callback invalid state or missing code")
			return
		}
		_, _ = io.WriteString(w, "colabllm login complete. Return to your terminal.\n")
		codeCh <- q.Get("code")
	})
	return mux
}

func waitForOAuthCode(ctx context.Context, cc oauthClientConfig, state, challenge string, out io.Writer) (string, string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", fmt.Errorf("start local callback listener: %w", err)
	}
	defer ln.Close()
	redirectURI := fmt.Sprintf("http://%s/callback", ln.Addr().String())
	codeCh, errCh := make(chan string, 1), make(chan error, 1)
	srv := &http.Server{Handler: oauthCallbackMux(state, codeCh, errCh)}
	go func() {
		if e := srv.Serve(ln); e != nil && !errors.Is(e, http.ErrServerClosed) {
			errCh <- e
		}
	}()
	defer srv.Close()

	scopes := "openid https://www.googleapis.com/auth/userinfo.email https://www.googleapis.com/auth/cloud-platform https://www.googleapis.com/auth/colaboratory"
	authURL := cc.AuthURI + "?" + url.Values{
		"client_id": {cc.ClientID}, "redirect_uri": {redirectURI},
		"response_type": {"code"}, "scope": {scopes}, "state": {state},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"},
		"access_type": {"offline"}, "prompt": {"consent"},
	}.Encode()
	fmt.Fprintf(out, "Opening browser for Google sign-in...\nIf needed, open:\n%s\n\n", authURL)
	openBrowser(authURL)

	select {
	case code := <-codeCh:
		return code, redirectURI, nil
	case cbErr := <-errCh:
		return "", "", cbErr
	case <-ctx.Done():
		return "", "", ctx.Err()
	case <-time.After(3 * time.Minute):
		return "", "", errors.New("login timed out after 3 minutes")
	}
}

func openBrowser(rawURL string) {
	cmds := map[string][]string{"windows": {"rundll32", "url.dll,FileProtocolHandler", rawURL}, "darwin": {"open", rawURL}}
	args, ok := cmds[runtime.GOOS]
	if !ok {
		args = []string{"xdg-open", rawURL}
	}
	_ = exec.Command(args[0], args[1:]...).Start()
}

// Login runs the browser-based OAuth2 PKCE flow and caches the token on disk.
func Login(ctx context.Context, cfg Config, out io.Writer) error {
	oauthPath, err := resolveOAuthConfigPath(cfg)
	if err != nil {
		return err
	}
	cc, err := loadOAuthClientConfig(oauthPath)
	if err != nil {
		return err
	}
	state, err := randomB64(24)
	if err != nil {
		return err
	}
	verifier, err := randomB64(32)
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(verifier))
	code, redirectURI, err := waitForOAuthCode(ctx, cc, state, base64.RawURLEncoding.EncodeToString(sum[:]), out)
	if err != nil {
		return err
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	form := url.Values{
		"code": {code}, "client_id": {cc.ClientID},
		"redirect_uri": {redirectURI}, "grant_type": {"authorization_code"}, "code_verifier": {verifier},
	}
	if cc.ClientSecret != "" {
		form.Set("client_secret", cc.ClientSecret)
	}
	tok, err := postTokenForm(ctx, client, cc.TokenURI, form)
	if err != nil {
		return fmt.Errorf("exchange code: %w", err)
	}
	cachePath, err := tokenCachePath(cfg)
	if err != nil {
		return err
	}
	cached := cachedToken{tok.AccessToken, tok.RefreshToken, time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second), cc.ClientID, cc.ClientSecret, cc.TokenURI}
	if err := writeCachedToken(cachePath, cached); err != nil {
		return err
	}
	fmt.Fprintf(out, "Token saved to %s\n", cachePath)
	return nil
}
