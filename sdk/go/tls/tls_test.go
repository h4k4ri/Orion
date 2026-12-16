package tls

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	cryptotls "crypto/tls"
)

type certificateFiles struct {
	caCert   string
	cert     string
	key      string
	caPEM    []byte
	certPEM  []byte
	keyPEM   []byte
	certPath string
}

func generateCertificates(t *testing.T) certificateFiles {
	t.Helper()
	dir := t.TempDir()

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "orion-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA cert: %v", err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate leaf key: %v", err)
	}
	leafTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "orion-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, caTemplate, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create leaf cert: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(leafKey)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}

	files := certificateFiles{
		caPEM:   pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
		certPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}),
		keyPEM:  pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
	}
	files.caCert = writeFile(t, dir, "ca.pem", files.caPEM)
	files.cert = writeFile(t, dir, "cert.pem", files.certPEM)
	files.key = writeFile(t, dir, "key.pem", files.keyPEM)
	files.certPath = filepath.Join(dir, "missing.pem")
	return files
}

func writeFile(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

func TestLoadServerConfigDefaults(t *testing.T) {
	files := generateCertificates(t)

	cfg, err := LoadServerConfig(Config{})
	if err != nil {
		t.Fatalf("load server config: %v", err)
	}
	if cfg.MinVersion != cryptotls.VersionTLS12 || cfg.ClientCAs != nil || len(cfg.Certificates) != 0 {
		t.Fatalf("unexpected default server config %+v", cfg)
	}

	cfg, err = LoadServerConfig(Config{MinVersion: cryptotls.VersionTLS13})
	if err != nil {
		t.Fatalf("load server config: %v", err)
	}
	if cfg.MinVersion != cryptotls.VersionTLS13 {
		t.Fatalf("expected TLS 1.3, got %d", cfg.MinVersion)
	}

	cfg, err = LoadServerConfig(Config{CaCertFile: files.caCert, ServerCertFile: files.cert, ServerKeyFile: files.key})
	if err != nil {
		t.Fatalf("load server config: %v", err)
	}
	if cfg.ClientCAs == nil || cfg.ClientAuth != cryptotls.RequireAndVerifyClientCert {
		t.Fatal("expected mutual TLS to be required")
	}
	if len(cfg.Certificates) != 1 {
		t.Fatalf("expected one server certificate, got %d", len(cfg.Certificates))
	}
}

func TestLoadServerConfigErrors(t *testing.T) {
	files := generateCertificates(t)
	invalidPEM := writeFile(t, t.TempDir(), "invalid.pem", []byte("not a certificate"))

	if _, err := LoadServerConfig(Config{CaCertFile: files.certPath}); err == nil {
		t.Fatal("expected error for missing CA file")
	}
	if _, err := LoadServerConfig(Config{CaCertFile: invalidPEM}); err == nil {
		t.Fatal("expected error for invalid CA PEM")
	}
	if _, err := LoadServerConfig(Config{ServerCertFile: files.cert, ServerKeyFile: files.certPath}); err == nil {
		t.Fatal("expected error for missing server key")
	}
}

func TestLoadClientConfig(t *testing.T) {
	files := generateCertificates(t)

	cfg, err := LoadClientConfig(Config{})
	if err != nil {
		t.Fatalf("load client config: %v", err)
	}
	if cfg.MinVersion != cryptotls.VersionTLS12 || cfg.RootCAs != nil || len(cfg.Certificates) != 0 {
		t.Fatalf("unexpected default client config %+v", cfg)
	}

	cfg, err = LoadClientConfig(Config{MinVersion: cryptotls.VersionTLS13, CaCertFile: files.caCert, ClientCertFile: files.cert, ClientKeyFile: files.key})
	if err != nil {
		t.Fatalf("load client config: %v", err)
	}
	if cfg.MinVersion != cryptotls.VersionTLS13 || cfg.RootCAs == nil || len(cfg.Certificates) != 1 {
		t.Fatalf("unexpected client config %+v", cfg)
	}
}

func TestLoadClientConfigErrors(t *testing.T) {
	files := generateCertificates(t)
	invalidPEM := writeFile(t, t.TempDir(), "invalid.pem", []byte("not a certificate"))

	if _, err := LoadClientConfig(Config{CaCertFile: files.certPath}); err == nil {
		t.Fatal("expected error for missing CA file")
	}
	if _, err := LoadClientConfig(Config{CaCertFile: invalidPEM}); err == nil {
		t.Fatal("expected error for invalid CA PEM")
	}
	if _, err := LoadClientConfig(Config{ClientCertFile: files.cert, ClientKeyFile: files.certPath}); err == nil {
		t.Fatal("expected error for missing client key")
	}
}

func TestLoadTLSConfig(t *testing.T) {
	files := generateCertificates(t)

	if _, err := LoadTLSConfig(nil); err == nil {
		t.Fatal("expected error for nil config")
	}

	creds, err := LoadTLSConfig(&TLSConfig{})
	if err != nil {
		t.Fatalf("load TLS config: %v", err)
	}
	if creds.Info().SecurityProtocol != "insecure" {
		t.Fatalf("expected insecure credentials, got %s", creds.Info().SecurityProtocol)
	}

	creds, err = LoadTLSConfig(&TLSConfig{CaCert: files.caCert})
	if err != nil {
		t.Fatalf("load TLS config: %v", err)
	}
	if creds.Info().SecurityProtocol != "tls" {
		t.Fatalf("expected TLS credentials, got %s", creds.Info().SecurityProtocol)
	}

	creds, err = LoadTLSConfig(&TLSConfig{CaCert: files.caCert, ClientCert: files.cert, ClientKey: files.key})
	if err != nil {
		t.Fatalf("load TLS config: %v", err)
	}
	if creds.Info().SecurityProtocol != "tls" {
		t.Fatalf("expected TLS credentials, got %s", creds.Info().SecurityProtocol)
	}
}

func TestLoadTLSConfigErrors(t *testing.T) {
	files := generateCertificates(t)
	invalidPEM := writeFile(t, t.TempDir(), "invalid.pem", []byte("not a certificate"))

	if _, err := LoadTLSConfig(&TLSConfig{CaCert: files.certPath}); err == nil {
		t.Fatal("expected error for missing CA file")
	}
	if _, err := LoadTLSConfig(&TLSConfig{CaCert: invalidPEM}); err == nil {
		t.Fatal("expected error for invalid CA PEM")
	}
	if _, err := LoadTLSConfig(&TLSConfig{ClientCert: files.cert, ClientKey: files.certPath}); err == nil {
		t.Fatal("expected error for missing client key")
	}
}
