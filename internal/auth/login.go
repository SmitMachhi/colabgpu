// login.go runs loopback PKCE OAuth2 login or delegates interactively to `gcloud auth application-default login`.
// Honest limits: no bundled client secrets; uses user's OAuth JSON or official gcloud ADC login.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

const colabScopes = "openid https://www.googleapis.com/auth/userinfo.email https://www.googleapis.com/auth/colaboratory"

// NoOAuthConfigError reports when neither an OAuth Desktop JSON nor `gcloud` is configured.
type NoOAuthConfigError struct {
	Path      string
	HasGcloud bool
}

func (e *NoOAuthConfigError) Error() string {
	return "no Google login config found at " + e.Path
}

type oauthClientConfig struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	AuthURI      string `json:"auth_uri"`
	TokenURI     string `json:"token_uri"`
}

// Login authenticates via user OAuth Desktop JSON (loopback PKCE S256) or `gcloud`.
func Login(ctx context.Context, cfg Config, in io.Reader, out, errOut io.Writer) error {
	oauthPath, ok := resolveOAuthConfigPath(cfg)
	if !ok {
		if gcloud, err := exec.LookPath("gcloud"); err == nil {
			scopes := "openid,https://www.googleapis.com/auth/userinfo.email,https://www.googleapis.com/auth/colaboratory"
			cmd := exec.CommandContext(ctx, gcloud, "auth", "application-default", "login", "--scopes="+scopes)
			cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, errOut
			return cmd.Run()
		}
		dir, _ := defaultConfigDir()
		return &NoOAuthConfigError{Path: filepath.Join(dir, "oauth.json"), HasGcloud: false}
	}
	return loginWithOAuthJSON(ctx, cfg, oauthPath, out)
}

func loginWithOAuthJSON(ctx context.Context, cfg Config, oauthPath string, out io.Writer) error {
	cc, err := loadOAuthClientConfig(oauthPath)
	if err != nil {
		return err
	}
	state, verifier, err := newPKCE()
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
	form := url.Values{"code": {code}, "client_id": {cc.ClientID}, "redirect_uri": {redirectURI}, "grant_type": {"authorization_code"}, "code_verifier": {verifier}}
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
	qp := resolveQuotaProject(cfg.QuotaProject, "")
	exp := time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second)
	if err := writeCachedToken(cachePath, cachedToken{tok.AccessToken, tok.RefreshToken, exp, cc.ClientID, cc.ClientSecret, cc.TokenURI, qp}); err != nil {
		return err
	}
	fmt.Fprintf(out, "Token saved to %s\n", cachePath)
	return nil
}

func newPKCE() (state, verifier string, err error) {
	b1, b2 := make([]byte, 24), make([]byte, 32)
	if _, err = rand.Read(b1); err != nil {
		return "", "", err
	}
	if _, err = rand.Read(b2); err != nil {
		return "", "", err
	}
	return base64.RawURLEncoding.EncodeToString(b1), base64.RawURLEncoding.EncodeToString(b2), nil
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
		_, _ = io.WriteString(w, "Signed in. You can close this tab and return to your terminal.\n")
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
	authURL := cc.AuthURI + "?" + url.Values{
		"client_id": {cc.ClientID}, "redirect_uri": {redirectURI}, "response_type": {"code"},
		"scope": {colabScopes}, "state": {state}, "code_challenge": {challenge},
		"code_challenge_method": {"S256"}, "access_type": {"offline"}, "prompt": {"consent"},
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
