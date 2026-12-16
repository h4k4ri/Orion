package tlsconfig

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
	"strings"
	"testing"
	"time"
)

func resetEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{"ORION_TLS_CERT_FILE", "ORION_TLS_KEY_FILE", "ORION_TLS_CA_FILE", "ORION_TLS_SERVER_NAME"} {
		t.Setenv(key, "")
	}
}

type certFiles struct {
	cert string
	key  string
	ca   string
}

func writeTestCertificates(t *testing.T) certFiles {
	t.Helper()
	dir := t.TempDir()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "orion-test-ca"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, caTemplate, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(leafKey)
	if err != nil {
		t.Fatal(err)
	}
	files := certFiles{
		cert: filepath.Join(dir, "client.crt"),
		key:  filepath.Join(dir, "client.key"),
		ca:   filepath.Join(dir, "ca.crt"),
	}
	write := func(path, blockType string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: data}), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(files.cert, "CERTIFICATE", leafDER)
	write(files.key, "PRIVATE KEY", keyDER)
	write(files.ca, "CERTIFICATE", caDER)
	return files
}

func TestClientCredentialsDisabledWithoutCertificateSettings(t *testing.T) {
	resetEnv(t)
	creds, err := ClientCredentialsFromEnv()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if creds != nil {
		t.Fatalf("expected insecure transport, got %#v", creds)
	}
}

func TestClientCredentialsRequiresCertificatePair(t *testing.T) {
	files := writeTestCertificates(t)
	cases := []struct {
		name string
		cert string
		key  string
	}{
		{name: "certificate only", cert: files.cert},
		{name: "key only", key: files.key},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetEnv(t)
			t.Setenv("ORION_TLS_CERT_FILE", tc.cert)
			t.Setenv("ORION_TLS_KEY_FILE", tc.key)
			creds, err := ClientCredentialsFromEnv()
			if err == nil || !strings.Contains(err.Error(), "must be set together") {
				t.Fatalf("expected pairing error, got creds=%v err=%v", creds, err)
			}
		})
	}
}

func TestClientCredentialsWithAndWithoutCA(t *testing.T) {
	files := writeTestCertificates(t)
	t.Run("without CA", func(t *testing.T) {
		resetEnv(t)
		t.Setenv("ORION_TLS_CERT_FILE", files.cert)
		t.Setenv("ORION_TLS_KEY_FILE", files.key)
		creds, err := ClientCredentialsFromEnv()
		if err == nil || !strings.Contains(err.Error(), "read TLS CA file") {
			t.Fatalf("expected CA read error, got creds=%v err=%v", creds, err)
		}
	})
	t.Run("with CA and server name", func(t *testing.T) {
		resetEnv(t)
		t.Setenv("ORION_TLS_CERT_FILE", files.cert)
		t.Setenv("ORION_TLS_KEY_FILE", files.key)
		t.Setenv("ORION_TLS_CA_FILE", files.ca)
		t.Setenv("ORION_TLS_SERVER_NAME", "localhost")
		creds, err := ClientCredentialsFromEnv()
		if err != nil {
			t.Fatal(err)
		}
		if creds == nil || creds.Info().SecurityProtocol != "tls" {
			t.Fatalf("expected TLS credentials, got %#v", creds)
		}
	})
}

func TestClientCredentialsRejectsInvalidMaterial(t *testing.T) {
	files := writeTestCertificates(t)
	emptyCA := filepath.Join(t.TempDir(), "empty-ca.crt")
	if err := os.WriteFile(emptyCA, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		cert    string
		key     string
		ca      string
		wantErr string
	}{
		{name: "mismatched key pair", cert: files.cert, key: files.ca, wantErr: "load TLS client certificate"},
		{name: "missing CA file", cert: files.cert, key: files.key, ca: filepath.Join(t.TempDir(), "absent.crt"), wantErr: "read TLS CA file"},
		{name: "CA without certificates", cert: files.cert, key: files.key, ca: emptyCA, wantErr: "contains no certificates"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetEnv(t)
			t.Setenv("ORION_TLS_CERT_FILE", tc.cert)
			t.Setenv("ORION_TLS_KEY_FILE", tc.key)
			t.Setenv("ORION_TLS_CA_FILE", tc.ca)
			creds, err := ClientCredentialsFromEnv()
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected %q error, got creds=%v err=%v", tc.wantErr, creds, err)
			}
		})
	}
}

func TestServerCredentials(t *testing.T) {
	files := writeTestCertificates(t)
	t.Run("disabled without settings", func(t *testing.T) {
		resetEnv(t)
		creds, err := ServerCredentialsFromEnv()
		if err != nil || creds != nil {
			t.Fatalf("expected insecure transport, got creds=%v err=%v", creds, err)
		}
	})
	t.Run("requires CA", func(t *testing.T) {
		resetEnv(t)
		t.Setenv("ORION_TLS_CERT_FILE", files.cert)
		t.Setenv("ORION_TLS_KEY_FILE", files.key)
		creds, err := ServerCredentialsFromEnv()
		if err == nil || !strings.Contains(err.Error(), "mTLS server requires") {
			t.Fatalf("expected mTLS requirement error, got creds=%v err=%v", creds, err)
		}
	})
	t.Run("mTLS enabled", func(t *testing.T) {
		resetEnv(t)
		t.Setenv("ORION_TLS_CERT_FILE", files.cert)
		t.Setenv("ORION_TLS_KEY_FILE", files.key)
		t.Setenv("ORION_TLS_CA_FILE", files.ca)
		creds, err := ServerCredentialsFromEnv()
		if err != nil {
			t.Fatal(err)
		}
		if creds == nil || creds.Info().ServerName != "" || creds.Info().SecurityProtocol != "tls" {
			t.Fatalf("expected TLS server credentials, got %#v", creds)
		}
	})
	t.Run("invalid certificate", func(t *testing.T) {
		resetEnv(t)
		t.Setenv("ORION_TLS_CERT_FILE", files.ca)
		t.Setenv("ORION_TLS_KEY_FILE", files.ca)
		t.Setenv("ORION_TLS_CA_FILE", files.ca)
		creds, err := ServerCredentialsFromEnv()
		if err == nil || !strings.Contains(err.Error(), "load TLS server certificate") {
			t.Fatalf("expected certificate load error, got creds=%v err=%v", creds, err)
		}
	})
	t.Run("missing CA file", func(t *testing.T) {
		resetEnv(t)
		t.Setenv("ORION_TLS_CERT_FILE", files.cert)
		t.Setenv("ORION_TLS_KEY_FILE", files.key)
		t.Setenv("ORION_TLS_CA_FILE", filepath.Join(t.TempDir(), "absent.crt"))
		creds, err := ServerCredentialsFromEnv()
		if err == nil || !strings.Contains(err.Error(), "read TLS CA file") {
			t.Fatalf("expected CA read error, got creds=%v err=%v", creds, err)
		}
	})
}

func TestLoadRoots(t *testing.T) {
	files := writeTestCertificates(t)
	pool, err := loadRoots(files.ca)
	if err != nil {
		t.Fatal(err)
	}
	if len(pool.Subjects()) != 1 {
		t.Fatalf("expected one root certificate, got %d", len(pool.Subjects()))
	}
	if _, err := loadRoots(filepath.Join(t.TempDir(), "missing.pem")); err == nil {
		t.Fatal("expected missing file error")
	}
}
