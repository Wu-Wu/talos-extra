package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/Wu-Wu/talos-extra/discovery-service/probe/internal/probe"
)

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

	c, err := probe.Dial(common.endpoint, common.insecure, common.caFile)
	if err != nil {
		return err
	}
	defer c.Close()

	dec, err := decoderFromFlags(common)
	if err != nil {
		return err
	}

	return followWatch(c, common, dec, until.get())
}

// followWatch streams affiliate events. When limit > 0 the stream closes
// (successfully) after that duration; otherwise it runs until the stream
// dies or the process is interrupted. dec may be nil (no payload decoding).
func followWatch(c *probe.Client, common *commonFlags, dec *probe.Decoder, limit time.Duration) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if limit > 0 {
		go func() {
			time.Sleep(limit)
			cancel()
		}()
	}

	stream, err := c.OpenWatch(ctx, common.clusterID)
	if err != nil {
		return err
	}

	start := time.Now()
	state := probe.NewWatchState()
	fmt.Printf("watching %s (cluster %s)\n", c.Target(), common.clusterID)
	for {
		resp, err := stream.Recv()
		if errors.Is(err, io.EOF) || errors.Is(err, context.Canceled) {
			fmt.Printf("watch closed after %s (%d affiliate(s) live)\n",
				time.Since(start).Round(time.Second), state.Count())
			return nil
		}
		if err != nil {
			return fmt.Errorf("watch stream failed after %s: %w",
				time.Since(start).Round(time.Second), err)
		}
		snapshot := state.First()
		for _, ev := range state.Apply(resp) {
			printEvent(ev, snapshot, dec)
		}
	}
}
