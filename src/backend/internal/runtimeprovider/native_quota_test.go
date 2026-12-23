package runtimeprovider

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"nelvi/internal/nar"
)

func quotaSession(id, provider, org, user, app string) Session {
	return Session{ProviderID: provider, RuntimeKind: "native-linux", OrganizationID: org, UserID: user, AppID: app, Native: &NativeAppBinding{BundleID: "bundle", ArtifactSHA256: strings.Repeat("a", 64), AuthSessionSHA256: strings.Repeat("b", 64), AppInstanceID: id, WindowID: id, WindowType: "main", Spec: nar.NativeAppSpec{Image: "registry.example/app@sha256:" + strings.Repeat("c", 64), CPUMilli: 500, MemoryMiB: 512, PIDs: 128, Network: "none", Persistence: "none"}}}
}
func TestNativeQuotaPolicyCrossProviderAndOrganization(t *testing.T) {
	p, err := ParseNativeQuotaPolicy(`{"perUser":{"sessions":1},"perApp":{"sessions":1}}`)
	if err != nil {
		t.Fatal(err)
	}
	r := NewLocalWithQuota(p)
	ctx := context.Background()
	for _, id := range []string{"p1", "p2"} {
		if _, e := r.RegisterProvider(ctx, Provider{ID: id, NodeID: id, Kind: "native-linux", Endpoint: "http://provider", Capabilities: []string{"process.native"}}); e != nil {
			t.Fatal(e)
		}
	}
	first, e := r.CreateSession(ctx, quotaSession("first", "p1", "org", "user", "app"))
	if e != nil {
		t.Fatal(e)
	}
	for _, s := range []Session{quotaSession("second", "p2", "org", "user", "other"), quotaSession("third", "p2", "org", "other", "app")} {
		if _, e := r.CreateSession(ctx, s); !errors.Is(e, ErrCapacity) {
			t.Fatalf("cross-provider limit: %v", e)
		}
	}
	if _, e := r.CreateSession(ctx, quotaSession("fourth", "p2", "other-org", "user", "app")); e != nil {
		t.Fatalf("tenant isolation: %v", e)
	}
	first.State = SessionFailed
	first, e = r.UpdateSession(ctx, first)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.CreateSession(ctx, quotaSession("fifth", "p2", "org", "user", "app")); !errors.Is(e, ErrCapacity) {
		t.Fatalf("failed reservation lost: %v", e)
	}
	first.State = SessionTerminated
	if _, e = r.UpdateSession(ctx, first); e != nil {
		t.Fatal(e)
	}
	if _, e = r.CreateSession(ctx, quotaSession("sixth", "p2", "org", "user", "app")); e != nil {
		t.Fatal(e)
	}
}
func TestNativeQuotaConcurrentAdmission(t *testing.T) {
	r := NewLocalWithQuota(NativeQuotaPolicy{PerUser: NativeReservation{MemoryMiB: 512, PIDs: 128}})
	ctx := context.Background()
	for _, id := range []string{"p1", "p2"} {
		if _, e := r.RegisterProvider(ctx, Provider{ID: id, NodeID: id, Kind: "native-linux", Endpoint: "http://provider", Capabilities: []string{"process.native"}}); e != nil {
			t.Fatal(e)
		}
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, id := range []string{"p1", "p2"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := r.CreateSession(ctx, quotaSession(id, id, "org", "user", "app"))
			results <- e
		}()
	}
	wg.Wait()
	close(results)
	ok, denied := 0, 0
	for e := range results {
		if e == nil {
			ok++
		} else if errors.Is(e, ErrCapacity) {
			denied++
		} else {
			t.Fatal(e)
		}
	}
	if ok != 1 || denied != 1 {
		t.Fatalf("ok=%d denied=%d", ok, denied)
	}
}
func TestNativeQuotaRejectsInvalidConfiguration(t *testing.T) {
	for _, raw := range []string{`{"perUser":{"cpuMilli":-1}}`, `{"perUser":{"bogus":1}}`, `{"perUser":{}} {}`, `null`, `[]`} {
		if _, e := ParseNativeQuotaPolicy(raw); e == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	if p, e := ParseNativeQuotaPolicy(""); e != nil || p.Enabled() {
		t.Fatalf("default policy: %+v %v", p, e)
	}
}

func TestScopedNativeQuotaEnforcedWithInstanceDefaults(t *testing.T) {
	ctx := context.Background()
	r := NewLocalWithQuota(NativeQuotaPolicy{PerApp: NativeReservation{Sessions: 2}})
	if _, err := r.RegisterProvider(ctx, Provider{ID: "p1", NodeID: "p1", Kind: "native-linux", Endpoint: "http://provider", Capabilities: []string{"process.native"}}); err != nil {
		t.Fatal(err)
	}
	org := NativeScopedQuota{OrganizationID: "org", Policy: NativeQuotaPolicy{PerUser: NativeReservation{Sessions: 2}}}
	if err := r.SetNativeQuota(ctx, org); err != nil {
		t.Fatal(err)
	}
	user := NativeScopedQuota{OrganizationID: "org", UserID: "user", Policy: NativeQuotaPolicy{PerUser: NativeReservation{Sessions: 1}}}
	if err := r.SetNativeQuota(ctx, user); err != nil {
		t.Fatal(err)
	}
	if p, e := r.NativeQuota(ctx, "org", "user"); e != nil || p != user.Policy {
		t.Fatalf("read policy: %+v %v", p, e)
	}
	for _, tc := range []struct {
		id, org, user, app string
		deny               bool
	}{{"a", "org", "user", "app", false}, {"b", "org", "user", "other", true}, {"c", "org", "other", "app", false}, {"d", "org", "third", "app", true}, {"e", "other-org", "user", "app", false}} {
		_, err := r.CreateSession(ctx, quotaSession(tc.id, "p1", tc.org, tc.user, tc.app))
		if (tc.deny && !errors.Is(err, ErrCapacity)) || (!tc.deny && err != nil) {
			t.Fatalf("%s: %v", tc.id, err)
		}
	}
	user.Policy = NativeQuotaPolicy{}
	if e := r.SetNativeQuota(ctx, user); e != nil {
		t.Fatal(e)
	}
	if _, e := r.CreateSession(ctx, quotaSession("f", "p1", "org", "user", "other")); e != nil {
		t.Fatal(e)
	}
	user.Policy.PerApp.Sessions = 1
	if r.SetNativeQuota(ctx, user) == nil {
		t.Fatal("accepted per-app user override")
	}
}

func TestNativeCPURAMMetadataNeverReservesCapacity(t *testing.T) {
	ctx := context.Background()
	p, err := ParseNativeQuotaPolicy(`{"perUser":{"cpuMilli":1,"memoryMiB":1},"perApp":{"cpuMilli":1,"memoryMiB":1}}`)
	if err != nil || p.Enabled() {
		t.Fatalf("obsolete CPU/RAM policy effective: %+v %v", p, err)
	}
	r := NewLocalWithQuota(p)
	if _, err = r.RegisterProvider(ctx, Provider{ID: "p", NodeID: "p", Kind: "native-linux", Endpoint: "http://provider", Capabilities: []string{"process.native"}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"first", "second"} {
		if _, err = r.CreateSession(ctx, quotaSession(id, "p", "org", "user", "app")); err != nil {
			t.Fatal(err)
		}
	}
}
