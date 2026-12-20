package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"os"
	"strconv"

	pb "github.com/siderolabs/discovery-api/api/v1alpha1/server/pb"

	"github.com/Wu-Wu/talos-extra/discovery-service/probe/internal/probe"
)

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

	c, err := probe.Dial(common.endpoint, common.insecure, common.caFile)
	if err != nil {
		return err
	}
	defer c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), common.timeout.get())
	affiliates, err := c.List(ctx, common.clusterID)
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

// decoderFromFlags builds the payload decoder when --cluster-secret is set;
// a malformed secret is a hard error, an absent one disables decoding.
func decoderFromFlags(f *commonFlags) (*probe.Decoder, error) {
	if f.secret == "" {
		return nil, nil
	}
	return probe.NewDecoder(f.secret)
}

func printJSON(affiliates []*pb.Affiliate, dec *probe.Decoder) error {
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
			if aff, err := dec.AffiliateData(a.GetData()); err == nil {
				d.NodeID = aff.GetNodeId()
				d.Hostname = aff.GetHostname()
				d.Nodename = aff.GetNodename()
				d.MachineType = aff.GetMachineType()
				d.OS = aff.GetOperatingSystem()
				for _, raw := range aff.GetAddresses() {
					d.Addresses = append(d.Addresses, probe.FormatIP(raw))
				}
				if ks := aff.GetKubespan(); ks != nil {
					d.KubeSpan = &jsonKubeSpan{PublicKey: ks.GetPublicKey(), Address: probe.FormatIP(ks.GetAddress())}
				}
			} else {
				d = nil
			}
			if eps, err := dec.Endpoints(a.GetEndpoints()); err == nil {
				if d == nil {
					d = &decodedAffiliate{}
				}
				for _, ep := range eps {
					d.Endpoints = append(d.Endpoints, net.JoinHostPort(probe.FormatIP(ep.GetIp()), strconv.Itoa(int(ep.GetPort()))))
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
