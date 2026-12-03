// login.go runs loopback PKCE OAuth2 login using strictly the minimal colaboratory scope.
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
	"runtime"
	"time"
)

const colabScope = "https://www.googleapis.com/auth/colaboratory"

// NoOAuthConfigError indicates oauth.json was not found on disk.
type NoOAuthConfigError struct{ Path string }

func (e *NoOAuthConfigError) Error() string { return "OAuth client file not found at " + e.Path }

// Login authenticates via loopback PKCE S256 using the user's OAuth Desktop JSON.
func Login(ctx context.Context, cfg Config, out io.Writer) error {
	oauthPath := resolveOAuthPath(cfg)
	if oauthPath == "" {
		return &NoOAuthConfigError{Path: DefaultOAuthPath()}
	}
	cc, err := loadOAuthClientConfig(oauthPath)
	if err != nil {
		return err
	}
	state, verifier, err := newPKCE()
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(verifier))
	code, redirectURI, err := waitForCode(ctx, cc, state, base64.RawURLEncoding.EncodeToString(sum[:]), out)
	if err != nil {
		return err
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	form := url.Values{
		"code": {code}, "client_id": {cc.ClientID}, "redirect_uri": {redirectURI},
		"grant_type": {"authorization_code"}, "code_verifier": {verifier},
	}
	if cc.ClientSecret != "" {
		form.Set("client_secret", cc.ClientSecret)
	}
	tok, err := postTokenForm(ctx, client, cc.TokenURI, form)
	if err != nil {
		return fmt.Errorf("exchange code: %w", err)
	}
	cachePath := cfg.TokenCachePath
	if cachePath == "" {
		cachePath = DefaultTokenPath()
	}
	qp := resolveQuotaProject(cfg.QuotaProject, "", cc.ProjectID)
	exp := time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second)
	if err := writeCachedToken(cachePath, cachedToken{tok.AccessToken, tok.RefreshToken, exp, cc.ClientID, cc.ClientSecret, cc.TokenURI, qp}); err != nil {
		return err
	}
	fmt.Fprintf(out, "Signed in (token cached at %s)\n", cachePath)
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

func callbackMux(state string, codeCh chan<- string, errCh chan<- error) http.Handler {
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
			errCh <- errors.New("oauth invalid state or missing code")
			return
		}
		_, _ = io.WriteString(w, "Signed in. Return to your terminal.\n")
		codeCh <- q.Get("code")
	})
	return mux
}

func waitForCode(ctx context.Context, cc oauthClientConfig, state, challenge string, out io.Writer) (string, string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", fmt.Errorf("listen callback: %w", err)
	}
	defer ln.Close()
	redirectURI := fmt.Sprintf("http://%s/callback", ln.Addr().String())
	codeCh, errCh := make(chan string, 1), make(chan error, 1)
	srv := &http.Server{Handler: callbackMux(state, codeCh, errCh)}
	go func() {
		if e := srv.Serve(ln); e != nil && !errors.Is(e, http.ErrServerClosed) {
			errCh <- e
		}
	}()
	defer srv.Close()
	authURL := cc.AuthURI + "?" + url.Values{
		"client_id": {cc.ClientID}, "redirect_uri": {redirectURI}, "response_type": {"code"},
		"scope": {colabScope}, "state": {state}, "code_challenge": {challenge},
		"code_challenge_method": {"S256"}, "access_type": {"offline"}, "prompt": {"consent"},
	}.Encode()
	fmt.Fprintf(out, "Opening browser for Google sign-in:\n%s\n", authURL)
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
