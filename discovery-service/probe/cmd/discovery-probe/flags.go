package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"time"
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

// commonFlags registers the flags shared by all subcommands.
type commonFlags struct {
	endpoint  string
	clusterID string
	secret    string
	caFile    string
	timeout   durationFlag
	insecure  bool
}

func registerCommon(fs *flag.FlagSet, withCluster bool) *commonFlags {
	f := &commonFlags{}
	f.timeout = newDuration(30 * time.Second)
	fs.StringVar(&f.endpoint, "endpoint", "", "service endpoint (https://host[:port] or host:443)")
	fs.BoolVar(&f.insecure, "insecure", false, "plain-text h2c endpoint")
	fs.StringVar(&f.caFile, "ca-file", "", "PEM file with root certificate(s) to trust for TLS")
	fs.Var(&f.timeout, "timeout", "per-step timeout (default 30s)")
	if withCluster {
		fs.StringVar(&f.clusterID, "cluster-id", "", "cluster discovery ID to inspect (base64, from machine.discovery.config.cluster.id); env:NAME reads it from the environment")
		fs.StringVar(&f.secret, "cluster-secret", "", "base64 cluster discovery secret; decodes affiliate payloads; env:NAME reads it from the environment")
	}
	return f
}

// resolveEnvRefs resolves "env:NAME" values of the cluster flags and applies
// the DISCOVERY_CLUSTER_ID/DISCOVERY_CLUSTER_SECRET environment fallback
// when a flag is unset, keeping the secret off the command line (plain
// process arguments are visible in ps).
func (f *commonFlags) resolveEnvRefs() error {
	var err error
	if f.clusterID, err = resolveEnvRef(f.clusterID, "DISCOVERY_CLUSTER_ID"); err != nil {
		return err
	}
	f.secret, err = resolveEnvRef(f.secret, "DISCOVERY_CLUSTER_SECRET")
	return err
}

func resolveEnvRef(value, envName string) (string, error) {
	if name, ok := strings.CutPrefix(value, "env:"); ok {
		got, found := os.LookupEnv(name)
		if !found || got == "" {
			return "", fmt.Errorf("environment variable %s referenced as env: is not set", name)
		}
		return got, nil
	}
	if value == "" {
		if got := os.Getenv(envName); got != "" {
			return got, nil
		}
	}
	return value, nil
}
