package probe

import (
	"bytes"
	"crypto/aes"
	"encoding/base64"
	"net/netip"
	"strings"
	"testing"

	clientpb "github.com/siderolabs/discovery-api/api/v1alpha1/client/pb"
)

func testDecoder(t *testing.T) *Decoder {
	t.Helper()
	key := make([]byte, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	return &Decoder{block: block}
}

func TestNewDecoder(t *testing.T) {
	if _, err := NewDecoder("not base64 !!"); err == nil {
		t.Fatal("expected base64 error")
	}
	if _, err := NewDecoder(base64.StdEncoding.EncodeToString(make([]byte, 31))); err == nil {
		t.Fatal("expected AES key size error")
	}
	d, err := NewDecoder(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil || d == nil {
		t.Fatalf("valid secret: %v", err)
	}
}

func TestAffiliateDataRoundTrip(t *testing.T) {
	d := testDecoder(t)
	two := netip.MustParseAddr("2001:db8::42")
	want := &clientpb.Affiliate{
		NodeId:          "node-1",
		Addresses:       [][]byte{netip.MustParseAddr("10.0.0.1").AsSlice(), two.AsSlice()},
		Hostname:        "talos-node",
		Nodename:        "talos-node",
		MachineType:     "controlplane",
		OperatingSystem: "Talos Linux",
		Kubespan: &clientpb.KubeSpan{
			PublicKey: "pubkey",
			Address:   netip.MustParseAddr("169.254.1.1").AsSlice(),
		},
	}
	blob, err := EncryptAffiliateData(d.block, want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := d.AffiliateData(blob)
	if err != nil {
		t.Fatal(err)
	}
	if got.GetHostname() != want.Hostname || got.GetMachineType() != want.MachineType ||
		got.GetNodeId() != want.NodeId || got.GetOperatingSystem() != want.OperatingSystem {
		t.Fatalf("scalar fields mismatch: %+v", got)
	}
	if FormatIPs(got.GetAddresses()) != "10.0.0.1,2001:db8::42" {
		t.Fatalf("addresses = %q", FormatIPs(got.GetAddresses()))
	}
	if got.GetKubespan().GetPublicKey() != "pubkey" ||
		FormatIP(got.GetKubespan().GetAddress()) != "169.254.1.1" {
		t.Fatalf("kubespan mismatch: %+v", got.GetKubespan())
	}

	// wrong key must fail, not fabricate data
	block2, err := aes.NewCipher(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&Decoder{block: block2}).AffiliateData(blob); err == nil {
		t.Fatal("expected auth failure with a different key")
	}
}

func TestEndpointRoundTrip(t *testing.T) {
	d := testDecoder(t)
	want := []*clientpb.Endpoint{
		{Ip: netip.MustParseAddr("203.0.113.9").AsSlice(), Port: 51820},
		{Ip: netip.MustParseAddr("2001:db8::1").AsSlice(), Port: 443},
	}
	blobs, err := EncryptEndpoints(d.block, want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := d.Endpoints(blobs)
	if err != nil {
		t.Fatal(err)
	}
	if FormatEndpoints(got) != "203.0.113.9:51820,[2001:db8::1]:443" {
		t.Fatalf("endpoints = %q", FormatEndpoints(got))
	}
}

func TestEndpointRejectsMalformed(t *testing.T) {
	d := testDecoder(t)
	if _, err := d.endpoint(nil); err == nil {
		t.Fatal("empty blob must fail")
	}
	if _, err := d.endpoint(make([]byte, 17)); err == nil {
		t.Fatal("non-block-multiple blob must fail")
	}
	// valid block count but a size byte beyond the blob
	pl := make([]byte, 16)
	pl[0] = 200
	copy(pl[1:], "xyz")
	blob := make([]byte, 32)
	d.block.Encrypt(blob[:16], pl)
	d.block.Encrypt(blob[16:], make([]byte, 16))
	if _, err := d.endpoint(blob); err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Fatalf("size overflow must fail, got %v", err)
	}
}

func TestFormatIPFallback(t *testing.T) {
	if got := FormatIP([]byte{1, 2, 3}); got != "0x010203" {
		t.Fatalf("fallback = %q", got)
	}
}
