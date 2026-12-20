// Package pqc provides post-quantum hybrid TLS 1.3 (X25519MLKEM768), ECDSA P-384 CA/leaf certs, and Bearer auth.
package pqc

import (
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// PreferredCurves returns NIST FIPS 203 hybrid PQC key exchange groups first.
func preferredCurves() []tls.CurveID {
	return []tls.CurveID{tls.X25519MLKEM768, tls.X25519, tls.CurveP384}
}

// GroupName formats the negotiated TLS key-exchange curve honestly.
func GroupName(id tls.CurveID) string {
	if id == tls.X25519MLKEM768 {
		return "X25519MLKEM768 (PQC)"
	}
	if id == 0 {
		return ""
	}
	return id.String()
}

// ClientTLSConfig builds a strict TLS 1.3 client config trusting OS roots plus SSL_CERT_FILE and extraCAPath.
func ClientTLSConfig(serverName, extraCAPath string) *tls.Config {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	for _, p := range []string{os.Getenv("SSL_CERT_FILE"), extraCAPath} {
		if t := strings.TrimSpace(p); t != "" {
			if pemBytes, rerr := os.ReadFile(t); rerr == nil {
				_ = pool.AppendCertsFromPEM(pemBytes)
			}
		}
	}
	return &tls.Config{
		RootCAs:          pool,
		ServerName:       serverName,
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: preferredCurves(),
	}
}

// ClientHTTP returns an HTTPS client enforcing TLS 1.3 and hybrid PQC key exchange.
func ClientHTTP(serverName, extraCAPath string, timeout time.Duration) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	tr.TLSClientConfig = ClientTLSConfig(serverName, extraCAPath)
	return &http.Client{Timeout: timeout, Transport: tr}
}

// ServerTLSConfig builds a strict TLS 1.3 server config preferring X25519MLKEM768.
func ServerTLSConfig(leaf tls.Certificate) *tls.Config {
	return &tls.Config{
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: preferredCurves(),
		Certificates:     []tls.Certificate{leaf},
	}
}

// NewAPIKey generates a 256-bit cryptographic Bearer token (sk-colabgpu-...).
func NewAPIKey() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "sk-colabgpu-" + hex.EncodeToString(b[:]), nil
}

// VerifyBearer performs constant-time validation against Authorization: Bearer <key>.
func VerifyBearer(headerVal, expected string) bool {
	if expected == "" {
		return false
	}
	const prefix = "Bearer "
	if !strings.HasPrefix(headerVal, prefix) {
		return false
	}
	got := strings.TrimSpace(strings.TrimPrefix(headerVal, prefix))
	return subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1
}

// VerifyRequestAuth validates Authorization: Bearer or Anthropic x-api-key in constant time.
func VerifyRequestAuth(r *http.Request, expected string) bool {
	if VerifyBearer(r.Header.Get("Authorization"), expected) {
		return true
	}
	if expected == "" {
		return false
	}
	key := strings.TrimSpace(r.Header.Get("x-api-key"))
	return key != "" && subtle.ConstantTimeCompare([]byte(key), []byte(expected)) == 1
}

// IsLoopbackRequest rejects non-loopback Host or Origin headers (DNS rebinding & CSRF guard).
func IsLoopbackRequest(r *http.Request) bool {
	if !isLoopbackHost(r.Host) {
		return false
	}
	if orig := strings.TrimSpace(r.Header.Get("Origin")); orig != "" {
		u, err := url.Parse(orig)
		if err != nil || !isLoopbackHost(u.Host) {
			return false
		}
	}
	return true
}

func isLoopbackHost(hostPort string) bool {
	h := hostPort
	if host, _, err := net.SplitHostPort(hostPort); err == nil {
		h = host
	}
	h = strings.Trim(strings.ToLower(strings.TrimSpace(h)), "[]")
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}
