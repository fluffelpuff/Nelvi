package cluster

import (
	"context"
	"testing"
	"time"
)

func TestLocalRegistryHeartbeatAndCleanup(t *testing.T) {
	r := NewLocal()
	now := time.Now().UTC()
	if err := r.Heartbeat(context.Background(), Node{ID: "core-a", Kind: NodeCore, StartedAt: now.Add(-time.Minute), LastSeenAt: now}); err != nil {
		t.Fatal(err)
	}
	items, err := r.List(context.Background(), now.Add(-time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != "core-a" {
		t.Fatalf("items=%#v", items)
	}
	if n, err := r.Cleanup(context.Background(), now.Add(time.Second)); err != nil || n != 1 {
		t.Fatalf("cleanup=%d err=%v", n, err)
	}
}
