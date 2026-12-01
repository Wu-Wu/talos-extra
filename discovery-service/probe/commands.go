package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"sort"
	"sync"
	"time"

	pb "github.com/siderolabs/discovery-api/api/v1alpha1/server/pb"
	"google.golang.org/protobuf/types/known/durationpb"
)

func runHello(args []string) error {
	fs := flag.NewFlagSet("hello", flag.ExitOnError)
	common := registerCommon(fs, false)
	_ = fs.Parse(args)

	c, err := dial(common.endpoint, common.insecure)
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

	if common.clusterID == "" {
		return fmt.Errorf("--cluster-id is required")
	}

	c, err := dial(common.endpoint, common.insecure)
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
		if err := printJSON(affiliates); err != nil {
			return err
		}
	} else {
		printTable(affiliates)
	}

	if *keepWatching {
		return followWatch(c, common, 0)
	}
	return nil
}

func runWatch(args []string) error {
	fs := flag.NewFlagSet("watch", flag.ExitOnError)
	common := registerCommon(fs, true)
	until := newDuration(0)
	fs.Var(&until, "until", "exit successfully after this duration (0 = forever)")
	_ = fs.Parse(args)

	if common.clusterID == "" {
		return fmt.Errorf("--cluster-id is required")
	}

	c, err := dial(common.endpoint, common.insecure)
	if err != nil {
		return err
	}
	defer c.close()

	return followWatch(c, common, until.get())
}

// followWatch streams affiliate events. When limit > 0 the stream closes
// (successfully) after that duration; otherwise it runs until the stream
// dies or the process is interrupted.
func followWatch(c *client, common *commonFlags, limit time.Duration) error {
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
			printEvent(ev, snapshot)
		}
	}
}

func printEvent(ev affiliateEvent, snapshot bool) {
	ts := time.Now().UTC().Format(time.RFC3339)
	if !ev.Added {
		fmt.Printf("%s LEAVE %s\n", ts, ev.ID)
		return
	}
	action := "JOIN"
	if snapshot {
		action = "HAS "
	}
	fmt.Printf("%s %s %s (data %d bytes, %d endpoints)\n", ts, action, ev.ID, ev.DataLen, ev.Endpoints)
}

func printTable(affiliates []*pb.Affiliate) {
	sort.Slice(affiliates, func(i, j int) bool { return affiliates[i].GetId() < affiliates[j].GetId() })
	fmt.Printf("%-40s %10s %10s\n", "ID", "DATA", "ENDPOINTS")
	for _, a := range affiliates {
		fmt.Printf("%-40s %10d %10d\n", a.GetId(), len(a.GetData()), len(a.GetEndpoints()))
	}
	fmt.Printf("%d affiliate(s)\n", len(affiliates))
}

func printJSON(affiliates []*pb.Affiliate) error {
	type jsonAffiliate struct {
		ID        string   `json:"id"`
		Data      string   `json:"data_b64"`
		Endpoints []string `json:"endpoints_b64"`
	}
	out := make([]jsonAffiliate, 0, len(affiliates))
	for _, a := range affiliates {
		eps := make([]string, 0, len(a.GetEndpoints()))
		for _, e := range a.GetEndpoints() {
			eps = append(eps, base64.StdEncoding.EncodeToString(e))
		}
		out = append(out, jsonAffiliate{
			ID:        a.GetId(),
			Data:      base64.StdEncoding.EncodeToString(a.GetData()),
			Endpoints: eps,
		})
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
	_ = fs.Parse(args)

	suffix := randomSuffix()
	clusterID := "probe-selftest-" + suffix
	nodeA, nodeB := "probe-node-a", "probe-node-b"

	c, err := dial(common.endpoint, common.insecure)
	if err != nil {
		return err
	}
	defer c.close()

	fmt.Printf("selftest against %s (cluster %s, ttl %s)\n", c.conn.Target(), clusterID, ttl.get())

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
		{"ttl expiry", func(ctx context.Context) error {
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
		}},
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
