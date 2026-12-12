package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	pb "github.com/siderolabs/discovery-api/api/v1alpha1/server/pb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

// durationFlag accepts "30s", "2m" etc. with a default applied later.
type durationFlag struct {
	d     time.Duration
	set   bool
	value time.Duration // non-zero default
}

func (d *durationFlag) String() string { return d.get().String() }

func (d *durationFlag) get() time.Duration {
	if d.set {
		return d.d
	}
	return d.value
}

func (d *durationFlag) Set(s string) error {
	parsed, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = durationFlag{d: parsed, set: true}
	return nil
}

func newDuration(value time.Duration) durationFlag {
	return durationFlag{value: value}
}

// client bundles the gRPC connection and the cluster API stub.
type client struct {
	conn    *grpc.ClientConn
	cluster pb.ClusterClient
}

// dial connects to the endpoint. Accepted forms: "host", "host:port",
// "https://host[:port]" (TLS, default port 443), "http://host[:port]" (h2c).
// Default port is 443 for TLS and 3000 for plain text. caFile, when set,
// replaces the system root store with the PEM certificate(s) it contains.
func dial(endpoint string, forceInsecure bool, caFile string) (*client, error) {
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
	return &client{conn: conn, cluster: pb.NewClusterClient(conn)}, nil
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

func (c *client) close() { _ = c.conn.Close() }

// hello performs the Hello RPC and returns the response.
func (c *client) hello(ctx context.Context, clusterID string) (*pb.HelloResponse, error) {
	resp, err := c.cluster.Hello(ctx, &pb.HelloRequest{
		ClusterId:     clusterID,
		ClientVersion: "discovery-probe " + version,
	})
	if err != nil {
		return nil, fmt.Errorf("Hello: %w", err)
	}
	return resp, nil
}

// list returns the current affiliate snapshot of the cluster.
func (c *client) list(ctx context.Context, clusterID string) ([]*pb.Affiliate, error) {
	resp, err := c.cluster.List(ctx, &pb.ListRequest{ClusterId: clusterID})
	if err != nil {
		return nil, fmt.Errorf("List: %w", err)
	}
	return resp.GetAffiliates(), nil
}

// affiliateEvent is one join/leave observation derived from a Watch stream.
type affiliateEvent struct {
	Added     bool // false = deleted
	ID        string
	DataLen   int
	Endpoints int
	aff       *pb.Affiliate // raw payload, for optional decoding
}

// openWatch starts the Watch stream; the first stream message is the full
// snapshot, subsequent ones are deltas.
func (c *client) openWatch(ctx context.Context, clusterID string) (pb.Cluster_WatchClient, error) {
	stream, err := c.cluster.Watch(ctx, &pb.WatchRequest{ClusterId: clusterID})
	if err != nil {
		return nil, fmt.Errorf("Watch: %w", err)
	}
	return stream, nil
}

// watchState tracks affiliates to turn Watch messages into events.
type watchState struct {
	affiliates map[string]*pb.Affiliate
	first      bool
}

func newWatchState() *watchState {
	return &watchState{affiliates: map[string]*pb.Affiliate{}, first: true}
}

// apply folds one WatchResponse into the state and returns the events it
// produced (for the snapshot message: the whole set as joins).
func (s *watchState) apply(resp *pb.WatchResponse) []affiliateEvent {
	var events []affiliateEvent

	if resp.GetDeleted() {
		for _, a := range resp.GetAffiliates() {
			if _, live := s.affiliates[a.GetId()]; live {
				delete(s.affiliates, a.GetId())
				events = append(events, affiliateEvent{ID: a.GetId()})
			}
		}
		return events
	}

	for _, a := range resp.GetAffiliates() {
		s.affiliates[a.GetId()] = a
		events = append(events, affiliateEvent{
			Added:     true,
			ID:        a.GetId(),
			DataLen:   len(a.GetData()),
			Endpoints: len(a.GetEndpoints()),
			aff:       a,
		})
	}
	if s.first {
		s.first = false
	}
	return events
}

func (s *watchState) count() int { return len(s.affiliates) }
