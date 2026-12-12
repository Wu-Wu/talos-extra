package main

import (
	"context"
	"crypto/aes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strconv"
	"sync"
	"time"

	clientpb "github.com/siderolabs/discovery-api/api/v1alpha1/client/pb"
	pb "github.com/siderolabs/discovery-api/api/v1alpha1/server/pb"
	"google.golang.org/protobuf/types/known/durationpb"
)

func runHello(args []string) error {
	fs := flag.NewFlagSet("hello", flag.ExitOnError)
	common := registerCommon(fs, false)
	_ = fs.Parse(args)

	c, err := dial(common.endpoint, common.insecure, common.caFile)
	if err != nil {
		return err
	}
	defer c.close()

	ctx, cancel := context.WithTimeout(context.Background(), common.timeout.get())
	defer cancel()

	// Hello works with any cluster ID; use a synthetic one.
	resp, err := c.hello(ctx, "probe-hello")
	if err != nil {
		return err
	}

	fmt.Println("endpoint:  ", c.conn.Target())
	fmt.Println("client ip: ", net.IP(resp.GetClientIp()).String())
	if r := resp.GetRedirect(); r != nil {
		fmt.Println("redirect:  ", r.GetEndpoint())
	}
	return nil
}

func runWho(args []string) error {
	fs := flag.NewFlagSet("who", flag.ExitOnError)
	common := registerCommon(fs, true)
	jsonOut := fs.Bool("json", false, "machine-readable output")
	keepWatching := fs.Bool("watch", false, "keep following changes after the snapshot")
	_ = fs.Parse(args)

	if err := common.resolveEnvRefs(); err != nil {
		return err
	}
	if common.clusterID == "" {
		return fmt.Errorf("--cluster-id is required")
	}
	dec, err := decoderFromFlags(common)
	if err != nil {
		return err
	}

	c, err := dial(common.endpoint, common.insecure, common.caFile)
	if err != nil {
		return err
	}
	defer c.close()

	ctx, cancel := context.WithTimeout(context.Background(), common.timeout.get())
	affiliates, err := c.list(ctx, common.clusterID)
	cancel()
	if err != nil {
		return err
	}

	if *jsonOut {
		if err := printJSON(affiliates, dec); err != nil {
			return err
		}
	} else {
		printTable(affiliates, dec)
		fmt.Printf("%d affiliate(s)\n", len(affiliates))
	}

	if *keepWatching {
		return followWatch(c, common, dec, 0)
	}
	return nil
}

func runWatch(args []string) error {
	fs := flag.NewFlagSet("watch", flag.ExitOnError)
	common := registerCommon(fs, true)
	until := newDuration(0)
	fs.Var(&until, "until", "exit successfully after this duration (0 = forever)")
	_ = fs.Parse(args)

	if err := common.resolveEnvRefs(); err != nil {
		return err
	}
	if common.clusterID == "" {
		return fmt.Errorf("--cluster-id is required")
	}

	c, err := dial(common.endpoint, common.insecure, common.caFile)
	if err != nil {
		return err
	}
	defer c.close()

	dec, err := decoderFromFlags(common)
	if err != nil {
		return err
	}

	return followWatch(c, common, dec, until.get())
}

// decoderFromFlags builds the payload decoder when --cluster-secret is set;
// a malformed secret is a hard error, an absent one disables decoding.
func decoderFromFlags(f *commonFlags) (*decoder, error) {
	if f.secret == "" {
		return nil, nil
	}
	return newDecoder(f.secret)
}

// followWatch streams affiliate events. When limit > 0 the stream closes
// (successfully) after that duration; otherwise it runs until the stream
// dies or the process is interrupted. dec may be nil (no payload decoding).
func followWatch(c *client, common *commonFlags, dec *decoder, limit time.Duration) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if limit > 0 {
		go func() {
			time.Sleep(limit)
			cancel()
		}()
	}

	stream, err := c.openWatch(ctx, common.clusterID)
	if err != nil {
		return err
	}

	start := time.Now()
	state := newWatchState()
	fmt.Printf("watching %s (cluster %s)\n", c.conn.Target(), common.clusterID)
	for {
		resp, err := stream.Recv()
		if err == io.EOF || err == context.Canceled {
			fmt.Printf("watch closed after %s (%d affiliate(s) live)\n",
				time.Since(start).Round(time.Second), state.count())
			return nil
		}
		if err != nil {
			return fmt.Errorf("watch stream failed after %s: %w",
				time.Since(start).Round(time.Second), err)
		}
		snapshot := state.first
		for _, ev := range state.apply(resp) {
			printEvent(ev, snapshot, dec)
		}
	}
}

