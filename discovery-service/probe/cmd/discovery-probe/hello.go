package main

import (
	"context"
	"flag"
	"fmt"
	"net"

	"github.com/Wu-Wu/talos-extra/discovery-service/probe/internal/probe"
)

func runHello(args []string) error {
	fs := flag.NewFlagSet("hello", flag.ExitOnError)
	common := registerCommon(fs, false)
	_ = fs.Parse(args)

	c, err := probe.Dial(common.endpoint, common.insecure, common.caFile)
	if err != nil {
		return err
	}
	defer c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), common.timeout.get())
	defer cancel()

	// Hello works with any cluster ID; use a synthetic one.
	resp, err := c.Hello(ctx, "probe-hello", "discovery-probe "+version)
	if err != nil {
		return err
	}

	fmt.Println("endpoint:  ", c.Target())
	fmt.Println("client ip: ", net.IP(resp.GetClientIp()).String())
	if r := resp.GetRedirect(); r != nil {
		fmt.Println("redirect:  ", r.GetEndpoint())
	}
	return nil
}
