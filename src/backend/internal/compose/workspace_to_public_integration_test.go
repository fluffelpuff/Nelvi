package compose

import (
	"context"
	"encoding/json"
	"io"
	"nelvi/internal/statebackend"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"nelvi/internal/store"
)

// Compose V1 integration: Core's write store and the internet-facing Compose
// process use independent Store objects over a single coordinated backend.
// Unlike controller mocks, this test traverses the actual HTTP handler and
// the durable snapshot boundary with real network requests.
type composeSharedBackend struct {
	stateMu  sync.Mutex
	lockMu   sync.Mutex
	raw      []byte
	revision uint64
}

func (b *composeSharedBackend) Load(ctx context.Context) ([]byte, bool, error) {
	raw, ok, _, err := b.LoadVersioned(ctx)
	return raw, ok, err
}
func (b *composeSharedBackend) LoadVersioned(context.Context) ([]byte, bool, uint64, error) {
	b.stateMu.Lock()
	defer b.stateMu.Unlock()
	return append([]byte(nil), b.raw...), len(b.raw) > 0, b.revision, nil
}
func (b *composeSharedBackend) Save(ctx context.Context, raw []byte) error {
	_, err := b.SaveVersioned(ctx, raw)
	return err
}
func (b *composeSharedBackend) SaveVersioned(_ context.Context, raw []byte) (uint64, error) {
	b.stateMu.Lock()
	defer b.stateMu.Unlock()
	b.raw = append([]byte(nil), raw...)
	b.revision++
	return b.revision, nil
}
func (b *composeSharedBackend) Revision(context.Context) (uint64, error) {
	b.stateMu.Lock()
	defer b.stateMu.Unlock()
	return b.revision, nil
}
func (b *composeSharedBackend) AcquireState(context.Context) (statebackend.StateGuard, error) {
	b.lockMu.Lock()
	return &composeStateGuard{b}, nil
}

type composeStateGuard struct{ *composeSharedBackend }

func (g *composeStateGuard) Release()                        { g.lockMu.Unlock() }
func (b *composeSharedBackend) Health(context.Context) error { return nil }
func (b *composeSharedBackend) Name() string                 { return "compose-test-shared-backend" }
func (b *composeSharedBackend) Close() error                 { return nil }

func TestComposeV1WebsiteLifecycleAcrossStoresAndLiveHTTP(t *testing.T) {
	backend := &composeSharedBackend{}
	core, _, err := store.OpenWithBackend(backend, "", "admin", "AdminPassword123!")
	if err != nil {
		t.Fatal(err)
	}
	public, _, err := store.OpenWithBackend(backend, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	org, err := core.CreateOrganization(context.Background(), "Website owner", "website-owner")
	if err != nil {
		t.Fatal(err)
	}
	other, err := core.CreateOrganization(context.Background(), "Separate tenant", "separate-tenant")
	if err != nil {
		t.Fatal(err)
	}
	site, err := core.CreateComposeSite(context.Background(), org.ID, "Meine Webseite", "meine-webseite")
	if err != nil {
		t.Fatal(err)
	}
	domain, err := core.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4300")
	if err != nil || domain.Status != "verified" {
		t.Fatalf("loopback must verify without DNS: %+v %v", domain, err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html><html><body>Compose frontend</body></html>"), 0600); err != nil {
		t.Fatal(err)
	}
	core.SetComposePageCompiler(sourceCompiler{})
	h := httptest.NewServer(RoutedPublicHandler(dir, "1.0.0-test", func() bool { return true }, public))
	defer h.Close()
	client := h.Client()
	get := func(host, route string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, h.URL+route, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, withProgram(string(body))
	}
	assert := func(host, route string, want int, contains string) {
		t.Helper()
		status, body := get(host, route)
		if status != want || (contains != "" && !strings.Contains(body, contains)) {
			t.Fatalf("GET host=%s route=%s status=%d body=%q, want %d %q", host, route, status, body, want, contains)
		}
	}
	assert("localhost:4300", "/", 404, "")
	assert("localhost:4300", "/_nelvi/compose/page.json?path=/", 404, "")
	home, err := core.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Startseite", json.RawMessage(`{"version":3,"nodes":[{"type":"heading","template":"heading.hero","level":1,"text":"Hallo Compose"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	_, err = core.CreateComposePage(context.Background(), org.ID, site.ID, "/kontakt", "Kontakt", json.RawMessage(`{"version":3,"nodes":[{"type":"text","template":"text.body","text":"Kontaktinhalt"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	assert("localhost:4300", "/", 404, "") // saving a draft must never make it public
	pub1, err := core.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision, 0)
	if err != nil {
		t.Fatal(err)
	}
	assert("localhost:4300", "/", 200, "Compose frontend")
	assert("localhost:4300", "/kontakt", 200, "Compose frontend")
	assert("localhost:4300", "/_nelvi/compose/page.json?path=/", 200, "Hallo Compose")
	assert("localhost:4300", "/_nelvi/compose/page.json?path=/kontakt", 200, "Kontaktinhalt")
	assert("localhost:4300", "/unpublished", 404, "")
	assert("evil.test", "/", 404, "")
	assert("localhost:4300", "/_nelvi/internal", 404, "")
	status, body := get("localhost:4300", "/_nelvi/compose/page.json?path=/")
	if status != 200 || strings.Contains(body, org.ID) || strings.Contains(body, "verificationToken") {
		t.Fatalf("public projection includes private control plane information: %s", body)
	}
	updated, err := core.UpdateComposePage(context.Background(), org.ID, site.ID, home.ID, "Startseite", json.RawMessage(`{"version":3,"nodes":[{"type":"heading","template":"heading.hero","level":1,"text":"Ungespeicherte Veröffentlichung"}]}`), home.Revision)
	if err != nil {
		t.Fatal(err)
	}
	assert("localhost:4300", "/_nelvi/compose/page.json?path=/", 200, "Hallo Compose") // snapshot isolation
	if _, err = core.BuildComposePublication(context.Background(), other.ID, site.ID, site.Revision, pub1.Revision); err == nil {
		t.Fatal("foreign tenant was allowed to publish the website")
	}
	if _, err = core.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision, 0); err == nil {
		t.Fatal("stale publish unexpectedly succeeded")
	}
	pub2, err := core.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision, pub1.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Revision <= home.Revision {
		t.Fatal("edit did not increment revision")
	}
	assert("localhost:4300", "/_nelvi/compose/page.json?path=/", 200, "Ungespeicherte Veröffentlichung")
	if err = core.UnpublishComposeSite(context.Background(), org.ID, site.ID, pub2.Revision); err != nil {
		t.Fatal(err)
	}
	assert("localhost:4300", "/", 404, "")
	assert("localhost:4300", "/_nelvi/compose/page.json?path=/", 404, "")
	restored, err := core.RestoreComposePublication(context.Background(), org.ID, site.ID, pub1.Revision, 0)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Revision <= pub2.Revision {
		t.Fatalf("restore must generate a new revision: %+v", restored)
	}
	assert("localhost:4300", "/_nelvi/compose/page.json?path=/", 200, "Hallo Compose")
	if err = core.RemoveComposeDomain(context.Background(), org.ID, site.ID, domain.ID); err != nil {
		t.Fatal(err)
	}
	assert("localhost:4300", "/", 404, "")
}
