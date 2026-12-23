package server

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"nelvi/internal/authz"
	"nelvi/internal/config"
	"nelvi/internal/eventbus"
	"nelvi/internal/persistence"
	"nelvi/internal/protocol"
	"nelvi/internal/statebackend"
	"nelvi/internal/store"
)

type organizationGrantReadFault struct {
	persistence.Repository
	bundle, audience bool
}

func (f *organizationGrantReadFault) AuthorizationSnapshot(ctx context.Context, userID, orgID, bundleID string) (store.AuthorizationSnapshot, error) {
	if f.bundle || f.audience {
		return store.AuthorizationSnapshot{}, statebackend.ErrUnavailable
	}
	return f.Repository.AuthorizationSnapshot(ctx, userID, orgID, bundleID)
}

func TestOrganizationAppAuthorityFailureIsRetryable(t *testing.T) {
	db := testStore(t)
	srv, err := newTestServer(t, config.Config{BundleDir: writeRuntimeBundle(t), EventReplayCapacity: 32}, db)
	if err != nil {
		t.Fatal(err)
	}
	installRuntimeApp(t, srv)
	allowRuntimeBundle(t, db)
	u, err := db.CreateUser(context.Background(), "org-grant-reader", "Grant Reader", "user", "Password123!")
	if err != nil {
		t.Fatal(err)
	}
	user, ok, err := db.ContextualUser(context.Background(), u.ID, store.DefaultOrganizationID)
	if err != nil || !ok {
		t.Fatalf("context: %v", err)
	}
	fault := &organizationGrantReadFault{Repository: db}
	srv.store = fault
	srv.authz = authz.New(fault)
	req := protocol.Request{ID: "app-read-authority", Method: "entities.query", Params: json.RawMessage(`{"type":"example.runtime.item"}`), Context: &protocol.ClientContext{AppID: "example.runtime.app"}}
	for _, kind := range []string{"bundle", "audience"} {
		t.Run(kind, func(t *testing.T) {
			fault.bundle = kind == "bundle"
			fault.audience = kind == "audience"
			if allowed, err := srv.organizationAppVisible(context.Background(), user, "example.runtime"); allowed || !errors.Is(err, statebackend.ErrUnavailable) {
				t.Fatalf("grant read: %v %v", allowed, err)
			}
			denied := srv.authorizeAppContext(context.Background(), req, user)
			if denied == nil || denied.Error == nil || denied.Error.Code != "SERVICE_UNAVAILABLE" || !denied.Error.Retryable {
				t.Fatalf("RPC error: %+v", denied)
			}
			if _, err := srv.appCatalog(context.Background(), user); !errors.Is(err, statebackend.ErrUnavailable) {
				t.Fatalf("catalog: %v", err)
			}
			fault.bundle = false
			fault.audience = false
			if denied = srv.authorizeAppContext(context.Background(), req, user); denied != nil {
				t.Fatalf("recovery denied: %+v", denied)
			}
		})
	}
}

// A consumer must resume from the unacknowledged event rather than from the
// latest cursor when the grant lookup temporarily loses its authority.
func TestOrganizationEventReadFailureRetriesSameEvent(t *testing.T) {
	srv, _, _ := fileTestServer(t)
	bus := eventbus.NewLocal(16)
	srv.eventBus = bus
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	event, err := bus.Publish(ctx, "event-grant-retry", "test.organization.event", nil)
	if err != nil {
		t.Fatal(err)
	}
	attempts := 0
	srv.consumeEventsWithRetry(ctx, eventbus.ConsumerOptions{Group: "test-org-grant-retry", PollInterval: 10 * time.Millisecond}, func(got protocol.Event) error {
		if got.ID != event.ID {
			return errors.New("unexpected event")
		}
		attempts++
		if attempts == 1 {
			return statebackend.ErrUnavailable
		}
		cancel()
		return nil
	})
	if attempts != 2 {
		t.Fatalf("attempts=%d, expected retry of same event", attempts)
	}
}
