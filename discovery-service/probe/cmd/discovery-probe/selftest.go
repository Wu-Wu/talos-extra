package main

import (
	"context"
	"crypto/aes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"flag"
	"fmt"
	"net/netip"
	"sync"
	"time"

	clientpb "github.com/siderolabs/discovery-api/api/v1alpha1/client/pb"
	pb "github.com/siderolabs/discovery-api/api/v1alpha1/server/pb"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/Wu-Wu/talos-extra/discovery-service/probe/internal/probe"
)

// eventCollector consumes a Watch stream into a shared state and a slice of
// observed events, so the selftest can assert on join/leave deltas.
type eventCollector struct {
	mu     sync.Mutex
	state  *probe.WatchState
	events []probe.Event
	err    error
}

func newEventCollector(stream interface {
	Recv() (*pb.WatchResponse, error)
}) *eventCollector {
	ec := &eventCollector{state: probe.NewWatchState()}
	go func() {
		for {
			resp, err := stream.Recv()
			if err != nil {
				ec.mu.Lock()
				ec.err = err
				ec.mu.Unlock()
				return
			}
			ec.mu.Lock()
			ec.events = append(ec.events, ec.state.Apply(resp)...)
			ec.mu.Unlock()
		}
	}()
	return ec
}

// expect blocks until an event matches pred or the timeout expires.
func (ec *eventCollector) expect(what string, timeout time.Duration, pred func(probe.Event) bool) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		ec.mu.Lock()
		streamErr := ec.err
		for _, ev := range ec.events {
			if pred(ev) {
				ec.mu.Unlock()
				return nil
			}
		}
		ec.mu.Unlock()
		if streamErr != nil {
			return fmt.Errorf("watch stream died: %w", streamErr)
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for %s", what)
}

