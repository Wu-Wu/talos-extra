package probe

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

	pb "github.com/siderolabs/discovery-api/api/v1alpha1/server/pb"
)

func TestParseEndpoint(t *testing.T) {
	for _, tc := range []struct {
		in       string
		insecure bool
		want     string
		wantPing bool
		wantErr  bool
	}{
		{in: "discovery.example.net", want: "discovery.example.net:443"},
		{in: "discovery.example.net:8443", want: "discovery.example.net:8443"},
		{in: "https://discovery.example.net/", want: "discovery.example.net:443"},
		{in: "http://localhost:3000", want: "localhost:3000", wantPing: true},
		{in: "http://discovery.local", want: "discovery.local:3000", wantPing: true},
		{in: "plain.local", insecure: true, want: "plain.local:3000", wantPing: true},
		{in: "", wantErr: true},
	} {
		got, plain, err := parseEndpoint(tc.in, tc.insecure)
		switch {
		case tc.wantErr && err == nil:
			t.Errorf("parseEndpoint(%q): expected error", tc.in)
		case !tc.wantErr && err != nil:
			t.Errorf("parseEndpoint(%q): %v", tc.in, err)
		case !tc.wantErr && (got != tc.want || plain != tc.wantPing):
			t.Errorf("parseEndpoint(%q) = (%q, plain=%v), want (%q, plain=%v)", tc.in, got, plain, tc.want, tc.wantPing)
		}
	}
}

func TestWatchStateApply(t *testing.T) {
	s := NewWatchState()

	snapshot := s.Apply(&pb.WatchResponse{Affiliates: []*pb.Affiliate{
		{Id: "a", Data: []byte("xx")},
		{Id: "b"},
	}})
	if s.First() {
		t.Fatal("first flag should be cleared after the snapshot")
	}
	if len(snapshot) != 2 {
		t.Fatalf("snapshot events = %d, want 2", len(snapshot))
	}
	for _, ev := range snapshot {
		if !ev.Added {
			t.Fatalf("snapshot event %s not Added", ev.ID)
		}
	}

	join := s.Apply(&pb.WatchResponse{Affiliates: []*pb.Affiliate{{Id: "c"}}})
	if len(join) != 1 || join[0].ID != "c" || !join[0].Added {
		t.Fatalf("join events = %+v", join)
	}

	leave := s.Apply(&pb.WatchResponse{Deleted: true, Affiliates: []*pb.Affiliate{{Id: "a"}}})
	if len(leave) != 1 || leave[0].Added || leave[0].ID != "a" {
		t.Fatalf("leave events = %+v", leave)
	}

	// deleting an unknown affiliate produces nothing
	none := s.Apply(&pb.WatchResponse{Deleted: true, Affiliates: []*pb.Affiliate{{Id: "zzz"}}})
	if len(none) != 0 {
		t.Fatalf("unknown delete events = %+v", none)
	}

	if s.Count() != 2 { // b, c live
		t.Fatalf("live count = %d, want 2", s.Count())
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
	if _, err := Dial("http://example.invalid:3000", false, ca); err == nil ||
		!strings.Contains(err.Error(), "--ca-file") {
		t.Errorf("plain endpoint with --ca-file must be rejected, got %v", err)
	}
	// TLS endpoint with a CA file must construct without a connection attempt
	if c, err := Dial("example.invalid", false, ca); err != nil {
		t.Errorf("TLS dial with --ca-file must construct, got %v", err)
	} else {
		c.Close()
	}
}
