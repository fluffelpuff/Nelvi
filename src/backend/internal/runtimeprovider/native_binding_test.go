package runtimeprovider

import (
	"context"
	"errors"
	"nelvi/internal/nar"
	"strings"
	"sync"
	"testing"
)

func TestNativeBindingImmutableAndUnique(t *testing.T) {
	r := NewLocal()
	ctx := context.Background()
	if _, err := r.RegisterProvider(ctx, Provider{ID: "p", NodeID: "node", Kind: "native-linux", Endpoint: "http://provider", Capabilities: []string{"process.native"}}); err != nil {
		t.Fatal(err)
	}
	n := NativeAppBinding{BundleID: "bundle", ArtifactSHA256: strings.Repeat("a", 64), AuthSessionSHA256: strings.Repeat("b", 64), AppInstanceID: "instance", WindowID: "window", WindowType: "main", Spec: nar.NativeAppSpec{Image: "registry.example/app@sha256:" + strings.Repeat("c", 64), CPUMilli: 500, MemoryMiB: 512, PIDs: 128, Network: "none", Persistence: "none"}}
	s, err := r.CreateSession(ctx, Session{ProviderID: "p", RuntimeKind: "native-linux", OrganizationID: "o", UserID: "u", AppID: "example.app", Native: &n, RequiredCapabilities: []string{"process.native"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, binding := range []NativeAppBinding{n, {BundleID: n.BundleID, ArtifactSHA256: n.ArtifactSHA256, AuthSessionSHA256: n.AuthSessionSHA256, AppInstanceID: n.AppInstanceID, WindowID: "another", WindowType: n.WindowType, Spec: n.Spec}, {BundleID: n.BundleID, ArtifactSHA256: n.ArtifactSHA256, AuthSessionSHA256: n.AuthSessionSHA256, AppInstanceID: "another", WindowID: n.WindowID, WindowType: n.WindowType, Spec: n.Spec}} {
		dupe := s
		dupe.ID = ""
		dupe.Native = &binding
		if _, err := r.CreateSession(ctx, dupe); err == nil {
			t.Fatal("duplicate instance or window accepted")
		}
	}
	copy := s
	changed := *s.Native
	changed.Spec.Image = "registry.example/other@sha256:" + strings.Repeat("d", 64)
	copy.Native = &changed
	if _, err := r.UpdateSession(ctx, copy); err == nil {
		t.Fatal("image binding changed")
	}
	copy = s
	copy.RequiredCapabilities = []string{"other"}
	if _, err := r.UpdateSession(ctx, copy); err == nil {
		t.Fatal("capability binding changed")
	}
	s.State = SessionTerminated
	if _, err = r.UpdateSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	s.ID = ""
	s.State = SessionPending
	if _, err = r.CreateSession(ctx, s); err != nil {
		t.Fatal(err)
	}
}

func TestNativeRegistryAdmissionSerializesCapacity(t *testing.T) {
	r := NewLocal()
	ctx := context.Background()
	p, err := r.RegisterProvider(ctx, Provider{ID: "p", NodeID: "node", Kind: "native-linux", Endpoint: "http://provider", Capabilities: []string{"process.native"}, MaxSessions: 1})
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan Session, 2)
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, id := range []string{"one", "two"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n := NativeAppBinding{BundleID: "bundle", ArtifactSHA256: strings.Repeat("a", 64), AuthSessionSHA256: strings.Repeat("b", 64), AppInstanceID: id, WindowID: id, WindowType: "main", Spec: nar.NativeAppSpec{Image: "registry.example/app@sha256:" + strings.Repeat("c", 64), CPUMilli: 500, MemoryMiB: 512, PIDs: 128, Network: "none", Persistence: "none"}}
			s, e := r.CreateSession(ctx, Session{ProviderID: p.ID, RuntimeKind: p.Kind, OrganizationID: "org", UserID: "user", AppID: "example.app", Native: &n, RequiredCapabilities: p.Capabilities})
			if e != nil {
				errs <- e
				return
			}
			results <- s
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	if len(results) != 1 || len(errs) != 1 || !errors.Is(<-errs, ErrCapacity) {
		t.Fatal("capacity admission was not exclusive")
	}
	s := <-results
	s.State = SessionFailed
	if _, err = r.UpdateSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	next := s
	next.ID = ""
	next.State = SessionPending
	if _, err = r.CreateSession(ctx, next); !errors.Is(err, ErrCapacity) {
		t.Fatalf("failed session released capacity: %v", err)
	}
	s.State = SessionTerminated
	if _, err = r.UpdateSession(ctx, s); !errors.Is(err, ErrLifecycleBusy) {
		t.Fatalf("stale native update accepted: %v", err)
	}
	s, err = r.GetSession(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.State = SessionTerminated
	if _, err = r.UpdateSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	if _, err = r.CreateSession(ctx, next); err != nil {
		t.Fatal(err)
	}
}

func TestNativeAPKRevisionBindingImmutable(t *testing.T) {
	ctx := context.Background()
	r := NewLocal()
	p, err := r.RegisterProvider(ctx, Provider{ID: "p", NodeID: "node", Kind: "native-linux", Endpoint: "http://provider", Capabilities: []string{"process.native"}})
	if err != nil {
		t.Fatal(err)
	}
	n := NativeAppBinding{BundleID: "bundle", ArtifactSHA256: strings.Repeat("a", 64), RevisionSHA256: strings.Repeat("c", 64), AuthSessionSHA256: strings.Repeat("b", 64), AppInstanceID: "instance", WindowID: "window", WindowType: "main", Spec: nar.NativeAppSpec{CPUMilli: 500, MemoryMiB: 512, PIDs: 128, Network: "none", Persistence: "none"}}
	s := Session{ProviderID: p.ID, RuntimeKind: p.Kind, OrganizationID: "org", UserID: "user", AppID: "example.app", Native: &n, RequiredCapabilities: p.Capabilities}
	for _, revision := range []string{"", strings.Repeat("A", 64), strings.Repeat("g", 64)} {
		bad := n
		bad.RevisionSHA256 = revision
		invalid := s
		invalid.Native = &bad
		if _, e := NormalizeSession(invalid); e == nil {
			t.Fatalf("invalid APK binding accepted: %q", revision)
		}
	}
	bad := n
	bad.Spec.Image = "registry.example/app@sha256:" + strings.Repeat("d", 64)
	invalid := s
	invalid.Native = &bad
	if _, e := NormalizeSession(invalid); e == nil {
		t.Fatal("mixed image/APK binding accepted")
	}
	stored, err := r.CreateSession(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	item := NativeContainerIdentity{SessionID: stored.ID, OrganizationID: stored.OrganizationID, UserID: stored.UserID, AppID: stored.AppID, ArtifactSHA256: n.ArtifactSHA256, RevisionSHA256: n.RevisionSHA256}
	if !NativeInventoryMatches(item, stored) {
		t.Fatal("exact revision rejected")
	}
	item.RevisionSHA256 = strings.Repeat("d", 64)
	if NativeInventoryMatches(item, stored) {
		t.Fatal("foreign revision matched")
	}
	changed := *stored.Native
	changed.RevisionSHA256 = item.RevisionSHA256
	stored.Native = &changed
	if _, e := r.UpdateSession(ctx, stored); e == nil {
		t.Fatal("revision mutation accepted")
	}
}

func TestNativeWorkspaceAdmissionValidation(t *testing.T) {
	id := "workspace-" + strings.Repeat("a", 32)
	for _, b := range []NativeAppBinding{{WorkspaceSessionID: id}, {WorkspaceGeneration: 1}, {WorkspaceSessionID: "workspace-foreign", WorkspaceGeneration: 1}, {WorkspaceSessionID: id, WorkspaceGeneration: 1 << 63}} {
		if b.validateWorkspaceAdmission() == nil {
			t.Fatalf("accepted partial/invalid workspace binding: %+v", b)
		}
	}
	for _, b := range []NativeAppBinding{{}, {WorkspaceSessionID: id, WorkspaceGeneration: 1}} {
		if e := b.validateWorkspaceAdmission(); e != nil {
			t.Fatal(e)
		}
	}
}
