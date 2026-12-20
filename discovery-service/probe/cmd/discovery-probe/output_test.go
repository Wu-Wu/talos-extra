package main

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"fmt"
	"net/netip"
	"strings"
	"testing"

	clientpb "github.com/siderolabs/discovery-api/api/v1alpha1/client/pb"
	pb "github.com/siderolabs/discovery-api/api/v1alpha1/server/pb"

	"github.com/Wu-Wu/talos-extra/discovery-service/probe/internal/probe"
)

// zeroKeyDecoder builds a decoder over the all-zero 32-byte key, matching
// the fixture encryption below.
func zeroKeyDecoder(t *testing.T) *probe.Decoder {
	t.Helper()
	d, err := probe.NewDecoder(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func zeroKeyBlock(t *testing.T) cipher.Block {
	t.Helper()
	b, err := aes.NewCipher(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Talos affiliate IDs are ~44 chars; the old fixed %-40s column shifted every
// numeric column for them.
func TestTableLinesFitLongIDs(t *testing.T) {
	long := strings.Repeat("a", 44)
	lines := tableLines([]*pb.Affiliate{
		{Id: long, Data: make([]byte, 148)},
		{Id: "short", Data: make([]byte, 9), Endpoints: [][]byte{{1}}},
	})
	if len(lines) != 3 {
		t.Fatalf("lines = %d, want header + 2 rows", len(lines))
	}
	// DATA/ENDPOINTS are right-aligned fixed widths, so every line must be
	// exactly the same length: header, long-ID row and short-ID row aligned.
	for i, l := range lines {
		if len(l) != len(lines[0]) {
			t.Fatalf("line %d not aligned (%d != %d):\n%s", i, len(l), len(lines[0]), strings.Join(lines, "\n"))
		}
	}
	row := lines[1]
	if !strings.HasPrefix(row, long+" ") {
		t.Fatalf("long id row lost its id: %q", row)
	}
	wantRow := fmt.Sprintf("%-*s %10d %10d", 44, long, 148, 0)
	if row != wantRow {
		t.Fatalf("long-id row mismatch:\n got %q\nwant %q", row, wantRow)
	}
	wantShort := fmt.Sprintf("%-*s %10d %10d", 44, "short", 9, 1)
	if lines[2] != wantShort {
		t.Fatalf("short-id row mismatch:\n got %q\nwant %q", lines[2], wantShort)
	}
}

// affiliateFixtureFor encrypts a minimal affiliate and returns the blob.
func affiliateFixtureFor(t *testing.T, block cipher.Block, id, hostname, mtype, ip string) []byte {
	t.Helper()
	blob, err := probe.EncryptAffiliateData(block, &clientpb.Affiliate{
		NodeId:      id,
		Hostname:    hostname,
		MachineType: mtype,
		Addresses:   [][]byte{netip.MustParseAddr(ip).AsSlice()},
	})
	if err != nil {
		t.Fatal(err)
	}
	return blob
}

func TestDecodedTableLines(t *testing.T) {
	d := zeroKeyDecoder(t)
	aff := affiliateFixtureFor(t, zeroKeyBlock(t), "node-x", "host-x", "controlplane", "10.0.0.5")
	lines := decodedTableLines([]*pb.Affiliate{
		{Id: "node-x", Data: aff},
		{Id: "node-y", Data: []byte{1, 2, 3}}, // undecodable
	}, d)
	if len(lines) != 3 {
		t.Fatalf("lines = %d", len(lines))
	}
	for i, l := range lines {
		if len(l) != len(lines[0]) {
			t.Fatalf("line %d not aligned:\n%s", i, strings.Join(lines, "\n"))
		}
	}
	if !strings.Contains(lines[1], "host-x") || !strings.Contains(lines[1], "10.0.0.5") {
		t.Fatalf("decoded row misses fields: %q", lines[1])
	}
	if !strings.Contains(lines[2], "!") {
		t.Fatalf("undecodable row not marked: %q", lines[2])
	}
}
