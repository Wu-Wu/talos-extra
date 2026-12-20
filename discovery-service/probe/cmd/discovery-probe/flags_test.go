package main

import (
	"testing"
	"time"
)

func TestDurationFlag(t *testing.T) {
	d := newDuration(30 * time.Second)
	if got := d.get(); got != 30*time.Second {
		t.Fatalf("default = %v, want 30s", got)
	}
	if err := d.Set("2m"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if got := d.get(); got != 2*time.Minute {
		t.Fatalf("after set = %v, want 2m", got)
	}
	if err := d.Set("bogus"); err == nil {
		t.Fatal("expected parse error")
	}
}

func TestResolveEnvRef(t *testing.T) {
	t.Setenv("PROBE_TEST_REF", "from-env")

	if v, err := resolveEnvRef("raw-value", "PROBE_TEST_REF"); err != nil || v != "raw-value" {
		t.Errorf("raw value must pass through, got %q, err %v", v, err)
	}
	if v, err := resolveEnvRef("env:PROBE_TEST_REF", "UNUSED"); err != nil || v != "from-env" {
		t.Errorf("env: must read the variable, got %q, err %v", v, err)
	}
	if _, err := resolveEnvRef("env:PROBE_TEST_UNSET_VAR", "UNUSED"); err == nil {
		t.Error("env: on an unset variable must be an error")
	}
	if v, err := resolveEnvRef("", "PROBE_TEST_REF"); err != nil || v != "from-env" {
		t.Errorf("empty value must fall back to the environment, got %q, err %v", v, err)
	}
	if v, err := resolveEnvRef("", "PROBE_TEST_UNSET_VAR"); err != nil || v != "" {
		t.Errorf("empty value with no fallback stays empty, got %q, err %v", v, err)
	}
}

func TestResolveEnvRefsFlags(t *testing.T) {
	t.Setenv("PROBE_TEST_REF", "from-env")
	t.Setenv("DISCOVERY_CLUSTER_SECRET", "fallback-secret")

	f := &commonFlags{clusterID: "env:PROBE_TEST_REF"}
	if err := f.resolveEnvRefs(); err != nil {
		t.Fatal(err)
	}
	if f.clusterID != "from-env" {
		t.Errorf("clusterID = %q, want env-resolved value", f.clusterID)
	}
	if f.secret != "fallback-secret" {
		t.Errorf("secret = %q, want the DISCOVERY_CLUSTER_SECRET fallback", f.secret)
	}
}
