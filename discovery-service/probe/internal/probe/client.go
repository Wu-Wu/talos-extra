// Package probe implements the discovery-service client used by the
// discovery-probe CLI: gRPC dial with private-CA support, the cluster RPC
// surface and the Watch stream bookkeeping.
package probe

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"os"
	"strings"

	pb "github.com/siderolabs/discovery-api/api/v1alpha1/server/pb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

// Client bundles the gRPC connection and the cluster API stub.
type Client struct {
	conn    *grpc.ClientConn
	cluster pb.ClusterClient
}

// Dial connects to the endpoint. Accepted forms: "host", "host:port",
// "https://host[:port]" (TLS, default port 443), "http://host[:port]" (h2c).
// Default port is 443 for TLS and 3000 for plain text. caFile, when set,
// replaces the system root store with the PEM certificate(s) it contains.
func Dial(endpoint string, forceInsecure bool, caFile string) (*Client, error) {
	target, plain, err := parseEndpoint(endpoint, forceInsecure)
	if err != nil {
		return nil, err
	}
	if plain && caFile != "" {
		return nil, fmt.Errorf("--ca-file is meaningless for a plain-text endpoint")
	}

	creds := credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})
	if caFile != "" {
		pool, err := loadRootCA(caFile)
		if err != nil {
			return nil, err
		}
		creds = credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool})
	}
	if plain {
		creds = insecure.NewCredentials()
	}

	conn, err := grpc.NewClient(target, grpc.WithTransportCredentials(creds))
	if err != nil {
		return nil, fmt.Errorf("connect %s: %w", target, err)
	}
	return &Client{conn: conn, cluster: pb.NewClusterClient(conn)}, nil
}

// loadRootCA reads one or more PEM certificates from the file into a root
// pool (private-CA endpoints without dropping to --insecure).
func loadRootCA(path string) (*x509.CertPool, error) {
	pemData, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("ca-file: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemData) {
		return nil, fmt.Errorf("ca-file: no valid PEM certificate found in %s", path)
	}
	return pool, nil
}

func parseEndpoint(endpoint string, forceInsecure bool) (target string, plain bool, err error) {
	if endpoint == "" {
		return "", false, fmt.Errorf("--endpoint is required")
	}
	endpoint = strings.TrimSuffix(endpoint, "/")

	switch {
	case strings.HasPrefix(endpoint, "https://"):
		target, plain = strings.TrimPrefix(endpoint, "https://"), false
	case strings.HasPrefix(endpoint, "http://"):
		target, plain = strings.TrimPrefix(endpoint, "http://"), true
	default:
		target, plain = endpoint, forceInsecure
	}

	if _, _, splitErr := net.SplitHostPort(target); splitErr != nil {
		// no port: apply the scheme default
		if plain {
			target = net.JoinHostPort(target, "3000")
		} else {
			target = net.JoinHostPort(target, "443")
		}
	}
	return target, plain, nil
}

// Target returns the dialed endpoint (for status lines).
func (c *Client) Target() string { return c.conn.Target() }

// Close releases the connection.
func (c *Client) Close() { _ = c.conn.Close() }

// Hello performs the Hello RPC and returns the response. clientVersion is
// reported to the service as-is.
func (c *Client) Hello(ctx context.Context, clusterID, clientVersion string) (*pb.HelloResponse, error) {
	resp, err := c.cluster.Hello(ctx, &pb.HelloRequest{
		ClusterId:     clusterID,
		ClientVersion: clientVersion,
	})
	if err != nil {
		return nil, fmt.Errorf("Hello: %w", err)
	}
	return resp, nil
}

// List returns the current affiliate snapshot of the cluster.
func (c *Client) List(ctx context.Context, clusterID string) ([]*pb.Affiliate, error) {
	resp, err := c.cluster.List(ctx, &pb.ListRequest{ClusterId: clusterID})
	if err != nil {
		return nil, fmt.Errorf("List: %w", err)
	}
	return resp.GetAffiliates(), nil
}

// AffiliateUpdate upserts one affiliate; the request is passed through
// unmodified.
func (c *Client) AffiliateUpdate(ctx context.Context, req *pb.AffiliateUpdateRequest) error {
	_, err := c.cluster.AffiliateUpdate(ctx, req)
	return err
}

// AffiliateDelete removes one affiliate.
func (c *Client) AffiliateDelete(ctx context.Context, req *pb.AffiliateDeleteRequest) error {
	_, err := c.cluster.AffiliateDelete(ctx, req)
	return err
}

// Event is one join/leave observation derived from a Watch stream.
type Event struct {
	Added     bool // false = deleted
	ID        string
	DataLen   int
	Endpoints int
	Aff       *pb.Affiliate // raw payload, for optional decoding
}

// OpenWatch starts the Watch stream; the first stream message is the full
// snapshot, subsequent ones are deltas.
func (c *Client) OpenWatch(ctx context.Context, clusterID string) (pb.Cluster_WatchClient, error) {
	stream, err := c.cluster.Watch(ctx, &pb.WatchRequest{ClusterId: clusterID})
	if err != nil {
		return nil, fmt.Errorf("watch: %w", err)
	}
	return stream, nil
}

// WatchState tracks affiliates to turn Watch messages into events.
type WatchState struct {
	affiliates map[string]*pb.Affiliate
	first      bool
}

// NewWatchState returns an empty tracker.
func NewWatchState() *WatchState {
	return &WatchState{affiliates: map[string]*pb.Affiliate{}, first: true}
}

// First reports whether no message has been applied yet (i.e. the next
// Apply folds the initial snapshot).
func (s *WatchState) First() bool { return s.first }

// Apply folds one WatchResponse into the state and returns the events it
// produced (for the snapshot message: the whole set as joins).
func (s *WatchState) Apply(resp *pb.WatchResponse) []Event {
	var events []Event

	if resp.GetDeleted() {
		for _, a := range resp.GetAffiliates() {
			if _, live := s.affiliates[a.GetId()]; live {
				delete(s.affiliates, a.GetId())
				events = append(events, Event{ID: a.GetId()})
			}
		}
		return events
	}

	for _, a := range resp.GetAffiliates() {
		s.affiliates[a.GetId()] = a
		events = append(events, Event{
			Added:     true,
			ID:        a.GetId(),
			DataLen:   len(a.GetData()),
			Endpoints: len(a.GetEndpoints()),
			Aff:       a,
		})
	}
	if s.first {
		s.first = false
	}
	return events
}

// Count returns the number of live affiliates.
func (s *WatchState) Count() int { return len(s.affiliates) }
