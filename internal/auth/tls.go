// tls.go builds post-quantum TLS 1.3 HTTP transports honoring system CAs and SSL_CERT_FILE.
package auth

import (
	"crypto/tls"
	"net/http"
	"time"

	"github.com/SmitMachhi/colabllm/internal/pqc"
)

// NewTLSConfig loads OS trust store + SSL_CERT_FILE with TLS 1.3 and X25519MLKEM768.
func NewTLSConfig(serverName string) *tls.Config {
	return pqc.ClientTLSConfig(serverName, "")
}

// NewTransport clones http.DefaultTransport with PQC TLS 1.3 roots.
func NewTransport() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = NewTLSConfig("")
	return tr
}

// NewHTTPClient returns an HTTPS client honoring HTTP(S)_PROXY, SSL_CERT_FILE, and PQC TLS 1.3.
func NewHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: NewTransport()}
}
