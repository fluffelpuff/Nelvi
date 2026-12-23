package workspace

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// A workspace is owned by exactly one live client, even when multiple
// connections try to claim it through independently created Core managers.
func TestConcurrentClaimsHaveSingleWinnerAndFenceStaleHeartbeats(t *testing.T) {
	store, err := OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	session, err := store.Create(ctx, CreateInput{UserID: "alice", OrganizationID: "org"})
	if err != nil {
		t.Fatal(err)
	}
	const clients = 20
	var wg sync.WaitGroup
	grants := make(chan LeaseGrant, clients)
	failures := make(chan error, clients)
	start := make(chan struct{})
	for i := 0; i < clients; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			manager, err := NewLeaseManager(store, LeasePolicy{TTL: 120 * time.Second, RenewBefore: 40 * time.Second})
			if err != nil {
				failures <- err
				return
			}
			<-start
			grant, err := manager.Claim(ctx, LeaseClaim{
				SessionID: session.ID, UserID: "alice", OrganizationID: "org",
				ClientInstanceID: fmt.Sprintf("client-%d", i), ConnectionID: fmt.Sprintf("conn-%d", i),
			})
			if err == nil {
				grants <- grant
				return
			}
			if !errors.Is(err, ErrLeaseHeld) {
				failures <- err
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(grants)
	close(failures)
	for err := range failures {
		t.Fatalf("unexpected acquisition failure: %v", err)
	}
	winners := make([]LeaseGrant, 0)
	for grant := range grants {
		winners = append(winners, grant)
	}
	if len(winners) != 1 {
		t.Fatalf("concurrent clients claimed %d leases, expected exactly 1", len(winners))
	}
	winning := winners[0]
	if winning.Generation != 1 {
		t.Fatalf("initial generation = %d", winning.Generation)
	}
	// The winning client can acknowledge a heartbeat, while a copied grant
	// on another WebSocket connection must never refresh its lease.
	manager, err := NewLeaseManager(store, LeasePolicy{TTL: 120 * time.Second, RenewBefore: 40 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.RenewOnHeartbeat(ctx, winning, "stolen-connection"); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("stale heartbeat was not fenced: %v", err)
	}
	if renewed, err := manager.RenewOnHeartbeat(ctx, winning, winning.ConnectionID); err != nil || renewed.Generation != winning.Generation {
		t.Fatalf("valid heartbeat failed: renewed=%+v err=%v", renewed, err)
	}
}