func runSelftest(args []string) error {
	fs := flag.NewFlagSet("selftest", flag.ExitOnError)
	common := registerCommon(fs, false)
	ttl := newDuration(5 * time.Second)
	fs.Var(&ttl, "ttl", "affiliate TTL used for the synthetic entries")
	fast := fs.Bool("fast", false, "skip the TTL expiry step (for periodic monitoring)")
	_ = fs.Parse(args)

	suffix := randomSuffix()
	clusterID := "probe-selftest-" + suffix
	nodeA, nodeB, nodeC := "probe-node-a", "probe-node-b", "probe-node-c"

	// throwaway key for the encrypted round-trip step
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	dec, err := probe.NewDecoder(base64.StdEncoding.EncodeToString(key))
	if err != nil {
		return err
	}
	ipC := netip.MustParseAddr("192.0.2.77")
	encryptedData, err := probe.EncryptAffiliateData(block, &clientpb.Affiliate{
		NodeId:          nodeC,
		Addresses:       [][]byte{ipC.AsSlice()},
		Hostname:        "probe-c",
		MachineType:     "worker",
		OperatingSystem: "Talos",
	})
	if err != nil {
		return err
	}
	encryptedEps, err := probe.EncryptEndpoints(block, []*clientpb.Endpoint{
		{Ip: ipC.AsSlice(), Port: 51820},
	})
	if err != nil {
		return err
	}

	c, err := probe.Dial(common.endpoint, common.insecure, common.caFile)
	if err != nil {
		return err
	}
	defer c.Close()

	fmt.Printf("selftest against %s (cluster %s, ttl %s, fast=%v)\n", c.Target(), clusterID, ttl.get(), *fast)

	// Open the watch first so mutations show up as stream deltas.
	watchCtx, watchCancel := context.WithCancel(context.Background())
	defer watchCancel()
	stream, err := c.OpenWatch(watchCtx, clusterID)
	if err != nil {
		return err
	}
	ec := newEventCollector(stream)

	joined := func(id string) func(probe.Event) bool {
		return func(ev probe.Event) bool { return ev.Added && ev.ID == id }
	}
	left := func(id string) func(probe.Event) bool {
		return func(ev probe.Event) bool { return !ev.Added && ev.ID == id }
	}

	type step struct {
		name string
		fn   func(context.Context) error
	}
	steps := []step{
		{"hello", func(ctx context.Context) error {
			_, err := c.Hello(ctx, clusterID, "discovery-probe "+version)
			return err
		}},
		{"affiliate update (create)", func(ctx context.Context) error {
			return c.AffiliateUpdate(ctx, &pb.AffiliateUpdateRequest{
				ClusterId:     clusterID,
				AffiliateId:   nodeA,
				AffiliateData: []byte("probe-data-" + suffix),
				Ttl:           durationpb.New(ttl.get()),
			})
		}},
		{"list shows the affiliate", func(ctx context.Context) error {
			live, err := c.List(ctx, clusterID)
			if err != nil {
				return err
			}
			for _, a := range live {
				if a.GetId() == nodeA {
					return nil
				}
			}
			return fmt.Errorf("%s not present in List", nodeA)
		}},
		{"watch saw the join", func(_ context.Context) error {
			return ec.expect("JOIN "+nodeA, 10*time.Second, joined(nodeA))
		}},
		{"affiliate update (merge endpoints)", func(ctx context.Context) error {
			return c.AffiliateUpdate(ctx, &pb.AffiliateUpdateRequest{
				ClusterId:          clusterID,
				AffiliateId:        nodeA,
				AffiliateEndpoints: [][]byte{{198, 51, 100, 1}},
				Ttl:                durationpb.New(ttl.get()),
			})
		}},
		{"second affiliate update", func(ctx context.Context) error {
			return c.AffiliateUpdate(ctx, &pb.AffiliateUpdateRequest{
				ClusterId:     clusterID,
				AffiliateId:   nodeB,
				AffiliateData: []byte("probe-data-b"),
				Ttl:           durationpb.New(ttl.get()),
			})
		}},
		{"watch saw the second join", func(_ context.Context) error {
			return ec.expect("JOIN "+nodeB, 10*time.Second, joined(nodeB))
		}},
		{"affiliate update (encrypted)", func(ctx context.Context) error {
			return c.AffiliateUpdate(ctx, &pb.AffiliateUpdateRequest{
				ClusterId:          clusterID,
				AffiliateId:        nodeC,
				AffiliateData:      encryptedData,
				AffiliateEndpoints: encryptedEps,
				Ttl:                durationpb.New(ttl.get()),
			})
		}},
		{"encrypted round-trip decodes back", func(ctx context.Context) error {
			live, err := c.List(ctx, clusterID)
			if err != nil {
				return err
			}
			for _, a := range live {
				if a.GetId() != nodeC {
					continue
				}
				aff, err := dec.AffiliateData(a.GetData())
				if err != nil {
					return fmt.Errorf("data: %w", err)
				}
				if aff.GetHostname() != "probe-c" || aff.GetMachineType() != "worker" ||
					probe.FormatIPs(aff.GetAddresses()) != "192.0.2.77" {
					return fmt.Errorf("decoded affiliate mismatch: %+v", aff)
				}
				eps, err := dec.Endpoints(a.GetEndpoints())
				if err != nil {
					return fmt.Errorf("endpoints: %w", err)
				}
				if len(eps) != 1 || eps[0].GetPort() != 51820 || probe.FormatIP(eps[0].GetIp()) != "192.0.2.77" {
					return fmt.Errorf("decoded endpoints mismatch: %+v", eps)
				}
				return nil
			}
			return fmt.Errorf("%s not present in List", nodeC)
		}},
		{"affiliate delete", func(ctx context.Context) error {
			return c.AffiliateDelete(ctx, &pb.AffiliateDeleteRequest{
				ClusterId:   clusterID,
				AffiliateId: nodeA,
			})
		}},
		{"watch saw the leave", func(_ context.Context) error {
			return ec.expect("LEAVE "+nodeA, 10*time.Second, left(nodeA))
		}},
		{"list reflects the delete", func(ctx context.Context) error {
			live, err := c.List(ctx, clusterID)
			if err != nil {
				return err
			}
			for _, a := range live {
				if a.GetId() == nodeA {
					return fmt.Errorf("%s still present after AffiliateDelete", nodeA)
				}
			}
			return nil
		}},
	}

	if !*fast {
		steps = append(steps,
			step{"ttl expiry", func(ctx context.Context) error {
				// affiliates are dropped by the GC tick after their TTL expires
				// (discovery-service --gc-interval, default 1m), so the observed
				// removal lands anywhere in (ttl, ttl + gc-interval]
				deadline := time.Now().Add(ttl.get() + 90*time.Second)
				for time.Now().Before(deadline) {
					live, err := c.List(ctx, clusterID)
					if err != nil {
						return err
					}
					if len(live) == 0 {
						return nil
					}
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-time.After(time.Second):
					}
				}
				return fmt.Errorf("affiliates did not expire within TTL")
			}})
	}

	failed := 0
	for _, s := range steps {
		// generous budget: the TTL step legitimately waits out ttl + a GC interval
		ctx, cancel := context.WithTimeout(context.Background(), common.timeout.get()+ttl.get()+90*time.Second)
		err := s.fn(ctx)
		cancel()
		if err != nil {
			fmt.Printf("FAIL  %s: %v\n", s.name, err)
			failed++
			continue
		}
		fmt.Printf("ok    %s\n", s.name)
	}

	if failed > 0 {
		return fmt.Errorf("%d/%d steps failed", failed, len(steps))
	}
	fmt.Println("selftest: all steps passed")
	return nil
}

func randomSuffix() string {
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		panic(err)
	}
	return hex.EncodeToString(buf)
}
