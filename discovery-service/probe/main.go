// discovery-probe: a small CLI for Talos Discovery Service deployments.
//
// Subcommands:
//
//	hello     — handshake; shows the client IP as the service sees it
//	who       — list registered affiliates of a cluster (--json for scripts)
//	watch     — stream affiliate join/leave events
//	selftest  — synthetic CRUD round-trip on a throwaway cluster ID
//	version   — print the build version
package main

import (
	"flag"
	"fmt"
	"os"
	"time"
)

// version is overridden at build time with -ldflags -X main.version=...
var version = "dev"

const usage = `discovery-probe - probe a Talos Discovery Service endpoint

Usage:
  discovery-probe <command> [flags]

Commands:
  hello      Handshake with the service, print the seen client IP
  who        List affiliates registered in a cluster (--json for machine output)
  watch      Follow affiliate join/leave events on a cluster
  selftest   Full round-trip on a synthetic cluster (update/list/watch/delete/TTL)
  version    Print the version

Common flags:
  --endpoint URL        service endpoint, https://host[:port] or host:443 (default)
  --cluster-id B64    cluster discovery ID; a base64 string from
                        machine.discovery.config.cluster.id (required for
                        who/watch)
  --cluster-secret B64  base64 cluster discovery secret; when set, who/watch
                        decrypt affiliate data and endpoints (keep the secret
                        off shared machines: command lines are visible in ps)
  --timeout D           overall per-step timeout (default 30s)
  --insecure            plain-text h2c endpoint (no TLS); http:// implies it

Examples:
  discovery-probe hello --endpoint discovery.example.net
  discovery-probe who --endpoint discovery.example.net --cluster-id <base64-id>
  discovery-probe who --endpoint discovery.example.net --cluster-id <base64-id> \
      --cluster-secret <base64>
  discovery-probe selftest --endpoint http://localhost:3000
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}

	cmd := os.Args[1]
	args := os.Args[2:]

	var err error
	switch cmd {
	case "hello":
		err = runHello(args)
	case "who":
		err = runWho(args)
	case "watch":
		err = runWatch(args)
	case "selftest":
		err = runSelftest(args)
	case "version", "--version":
		fmt.Println(version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// commonFlags registers the flags shared by all subcommands.
type commonFlags struct {
	endpoint  string
	clusterID string
	secret    string
	timeout   durationFlag
	insecure  bool
}

func registerCommon(fs *flag.FlagSet, withCluster bool) *commonFlags {
	f := &commonFlags{}
	f.timeout = newDuration(30 * time.Second)
	fs.StringVar(&f.endpoint, "endpoint", "", "service endpoint (https://host[:port] or host:443)")
	fs.BoolVar(&f.insecure, "insecure", false, "plain-text h2c endpoint")
	fs.Var(&f.timeout, "timeout", "per-step timeout (default 30s)")
	if withCluster {
		fs.StringVar(&f.clusterID, "cluster-id", "", "cluster discovery ID to inspect (base64, from machine.discovery.config.cluster.id)")
		fs.StringVar(&f.secret, "cluster-secret", "", "base64 cluster discovery secret; decodes affiliate payloads")
	}
	return f
}
