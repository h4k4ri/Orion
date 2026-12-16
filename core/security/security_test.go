package security

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type testCertFiles struct {
	certFile string
	keyFile  string
	caFile   string
}

func writeTestCerts(t *testing.T) testCertFiles {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "orion-test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              []string{"localhost", "plugin-a"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})

	dir := t.TempDir()
	files := testCertFiles{
		certFile: filepath.Join(dir, "cert.pem"),
		keyFile:  filepath.Join(dir, "key.pem"),
		caFile:   filepath.Join(dir, "ca.pem"),
	}
	writeFile(t, files.certFile, certPEM)
	writeFile(t, files.keyFile, keyPEM)
	writeFile(t, files.caFile, certPEM)
	return files
}

func writeFile(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestNewServerCredentialsWithoutCertUsesInsecure(t *testing.T) {
	option, err := NewServerCredentials(TLSConfig{})
	if err != nil {
		t.Fatalf("credentials: %v", err)
	}
	if option == nil {
		t.Fatal("expected a server option")
	}
}

func TestNewServerCredentialsWithCert(t *testing.T) {
	files := writeTestCerts(t)

	option, err := NewServerCredentials(TLSConfig{CertFile: files.certFile, KeyFile: files.keyFile})
	if err != nil {
		t.Fatalf("credentials without CA: %v", err)
	}
	if option == nil {
		t.Fatal("expected a server option")
	}

	option, err = NewServerCredentials(TLSConfig{CertFile: files.certFile, KeyFile: files.keyFile, CAFile: files.caFile})
	if err != nil {
		t.Fatalf("credentials with CA: %v", err)
	}
	if option == nil {
		t.Fatal("expected a server option")
	}
}

func TestNewServerCredentialsFailures(t *testing.T) {
	files := writeTestCerts(t)
	missing := filepath.Join(t.TempDir(), "missing.pem")
	invalid := filepath.Join(t.TempDir(), "invalid.pem")
	writeFile(t, invalid, []byte("not a certificate"))

	tests := []struct {
		name string
		cfg  TLSConfig
	}{
		{name: "missing cert file", cfg: TLSConfig{CertFile: missing, KeyFile: files.keyFile}},
		{name: "missing key file", cfg: TLSConfig{CertFile: files.certFile, KeyFile: missing}},
		{name: "missing CA file", cfg: TLSConfig{CertFile: files.certFile, KeyFile: files.keyFile, CAFile: missing}},
		{name: "invalid CA file", cfg: TLSConfig{CertFile: files.certFile, KeyFile: files.keyFile, CAFile: invalid}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewServerCredentials(tc.cfg); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestClientCredentialsFallbacks(t *testing.T) {
	creds := NewClientCredentials()

	if _, err := creds.GetCredentials("unknown-plugin"); err != nil {
		t.Fatalf("unknown plugin must fall back to insecure: %v", err)
	}

	creds.AddPlugin("plaintext", TLSConfig{})
	first, err := creds.GetCredentials("plaintext")
	if err != nil {
		t.Fatalf("plaintext plugin: %v", err)
	}
	cached, err := creds.GetCredentials("plaintext")
	if err != nil {
		t.Fatalf("plaintext plugin: %v", err)
	}
	if first != cached {
		t.Fatal("transport credentials must be cached per plugin")
	}
}

func TestClientCredentialsWithCert(t *testing.T) {
	files := writeTestCerts(t)
	creds := NewClientCredentials()
	creds.AddPlugin("plugin-a", TLSConfig{CertFile: files.certFile, KeyFile: files.keyFile, CAFile: files.caFile})

	first, err := creds.GetCredentials("plugin-a")
	if err != nil {
		t.Fatalf("credentials: %v", err)
	}
	second, err := creds.GetCredentials("plugin-a")
	if err != nil {
		t.Fatalf("credentials: %v", err)
	}
	if first != second {
		t.Fatal("transport credentials must be cached per plugin")
	}

	noCA := NewClientCredentials()
	noCA.AddPlugin("plugin-a", TLSConfig{CertFile: files.certFile, KeyFile: files.keyFile})
	if _, err := noCA.GetCredentials("plugin-a"); err != nil {
		t.Fatalf("credentials without CA: %v", err)
	}
}

func TestClientCredentialsFailures(t *testing.T) {
	files := writeTestCerts(t)
	missing := filepath.Join(t.TempDir(), "missing.pem")
	invalid := filepath.Join(t.TempDir(), "invalid.pem")
	writeFile(t, invalid, []byte("not a certificate"))

	tests := []struct {
		name string
		cfg  TLSConfig
	}{
		{name: "invalid cert", cfg: TLSConfig{CertFile: missing, KeyFile: files.keyFile}},
		{name: "missing CA", cfg: TLSConfig{CertFile: files.certFile, KeyFile: files.keyFile, CAFile: missing}},
		{name: "invalid CA", cfg: TLSConfig{CertFile: files.certFile, KeyFile: files.keyFile, CAFile: invalid}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			creds := NewClientCredentials()
			creds.AddPlugin("plugin-a", tc.cfg)
			if _, err := creds.GetCredentials("plugin-a"); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestRBACPolicies(t *testing.T) {
	rbac := NewRBAC()
	rbac.AddPolicy("admin", "orion.io/storage.volume", "create", EffectAllow)
	rbac.AddPolicy("auditor", "orion.io/storage.volume", "*", EffectAllow)
	rbac.AddPolicy("banned", "orion.io/storage.volume", "delete", EffectDeny)

	if !rbac.IsAllowed("admin", "orion.io/storage.volume", "create") {
		t.Fatal("explicit allow must permit the action")
	}
	if rbac.IsAllowed("banned", "orion.io/storage.volume", "delete") {
		t.Fatal("explicit deny must reject the action")
	}
	if !rbac.IsAllowed("auditor", "orion.io/storage.volume", "read") {
		t.Fatal("wildcard allow must permit any action on the resource")
	}
	if rbac.IsAllowed("admin", "orion.io/storage.volume", "delete") {
		t.Fatal("unmatched action must be rejected")
	}
	if rbac.IsAllowed("ghost", "orion.io/storage.volume", "create") {
		t.Fatal("unknown role must be rejected")
	}
}

func TestAuditLogReturnsMostRecentEntries(t *testing.T) {
	log := NewAuditLog()
	log.Log(context.Background(), "alice", "create", "resource-1", "ok", map[string]string{"ip": "127.0.0.1"})
	log.Log(context.Background(), "bob", "update", "resource-1", "ok", nil)
	log.Log(context.Background(), "carol", "delete", "resource-1", "denied", nil)

	all := log.GetEntries(0)
	if len(all) != 3 {
		t.Fatalf("expected all entries, got %d", len(all))
	}
	if all[0].Actor != "alice" || all[0].Details["ip"] != "127.0.0.1" {
		t.Fatalf("unexpected entry: %+v", all[0])
	}

	last := log.GetEntries(2)
	if len(last) != 2 || last[0].Actor != "bob" || last[1].Actor != "carol" {
		t.Fatalf("expected the two most recent entries, got %+v", last)
	}
	if last[1].Result != "denied" {
		t.Fatalf("unexpected result: %+v", last[1])
	}

	if oversized := log.GetEntries(10); len(oversized) != 3 {
		t.Fatalf("limit above the entry count must clamp, got %d", len(oversized))
	}
}

func TestRateLimiterAllowsWithinWindow(t *testing.T) {
	limiter := NewRateLimiter()
	if !limiter.Allow("unlimited") {
		t.Fatal("a name without a limit must always be allowed")
	}

	limiter.SetLimit("api", 2, time.Minute)
	if !limiter.Allow("api") || !limiter.Allow("api") {
		t.Fatal("requests within the limit must be allowed")
	}
	if limiter.Allow("api") {
		t.Fatal("requests above the limit must be rejected")
	}
}

func TestRateLimiterExpiresOldRequests(t *testing.T) {
	limiter := NewRateLimiter()
	limiter.SetLimit("api", 1, time.Minute)
	limiter.requests["api"] = []time.Time{time.Now().Add(-2 * time.Minute), time.Now().Add(-90 * time.Second)}

	if !limiter.Allow("api") {
		t.Fatal("requests outside the window must not count against the limit")
	}
	if got := len(limiter.requests["api"]); got != 1 {
		t.Fatalf("expired requests must be pruned, got %d entries", got)
	}
}
