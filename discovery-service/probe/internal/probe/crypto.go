package probe

// Affiliate payload crypto, mirroring siderolabs/discovery-client (the
// library Talos nodes use to talk to the discovery service):
//
//   - affiliate data: AES-GCM (cipher.NewGCMWithRandomNonce); the random
//     standard-size nonce is prepended to the ciphertext;
//   - endpoints: raw AES-ECB over [size byte][proto bytes][zero padding to
//     the block size], so the server can deduplicate endpoint blobs without
//     knowing the key.
//
// The AES key is the base64-decoded cluster secret
// (machine.discovery.config.cluster.secret). Addresses and endpoint IPs are
// netip binary marshaling (4 or 16 bytes).

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"

	clientpb "github.com/siderolabs/discovery-api/api/v1alpha1/client/pb"
)

func joinComma(v []string) string { return strings.Join(v, ",") }

// Decoder decrypts affiliate payloads with the cluster secret.
type Decoder struct{ block cipher.Block }

// NewDecoder builds a payload decoder from a base64 cluster secret.
func NewDecoder(secret string) (*Decoder, error) {
	key, err := base64.StdEncoding.DecodeString(secret)
	if err != nil {
		return nil, fmt.Errorf("--cluster-secret is not valid base64")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("--cluster-secret is not a valid AES key (want 16/24/32 bytes after base64)")
	}
	return &Decoder{block: block}, nil
}

// AffiliateData decrypts and unmarshals the affiliate data blob.
func (d *Decoder) AffiliateData(data []byte) (*clientpb.Affiliate, error) {
	gcm, err := cipher.NewGCMWithRandomNonce(d.block)
	if err != nil {
		return nil, fmt.Errorf("gcm: %w", err)
	}
	if len(data) < gcm.NonceSize() {
		return nil, fmt.Errorf("affiliate data too short to contain a nonce")
	}
	plain, err := gcm.Open(nil, data[:gcm.NonceSize()], data[gcm.NonceSize():], nil)
	if err != nil {
		return nil, fmt.Errorf("decrypt: %w", err)
	}
	aff := &clientpb.Affiliate{}
	if err := aff.UnmarshalVT(plain); err != nil {
		return nil, fmt.Errorf("unmarshal: %w", err)
	}
	return aff, nil
}

// endpoint decrypts and unmarshals one endpoint blob (AES-ECB blocks).
func (d *Decoder) endpoint(blob []byte) (*clientpb.Endpoint, error) {
	bs := d.block.BlockSize()
	if len(blob) == 0 || len(blob)%bs != 0 {
		return nil, fmt.Errorf("endpoint blob length %d is not a positive multiple of the block size", len(blob))
	}
	buf := append([]byte(nil), blob...)
	for i := 0; i < len(buf); i += bs {
		d.block.Decrypt(buf[i:i+bs], buf[i:i+bs])
	}
	size := int(buf[0])
	if size == 0 || 1+size > len(buf) {
		return nil, fmt.Errorf("endpoint size byte %d out of range", size)
	}
	ep := &clientpb.Endpoint{}
	if err := ep.UnmarshalVT(buf[1 : 1+size]); err != nil {
		return nil, fmt.Errorf("unmarshal: %w", err)
	}
	return ep, nil
}

// Endpoints decrypts a whole list of endpoint blobs.
func (d *Decoder) Endpoints(blobs [][]byte) ([]*clientpb.Endpoint, error) {
	eps := make([]*clientpb.Endpoint, 0, len(blobs))
	for _, b := range blobs {
		ep, err := d.endpoint(b)
		if err != nil {
			return nil, err
		}
		eps = append(eps, ep)
	}
	return eps, nil
}

// EncryptAffiliateData mirrors discovery-client's affiliate data encoding
// (GCM seal behind a random nonce). Used by selftest round-trips.
func EncryptAffiliateData(block cipher.Block, aff *clientpb.Affiliate) ([]byte, error) {
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, fmt.Errorf("gcm: %w", err)
	}
	plain, err := aff.MarshalVT()
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("nonce: %w", err)
	}
	out := append([]byte(nil), nonce...)
	return gcm.Seal(out, nonce, plain, nil), nil
}

// EncryptEndpoints mirrors discovery-client's endpoint encoding (ECB blocks,
// size-prefixed, zero-padded) used by selftest round-trips.
func EncryptEndpoints(block cipher.Block, eps []*clientpb.Endpoint) ([][]byte, error) {
	bs := block.BlockSize()
	result := make([][]byte, 0, len(eps))
	for _, ep := range eps {
		data, err := ep.MarshalVT()
		if err != nil {
			return nil, fmt.Errorf("marshal: %w", err)
		}
		if len(data) >= bs*bs { // the size byte must fit
			return nil, fmt.Errorf("endpoint proto too large")
		}
		data = append([]byte{byte(len(data))}, data...) //nolint:gosec // len(data) < bs*bs == 256 guaranteed above
		if len(data)%bs != 0 {
			data = append(data, bytes.Repeat([]byte{0}, bs-len(data)%bs)...)
		}
		for i := 0; i < len(data); i += bs {
			block.Encrypt(data[i:i+bs], data[i:i+bs])
		}
		result = append(result, data)
	}
	return result, nil
}

// FormatIP renders a netip-marshaled address, falling back to hex.
func FormatIP(raw []byte) string {
	addr, ok := netip.AddrFromSlice(raw)
	if !ok {
		return "0x" + hex.EncodeToString(raw)
	}
	return addr.Unmap().String()
}

// FormatIPs renders a list of netip-marshaled addresses.
func FormatIPs(raws [][]byte) string {
	out := make([]string, 0, len(raws))
	for _, r := range raws {
		out = append(out, FormatIP(r))
	}
	return joinComma(out)
}

// FormatEndpoints renders decoded endpoints as host:port pairs.
func FormatEndpoints(eps []*clientpb.Endpoint) string {
	out := make([]string, 0, len(eps))
	for _, ep := range eps {
		out = append(out, net.JoinHostPort(FormatIP(ep.GetIp()), strconv.Itoa(int(ep.GetPort()))))
	}
	return joinComma(out)
}
