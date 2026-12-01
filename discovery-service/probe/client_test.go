package main

import (
	"testing"
	"time"

	pb "github.com/siderolabs/discovery-api/api/v1alpha1/server/pb"
)

func TestParseEndpoint(t *testing.T) {
	for _, tc := range []struct {
		in       string
		insecure bool
		want     string
		wantPing bool
		wantErr  bool
	}{
		{in: "discovery.example.net", want: "discovery.example.net:443"},
		{in: "discovery.example.net:8443", want: "discovery.example.net:8443"},
		{in: "https://discovery.example.net/", want: "discovery.example.net:443"},
		{in: "http://localhost:3000", want: "localhost:3000", wantPing: true},
		{in: "http://discovery.local", want: "discovery.local:3000", wantPing: true},
		{in: "plain.local", insecure: true, want: "plain.local:3000", wantPing: true},
		{in: "", wantErr: true},
	} {
		got, plain, err := parseEndpoint(tc.in, tc.insecure)
		switch {
		case tc.wantErr && err == nil:
			t.Errorf("parseEndpoint(%q): expected error", tc.in)
		case !tc.wantErr && err != nil:
			t.Errorf("parseEndpoint(%q): %v", tc.in, err)
		case !tc.wantErr && (got != tc.want || plain != tc.wantPing):
			t.Errorf("parseEndpoint(%q) = (%q, plain=%v), want (%q, plain=%v)", tc.in, got, plain, tc.want, tc.wantPing)
		}
	}
}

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

func TestWatchStateApply(t *testing.T) {
	s := newWatchState()

	snapshot := s.apply(&pb.WatchResponse{Affiliates: []*pb.Affiliate{
		{Id: "a", Data: []byte("xx")},
		{Id: "b"},
	}})
	if s.first {
		t.Fatal("first flag should be cleared after the snapshot")
	}
	if len(snapshot) != 2 {
		t.Fatalf("snapshot events = %d, want 2", len(snapshot))
	}
	for _, ev := range snapshot {
		if !ev.Added {
			t.Fatalf("snapshot event %s not Added", ev.ID)
		}
	}

	join := s.apply(&pb.WatchResponse{Affiliates: []*pb.Affiliate{{Id: "c"}}})
	if len(join) != 1 || join[0].ID != "c" || !join[0].Added {
		t.Fatalf("join events = %+v", join)
	}

	leave := s.apply(&pb.WatchResponse{Deleted: true, Affiliates: []*pb.Affiliate{{Id: "a"}}})
	if len(leave) != 1 || leave[0].Added || leave[0].ID != "a" {
		t.Fatalf("leave events = %+v", leave)
	}

	// deleting an unknown affiliate produces nothing
	none := s.apply(&pb.WatchResponse{Deleted: true, Affiliates: []*pb.Affiliate{{Id: "zzz"}}})
	if len(none) != 0 {
		t.Fatalf("unknown delete events = %+v", none)
	}

	if s.count() != 2 { // b, c live
		t.Fatalf("live count = %d, want 2", s.count())
	}
}