func printEvent(ev affiliateEvent, snapshot bool, dec *decoder) {
	ts := time.Now().UTC().Format(time.RFC3339)
	if !ev.Added {
		fmt.Printf("%s LEAVE %s\n", ts, ev.ID)
		return
	}
	action := "JOIN"
	if snapshot {
		action = "HAS "
	}
	if dec == nil || ev.aff == nil {
		fmt.Printf("%s %s %s (data %d bytes, %d endpoints)\n", ts, action, ev.ID, ev.DataLen, ev.Endpoints)
		return
	}
	suffix := ""
	if aff, err := dec.affiliateData(ev.aff.GetData()); err == nil {
		suffix = fmt.Sprintf(" %s %s %s [%s]", orDash(aff.GetMachineType()), orDash(aff.GetOperatingSystem()),
			orDash(aff.GetHostname()), orDash(formatIPs(aff.GetAddresses())))
	} else {
		suffix = " undecodable"
	}
	fmt.Printf("%s %s %s%s\n", ts, action, ev.ID, suffix)
}

func printJSON(affiliates []*pb.Affiliate, dec *decoder) error {
	type jsonKubeSpan struct {
		PublicKey string `json:"public_key,omitempty"`
		Address   string `json:"address,omitempty"`
	}
	type decodedAffiliate struct {
		NodeID      string        `json:"node_id,omitempty"`
		Addresses   []string      `json:"addresses,omitempty"`
		Hostname    string        `json:"hostname,omitempty"`
		Nodename    string        `json:"nodename,omitempty"`
		MachineType string        `json:"machine_type,omitempty"`
		OS          string        `json:"operating_system,omitempty"`
		KubeSpan    *jsonKubeSpan `json:"kubespan,omitempty"`
		Endpoints   []string      `json:"endpoints,omitempty"`
	}
	type jsonAffiliate struct {
		ID        string            `json:"id"`
		Data      string            `json:"data_b64"`
		Endpoints []string          `json:"endpoints_b64"`
		Decoded   *decodedAffiliate `json:"decoded,omitempty"`
	}
	out := make([]jsonAffiliate, 0, len(affiliates))
	for _, a := range affiliates {
		item := jsonAffiliate{
			ID:   a.GetId(),
			Data: base64.StdEncoding.EncodeToString(a.GetData()),
		}
		for _, e := range a.GetEndpoints() {
			item.Endpoints = append(item.Endpoints, base64.StdEncoding.EncodeToString(e))
		}
		if dec != nil {
			d := &decodedAffiliate{}
			if aff, err := dec.affiliateData(a.GetData()); err == nil {
				d.NodeID = aff.GetNodeId()
				d.Hostname = aff.GetHostname()
				d.Nodename = aff.GetNodename()
				d.MachineType = aff.GetMachineType()
				d.OS = aff.GetOperatingSystem()
				for _, raw := range aff.GetAddresses() {
					d.Addresses = append(d.Addresses, formatIP(raw))
				}
				if ks := aff.GetKubespan(); ks != nil {
					d.KubeSpan = &jsonKubeSpan{PublicKey: ks.GetPublicKey(), Address: formatIP(ks.GetAddress())}
				}
			} else {
				d = nil
			}
			if eps, err := dec.endpoints(a.GetEndpoints()); err == nil {
				if d == nil {
					d = &decodedAffiliate{}
				}
				for _, ep := range eps {
					d.Endpoints = append(d.Endpoints, net.JoinHostPort(formatIP(ep.GetIp()), strconv.Itoa(int(ep.GetPort()))))
				}
			}
			item.Decoded = d
		}
		out = append(out, item)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

// eventCollector consumes a Watch stream into a shared state and a slice of
// observed events, so the selftest can assert on join/leave deltas.
type eventCollector struct {
	mu     sync.Mutex
	state  *watchState
	events []affiliateEvent
	err    error
}

func newEventCollector(stream interface {
	Recv() (*pb.WatchResponse, error)
}) *eventCollector {
	ec := &eventCollector{state: newWatchState()}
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
			ec.events = append(ec.events, ec.state.apply(resp)...)
			ec.mu.Unlock()
		}
	}()
	return ec
}

