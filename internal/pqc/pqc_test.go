package pqc

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPQCHandshakeCertsAndAuth(t *testing.T) {
	dir := t.TempDir()
	caPath, caCert, caKey, err := EnsureLocalCA(dir)
	if err != nil {
		t.Fatalf("EnsureLocalCA: %v", err)
	}
	if caCert.SignatureAlgorithm != x509.ECDSAWithSHA384 || caKey.Curve != elliptic.P384() {
		t.Fatalf("CA must be ECDSA P-384 SHA-384, got %v / %v", caCert.SignatureAlgorithm, caKey.Curve)
	}
	leaf, err := IssueLoopbackLeaf(caCert, caKey)
	if err != nil {
		t.Fatalf("IssueLoopbackLeaf: %v", err)
	}
	parsedLeaf, _ := x509.ParseCertificate(leaf.Certificate[0])
	if parsedLeaf.PublicKey.(*ecdsa.PublicKey).Curve != elliptic.P384() || parsedLeaf.NotAfter.Sub(parsedLeaf.NotBefore) > 25*time.Hour {
		t.Fatalf("unexpected leaf curve or lifetime")
	}

	// Strictly require X25519MLKEM768 on server to prove PQC key exchange is negotiated.
	srvCfg := ServerTLSConfig(leaf)
	srvCfg.CurvePreferences = []tls.CurveID{tls.X25519MLKEM768}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	srv.TLS = srvCfg
	srv.StartTLS()
	defer srv.Close()

	c := ClientHTTP("127.0.0.1", caPath, 5*time.Second)
	resp, err := c.Get(srv.URL)
	if err != nil {
		t.Fatalf("PQC GET failed: %v", err)
	}
	resp.Body.Close()
	if resp.TLS.Version != tls.VersionTLS13 {
		t.Fatalf("expected TLS 1.3, got %x", resp.TLS.Version)
	}

	// Classical X25519-only client and TLS 1.2 client must both fail against strict X25519MLKEM768 TLS 1.3 server.
	classic := ClientHTTP("127.0.0.1", caPath, 5*time.Second)
	classic.Transport.(*http.Transport).TLSClientConfig.CurvePreferences = []tls.CurveID{tls.X25519}
	if r, err := classic.Get(srv.URL); err == nil {
		r.Body.Close()
		t.Fatal("expected classical-only client to fail against X25519MLKEM768 server")
	}
	old := ClientHTTP("127.0.0.1", caPath, 5*time.Second)
	old.Transport.(*http.Transport).TLSClientConfig.MinVersion = tls.VersionTLS12
	old.Transport.(*http.Transport).TLSClientConfig.MaxVersion = tls.VersionTLS12
	if r, err := old.Get(srv.URL); err == nil {
		r.Body.Close()
		t.Fatal("expected TLS 1.2 client to fail")
	}

	key, _ := NewAPIKey()
	if !strings.HasPrefix(key, "sk-colabllm-") || !VerifyBearer("Bearer "+key, key) || VerifyBearer("Bearer wrong", key) {
		t.Fatalf("VerifyBearer failed")
	}
	reqGood, _ := http.NewRequest("GET", "https://127.0.0.1:18100/v1", nil)
	reqGood.Header.Set("Origin", "http://localhost:3000")
	reqBad, _ := http.NewRequest("GET", "https://evil.com/v1", nil)
	if !IsLoopbackRequest(reqGood) || IsLoopbackRequest(reqBad) {
		t.Fatalf("IsLoopbackRequest failed")
	}
}
