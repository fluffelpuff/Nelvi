package server

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/eventbus"
	"nelvi/internal/lockservice"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

type lostBundleCommitLock struct{ failAt int }

func (l lostBundleCommitLock) Acquire(ctx context.Context, key string) (lockservice.Guard, error) {
	calls := 0
	return lockservice.NewGuard(ctx, func() {}, time.Hour, func(context.Context) error {
		calls++
		if calls >= l.failAt {
			return errors.New("simulated lost bundle lock")
		}
		return nil
	}), nil
}
func TestS101BundleRPCRejectsLostGuard(t *testing.T) {
	db := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: writeRuntimeBundle(t), StaticDir: t.TempDir(), EventReplayCapacity: 32}, db)
	if err != nil {
		t.Fatal(err)
	}
	admin, ok := mustContextualUserRead(t, db, mustListUsers(t, db)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("admin missing")
	}
	before, err := s.installer.List()
	if err != nil || len(before) != 1 || !before[0].Enabled {
		t.Fatalf("unexpected fixture: %+v %v", before, err)
	}
	generation := s.currentRegistry().Generation()
	s.locks = lostBundleCommitLock{failAt: 2}
	params, _ := json.Marshal(map[string]string{"id": before[0].ID})
	rc := &requestContext{Context: context.Background(), request: protocol.Request{ID: "bundle-guard", Method: "bundles.disable", Params: params}}
	result, handled := s.dispatchCoreModel(rc, admin)
	if !handled || result.response.OK || result.response.Error == nil || result.response.Error.Category != "unavailable" {
		t.Fatalf("unexpected result: %+v", result.response)
	}
	after, err := s.installer.List()
	if err != nil || len(after) != 1 || !after[0].Enabled {
		t.Fatalf("bundle changed: %+v %v", after, err)
	}
	if s.currentRegistry().Generation() != generation {
		t.Fatal("registry published despite guard loss")
	}
	// A new authorized operation must still succeed.
	s.locks = lockservice.NewLocal()
	result, handled = s.dispatchCoreModel(rc, admin)
	if !handled || !result.response.OK {
		t.Fatalf("retry failed: %+v", result.response)
	}
	after, err = s.installer.List()
	if err != nil || len(after) != 1 || after[0].Enabled {
		t.Fatalf("disable failed: %+v %v", after, err)
	}
}

func TestS101BundleRPCReportsCommittedMutationWithoutRegistryPublication(t *testing.T) {
	db := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: writeRuntimeBundle(t), StaticDir: t.TempDir(), EventReplayCapacity: 32}, db)
	if err != nil {
		t.Fatal(err)
	}
	admin, ok := mustContextualUserRead(t, db, mustListUsers(t, db)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("admin missing")
	}
	before, err := s.installer.List()
	if err != nil || len(before) != 1 {
		t.Fatalf("unexpected fixture: %+v %v", before, err)
	}
	generation := s.currentRegistry().Generation()
	// The installer entry and state-file commit probes pass; registry publication fails.
	s.locks = lostBundleCommitLock{failAt: 3}
	params, _ := json.Marshal(map[string]string{"id": before[0].ID})
	rc := &requestContext{Context: context.Background(), request: protocol.Request{ID: "bundle-guard", Method: "bundles.disable", Params: params}}
	result, handled := s.dispatchCoreModel(rc, admin)
	if !handled || result.response.OK || result.response.Error == nil || result.response.Error.Retryable {
		t.Fatalf("unexpected result: %+v", result.response)
	}
	details, ok := result.response.Error.Details.(map[string]any)
	if !ok || details["committed"] != true {
		t.Fatalf("committed mutation not disclosed: %+v", result.response.Error)
	}
	after, err := s.installer.List()
	if err != nil || len(after) != 1 || after[0].Enabled {
		t.Fatalf("state commit missing: %+v %v", after, err)
	}
	if s.currentRegistry().Generation() != generation {
		t.Fatal("registry published despite guard loss")
	}
	s.locks = lockservice.NewLocal()
	if err := s.reconcileBundleRegistry(context.Background()); err != nil {
		t.Fatalf("automatic registry recovery failed: %v", err)
	}
	if s.currentRegistry().Generation() != generation+1 {
		t.Fatal("registry did not recover")
	}
	if err := s.reconcileBundleRegistry(context.Background()); err != nil || s.currentRegistry().Generation() != generation+1 {
		t.Fatalf("unchanged registry was rebuilt: %v", err)
	}
	// The existing cluster event consumer must not acknowledge a failed registry reload.
	event := protocol.Event{Topic: "nelvi.registry.reloaded", Data: map[string]any{"originNode": "other-node"}}
	s.locks = failingCoordinationLock{}
	if err := s.deliverEvent(event); err == nil {
		t.Fatal("failed registry reload was acknowledged")
	}
	s.locks = lockservice.NewLocal()
	if err := s.deliverEvent(event); err != nil {
		t.Fatalf("authorized replay failed: %v", err)
	}
	if s.currentRegistry().Generation() != generation+2 {
		t.Fatal("registry did not recover from remote event")
	}
}

type unavailableBundleEventBus struct{ eventbus.Bus }

func (unavailableBundleEventBus) PublishScoped(context.Context, string, string, string, any) (protocol.Event, error) {
	return protocol.Event{}, errors.New("event bus unavailable")
}

func TestS101RegistryNotificationRetriedWithoutAnotherMutation(t *testing.T) {
	db := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: writeRuntimeBundle(t), StaticDir: t.TempDir(), EventReplayCapacity: 32}, db)
	if err != nil {
		t.Fatal(err)
	}
	admin, ok := mustContextualUserRead(t, db, mustListUsers(t, db)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("admin missing")
	}
	before, err := s.installer.List()
	if err != nil || len(before) != 1 {
		t.Fatalf("unexpected fixture: %+v %v", before, err)
	}
	originalBus := s.eventBus
	s.eventBus = unavailableBundleEventBus{originalBus}
	params, _ := json.Marshal(map[string]string{"id": before[0].ID})
	rc := &requestContext{Context: context.Background(), request: protocol.Request{ID: "bundle-event", Method: "bundles.disable", Params: params}}
	result, _ := s.dispatchCoreModel(rc, admin)
	if result.response.OK || result.response.Error == nil || result.response.Error.Retryable || !s.registryPublishPending.Load() {
		t.Fatalf("unexpected result: %+v", result.response)
	}
	generation := s.currentRegistry().Generation()
	s.eventBus = originalBus
	if err := s.reconcileBundleRegistry(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.registryPublishPending.Load() || s.currentRegistry().Generation() != generation {
		t.Fatal("registry notification was not retried without rebuilding state")
	}
}
