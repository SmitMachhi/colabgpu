// tls.go builds HTTP transports honoring system CAs plus SSL_CERT_FILE.
package auth

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"os"
	"strings"
	"time"
)

// NewTLSConfig loads the OS trust store and appends SSL_CERT_FILE PEM if set.
func NewTLSConfig(serverName string) *tls.Config {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if p := strings.TrimSpace(os.Getenv("SSL_CERT_FILE")); p != "" {
		if pem, err := os.ReadFile(p); err == nil {
			_ = pool.AppendCertsFromPEM(pem)
		}
	}
	return &tls.Config{RootCAs: pool, ServerName: serverName}
}

// NewTransport clones http.DefaultTransport with env-aware TLS roots.
func NewTransport() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = NewTLSConfig("")
	return tr
}

// NewHTTPClient returns an HTTP client honoring HTTP(S)_PROXY and SSL_CERT_FILE.
func NewHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: NewTransport()}
}
