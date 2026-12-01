package main

import (
	"os"
	"testing"
)

// TestSelftestAgainstLiveService runs the full selftest flow against a real
// discovery-service; it is skipped unless DISCOVERY_ENDPOINT is set. CI and
// `make integration` point it at a throwaway container.
func TestSelftestAgainstLiveService(t *testing.T) {
	endpoint := os.Getenv("DISCOVERY_ENDPOINT")
	if endpoint == "" {
		t.Skip("set DISCOVERY_ENDPOINT to run against a live discovery-service")
	}
	if err := runSelftest([]string{"--endpoint", endpoint, "--ttl", "3s"}); err != nil {
		t.Fatal(err)
	}
}
