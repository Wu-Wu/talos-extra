package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestResolveEnvRef(t *testing.T) {
	t.Setenv("PROBE_TEST_REF", "from-env")

	if v, err := resolveEnvRef("raw-value", "PROBE_TEST_REF"); err != nil || v != "raw-value" {
		t.Errorf("raw value must pass through, got %q, err %v", v, err)
	}
	if v, err := resolveEnvRef("env:PROBE_TEST_REF", "UNUSED"); err != nil || v != "from-env" {
		t.Errorf("env: must read the variable, got %q, err %v", v, err)
	}
	if _, err := resolveEnvRef("env:PROBE_TEST_UNSET_VAR", "UNUSED"); err == nil {
		t.Error("env: on an unset variable must be an error")
	}
	if v, err := resolveEnvRef("", "PROBE_TEST_REF"); err != nil || v != "from-env" {
		t.Errorf("empty value must fall back to the environment, got %q, err %v", v, err)
	}
	if v, err := resolveEnvRef("", "PROBE_TEST_UNSET_VAR"); err != nil || v != "" {
		t.Errorf("empty value with no fallback stays empty, got %q, err %v", v, err)
	}
}

func TestResolveEnvRefsFlags(t *testing.T) {
	t.Setenv("PROBE_TEST_REF", "from-env")
	t.Setenv("DISCOVERY_CLUSTER_SECRET", "fallback-secret")

	f := &commonFlags{clusterID: "env:PROBE_TEST_REF"}
	if err := f.resolveEnvRefs(); err != nil {
		t.Fatal(err)
	}
	if f.clusterID != "from-env" {
		t.Errorf("clusterID = %q, want env-resolved value", f.clusterID)
	}
	if f.secret != "fallback-secret" {
		t.Errorf("secret = %q, want the DISCOVERY_CLUSTER_SECRET fallback", f.secret)
	}
}

// writeTestCA encodes a throwaway self-signed CA into a temp file.
func writeTestCA(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "probe-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "ca.pem")
	pemData := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(path, pemData, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadRootCA(t *testing.T) {
	if pool, err := loadRootCA(writeTestCA(t)); err != nil || pool == nil {
		t.Errorf("valid PEM must load, pool %v, err %v", pool, err)
	}

	bad := filepath.Join(t.TempDir(), "bad.pem")
	if err := os.WriteFile(bad, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadRootCA(bad); err == nil || !strings.Contains(err.Error(), "no valid PEM") {
		t.Errorf("garbage file must report no valid PEM, got %v", err)
	}

	if _, err := loadRootCA(filepath.Join(t.TempDir(), "missing.pem")); err == nil {
		t.Error("missing file must be an error")
	}
}

func TestDialRejectsCAFileOnPlainEndpoint(t *testing.T) {
	ca := writeTestCA(t)
	if _, err := dial("http://example.invalid:3000", false, ca); err == nil ||
		!strings.Contains(err.Error(), "--ca-file") {
		t.Errorf("plain endpoint with --ca-file must be rejected, got %v", err)
	}
	// TLS endpoint with a CA file must construct without a connection attempt
	if c, err := dial("example.invalid", false, ca); err != nil {
		t.Errorf("TLS dial with --ca-file must construct, got %v", err)
	} else {
		c.close()
	}
}