// expect blocks until an event matches pred or the timeout expires.
func (ec *eventCollector) expect(what string, timeout time.Duration, pred func(affiliateEvent) bool) error {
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
	dec := &decoder{block: block}
	ipC := netip.MustParseAddr("192.0.2.77")
	encryptedData, err := encryptAffiliateData(block, &clientpb.Affiliate{
		NodeId:          nodeC,
		Addresses:       [][]byte{ipC.AsSlice()},
		Hostname:        "probe-c",
		MachineType:     "worker",
		OperatingSystem: "Talos",
	})
	if err != nil {
		return err
	}
	encryptedEps, err := encryptEndpoints(block, []*clientpb.Endpoint{
		{Ip: ipC.AsSlice(), Port: 51820},
	})
	if err != nil {
		return err
	}

	c, err := dial(common.endpoint, common.insecure, common.caFile)
	if err != nil {
		return err
	}
	defer c.close()

	fmt.Printf("selftest against %s (cluster %s, ttl %s, fast=%v)\n", c.conn.Target(), clusterID, ttl.get(), *fast)

	// Open the watch first so mutations show up as stream deltas.
	watchCtx, watchCancel := context.WithCancel(context.Background())
	defer watchCancel()
	stream, err := c.openWatch(watchCtx, clusterID)
	if err != nil {
		return err
	}
	ec := newEventCollector(stream)

	joined := func(id string) func(affiliateEvent) bool {
		return func(ev affiliateEvent) bool { return ev.Added && ev.ID == id }
	}
	left := func(id string) func(affiliateEvent) bool {
		return func(ev affiliateEvent) bool { return !ev.Added && ev.ID == id }
	}

	type step struct {
		name string
		fn   func(context.Context) error
	}
	steps := []step{
		{"hello", func(ctx context.Context) error {
			_, err := c.hello(ctx, clusterID)
			return err
		}},
		{"affiliate update (create)", func(ctx context.Context) error {
			_, err := c.cluster.AffiliateUpdate(ctx, &pb.AffiliateUpdateRequest{
				ClusterId:     clusterID,
				AffiliateId:   nodeA,
				AffiliateData: []byte("probe-data-" + suffix),
				Ttl:           durationpb.New(ttl.get()),
			})
			return err
		}},
		{"list shows the affiliate", func(ctx context.Context) error {
			live, err := c.list(ctx, clusterID)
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
			_, err := c.cluster.AffiliateUpdate(ctx, &pb.AffiliateUpdateRequest{
				ClusterId:          clusterID,
				AffiliateId:        nodeA,
				AffiliateEndpoints: [][]byte{{198, 51, 100, 1}},
				Ttl:                durationpb.New(ttl.get()),
			})
			return err
		}},
		{"second affiliate update", func(ctx context.Context) error {
			_, err := c.cluster.AffiliateUpdate(ctx, &pb.AffiliateUpdateRequest{
				ClusterId:     clusterID,
				AffiliateId:   nodeB,
				AffiliateData: []byte("probe-data-b"),
				Ttl:           durationpb.New(ttl.get()),
			})
			return err
		}},
		{"watch saw the second join", func(_ context.Context) error {
			return ec.expect("JOIN "+nodeB, 10*time.Second, joined(nodeB))
		}},
		{"affiliate update (encrypted)", func(ctx context.Context) error {
			_, err := c.cluster.AffiliateUpdate(ctx, &pb.AffiliateUpdateRequest{
				ClusterId:          clusterID,
				AffiliateId:        nodeC,
				AffiliateData:      encryptedData,
				AffiliateEndpoints: encryptedEps,
				Ttl:                durationpb.New(ttl.get()),
			})
			return err
		}},
		{"encrypted round-trip decodes back", func(ctx context.Context) error {
			live, err := c.list(ctx, clusterID)
			if err != nil {
				return err
			}
			for _, a := range live {
				if a.GetId() != nodeC {
					continue
				}
				aff, err := dec.affiliateData(a.GetData())
				if err != nil {
					return fmt.Errorf("data: %w", err)
				}
				if aff.GetHostname() != "probe-c" || aff.GetMachineType() != "worker" ||
					formatIPs(aff.GetAddresses()) != "192.0.2.77" {
					return fmt.Errorf("decoded affiliate mismatch: %+v", aff)
				}
				eps, err := dec.endpoints(a.GetEndpoints())
				if err != nil {
					return fmt.Errorf("endpoints: %w", err)
				}
				if len(eps) != 1 || eps[0].GetPort() != 51820 || formatIP(eps[0].GetIp()) != "192.0.2.77" {
					return fmt.Errorf("decoded endpoints mismatch: %+v", eps)
				}
				return nil
			}
			return fmt.Errorf("%s not present in List", nodeC)
		}},
		{"affiliate delete", func(ctx context.Context) error {
			_, err := c.cluster.AffiliateDelete(ctx, &pb.AffiliateDeleteRequest{
				ClusterId:   clusterID,
				AffiliateId: nodeA,
			})
			return err
		}},
		{"watch saw the leave", func(_ context.Context) error {
			return ec.expect("LEAVE "+nodeA, 10*time.Second, left(nodeA))
		}},
		{"list reflects the delete", func(ctx context.Context) error {
			live, err := c.list(ctx, clusterID)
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
					live, err := c.list(ctx, clusterID)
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
