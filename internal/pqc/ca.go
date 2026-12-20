// ca.go generates local CNSA-aligned ECDSA P-384 + SHA-384 root CAs and 24h loopback leaf certs.
package pqc

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var caMu sync.Mutex

// EnsureLocalCA loads or generates a CNSA-aligned ECDSA P-384 SHA-384 CA in dir.
func EnsureLocalCA(dir string) (caPath string, cert *x509.Certificate, key *ecdsa.PrivateKey, err error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", nil, nil, errors.New("CA directory is required")
	}
	caMu.Lock()
	defer caMu.Unlock()
	caPath = filepath.Join(dir, "ca.pem")
	keyPath := filepath.Join(dir, "ca.key")
	if cert, key, err = loadCA(caPath, keyPath); err == nil {
		return caPath, cert, key, nil
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", nil, nil, err
	}
	if key, err = ecdsa.GenerateKey(elliptic.P384(), rand.Reader); err != nil {
		return "", nil, nil, err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	now := time.Now().Add(-time.Minute)
	tmpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "colabgpu local PQC CA"},
		NotBefore: now, NotAfter: now.Add(365 * 24 * time.Hour),
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign, BasicConstraintsValid: true, IsCA: true,
		SignatureAlgorithm: x509.ECDSAWithSHA384,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return "", nil, nil, err
	}
	cert, err = x509.ParseCertificate(der)
	if err != nil {
		return "", nil, nil, err
	}
	if err = writeCAFiles(caPath, keyPath, der, key); err != nil {
		return "", nil, nil, err
	}
	return caPath, cert, key, nil
}

// IssueLoopbackLeaf mints an ephemeral 24-hour ECDSA P-384 SHA-384 cert for 127.0.0.1/localhost.
func IssueLoopbackLeaf(caCert *x509.Certificate, caKey *ecdsa.PrivateKey) (tls.Certificate, error) {
	leafKey, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	now := time.Now().Add(-time.Minute)
	tmpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "127.0.0.1"},
		NotBefore: now, NotAfter: now.Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}, DNSNames: []string{"localhost"},
		SignatureAlgorithm: x509.ECDSAWithSHA384,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der, caCert.Raw}, PrivateKey: leafKey}, nil
}

func loadCA(caPath, keyPath string) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	certPEM, err := os.ReadFile(caPath)
	if err != nil {
		return nil, nil, err
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, nil, err
	}
	cb, _ := pem.Decode(certPEM)
	kb, _ := pem.Decode(keyPEM)
	if cb == nil || kb == nil {
		return nil, nil, fmt.Errorf("invalid CA PEM")
	}
	cert, err := x509.ParseCertificate(cb.Bytes)
	if err != nil || time.Until(cert.NotAfter) < 30*24*time.Hour {
		return nil, nil, fmt.Errorf("expired or invalid CA")
	}
	key, err := x509.ParseECPrivateKey(kb.Bytes)
	if err != nil {
		return nil, nil, err
	}
	return cert, key, nil
}

func writeCAFiles(caPath, keyPath string, der []byte, key *ecdsa.PrivateKey) error {
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	cPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	kPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb})
	if err := writeFileAtomic(keyPath, kPEM, 0600); err != nil {
		return err
	}
	return writeFileAtomic(caPath, cPEM, 0644)
}

func writeFileAtomic(dst string, data []byte, perm os.FileMode) error {
	tmp := fmt.Sprintf("%s.tmp.%d.%d", dst, os.Getpid(), time.Now().UnixNano())
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return os.WriteFile(dst, data, perm)
	}
	return nil
}
