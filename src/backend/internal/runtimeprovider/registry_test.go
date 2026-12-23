package runtimeprovider

import (
	"context"
	"testing"
	"time"
)

func TestSelectProviderUsesCapabilitiesCapacityAndLoad(t *testing.T) {
	now := time.Now().UTC()
	providers := []Provider{
		{ID: "a", NodeID: "a-node", Kind: "native-linux", Endpoint: "http://a", State: ProviderOnline, Priority: 10, MaxSessions: 1, Capabilities: []string{"process.native", "display.wayland"}, LastSeenAt: now},
		{ID: "b", NodeID: "b-node", Kind: "native-linux", Endpoint: "http://b", State: ProviderOnline, Priority: 5, MaxSessions: 4, Capabilities: []string{"process.native", "display.wayland", "input.pointer"}, LastSeenAt: now},
	}
	sessions := []Session{{ID: "s1", ProviderID: "a", State: SessionRunning}}
	got, err := SelectProvider(providers, sessions, "native-linux", []string{"process.native", "display.wayland"})
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "b" {
		t.Fatalf("selected %q, want b because a is at capacity", got.ID)
	}
	if _, err := SelectProvider(providers, sessions, "native-linux", []string{"gpu.acceleration"}); err == nil {
		t.Fatal("expected missing capability to reject all providers")
	}
}

func TestLocalRegistryProviderAndSessionLifecycle(t *testing.T) {
	r := NewLocal()
	ctx := context.Background()
	p, err := r.RegisterProvider(ctx, Provider{ID: "native-1", NodeID: "node-1", Kind: "native-linux", Version: "1", Endpoint: "http://runtime:8090", Capabilities: []string{"process.native", "display.wayland"}})
	if err != nil {
		t.Fatal(err)
	}
	if p.State != ProviderOnline || p.RegisteredAt.IsZero() || p.LastSeenAt.IsZero() {
		t.Fatalf("invalid provider: %#v", p)
	}
	s, err := r.CreateSession(ctx, Session{ProviderID: p.ID, RuntimeKind: p.Kind, OrganizationID: "org", UserID: "user", RequiredCapabilities: []string{"display.wayland"}})
	if err != nil {
		t.Fatal(err)
	}
	if s.State != SessionPending {
		t.Fatalf("state=%q", s.State)
	}
	s.State = SessionRunning
	s.Attachment = map[string]any{"surfaceId": "surface-1"}
	s, err = r.UpdateSession(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	if s.State != SessionRunning || s.Attachment["surfaceId"] != "surface-1" {
		t.Fatalf("updated=%#v", s)
	}
}

func TestNativeCapacityRetainedUntilTermination(t *testing.T) {
	p := Provider{ID: "p", State: ProviderOnline, MaxSessions: 1}
	b := &NativeAppBinding{}
	b.Spec.CPUMilli, b.Spec.MemoryMiB, b.Spec.PIDs = 750, 512, 96
	for _, state := range []string{SessionPending, SessionRunning, SessionSuspended, SessionFailed, SessionTerminated} {
		s := Session{ProviderID: p.ID, AppID: "editor", Native: b, State: state}
		_, err := SelectProvider([]Provider{p}, []Session{s}, "", nil)
		total, apps := NativeReservations([]Session{s})
		if state == SessionTerminated {
			if err != nil || total.Sessions != 0 || len(apps) != 0 {
				t.Fatalf("released: %+v %v", total, err)
			}
		} else if err == nil || total.Sessions != 1 || total.CPUMilli != 0 || total.MemoryMiB != 0 || total.PIDs != 96 || apps["editor"] != total {
			t.Fatalf("%s: %+v %v", state, total, err)
		}
	}
	if _, err := SelectProvider([]Provider{p}, []Session{{ProviderID: p.ID, State: SessionFailed}}, "", nil); err != nil {
		t.Fatal("non-native failed session reserved capacity")
	}
}
