package main

import (
	"context"
	"nelvi/internal/nativeprovider"
	"nelvi/internal/runtimeprovider"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeBackend struct{ creates, actions int }

func (f *fakeBackend) NativeFixtureCreate(_ context.Context, s runtimeprovider.Session) (runtimeprovider.ProviderResponse, error) {
	f.creates++
	return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionRunning}, nil
}
func (f *fakeBackend) NativeFixtureAction(_ context.Context, id string, a runtimeprovider.ActionRequest) (runtimeprovider.ProviderResponse, error) {
	f.actions++
	return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionTerminated}, nil
}
func TestProviderCanonicalProtocol(t *testing.T) {
	f := &fakeBackend{}
	p := nativeprovider.Handler{Token: strings.Repeat("x", 32), ID: "native-test", Controller: f}
	server := httptest.NewServer(p)
	defer server.Close()
	provider := runtimeprovider.Provider{ID: p.ID, Endpoint: server.URL}
	s := runtimeprovider.Session{ProviderID: p.ID, RuntimeKind: "native-linux", AppID: "org.nelvi.dev.native-fixture", ID: "session-0123456789abcdef01234567"}
	bad := runtimeprovider.Client{Token: "wrong"}
	if _, e := bad.Create(context.Background(), provider, s); e == nil || f.creates != 0 {
		t.Fatal("unauthorized")
	}
	c := runtimeprovider.Client{Token: p.Token}
	s.AppID = "unknown"
	if _, e := c.Create(context.Background(), provider, s); e == nil || f.creates != 0 {
		t.Fatal("unknown app accepted")
	}
	s.AppID = "org.nelvi.dev.native-fixture"
	if r, e := c.Create(context.Background(), provider, s); e != nil || r.State != runtimeprovider.SessionRunning || f.creates != 1 {
		t.Fatalf("%+v %v", r, e)
	}
	if r, e := c.Action(context.Background(), provider, s.ID, "terminate", nil); e != nil || r.State != runtimeprovider.SessionTerminated || f.actions != 1 {
		t.Fatalf("%+v %v", r, e)
	}
}

func TestNativePrivateStreamRejectsBrowserAndInvalidIDs(t *testing.T) {
	f := &fakeBackend{}
	p := nativeprovider.Handler{Token: strings.Repeat("x", 32), ID: "native-test", Controller: f}
	for _, tc := range []struct {
		id, token, origin string
		want              int
	}{
		{"session-0123456789abcdef01234567", "bad", "", 401},
		{"session-0123456789abcdef01234567", p.Token, "https://evil.example", 400},
		{"invalid", p.Token, "", 400},
		{"session-0123456789abcdef01234567", p.Token, "", 503},
	} {
		r := httptest.NewRequest("GET", "/_nelvi/runtime/v1/sessions/"+tc.id+"/stream", nil)
		r.Header.Set("Authorization", "NelviService "+tc.token)
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Upgrade", "websocket")
		r.Header.Set("Sec-WebSocket-Version", "13")
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("%+v: %d", tc, w.Code)
		}
	}
}

func TestInstalledLabAcceptsOnlyBoundCreate(t *testing.T) {
	f := &fakeBackend{}
	p := nativeprovider.Handler{Token: strings.Repeat("x", 32), ID: "native-test", Controller: f, Installed: true}
	server := httptest.NewServer(p)
	defer server.Close()
	provider := runtimeprovider.Provider{ID: p.ID, Endpoint: server.URL}
	c := runtimeprovider.Client{Token: p.Token}
	s := runtimeprovider.Session{ProviderID: p.ID, RuntimeKind: "native-linux", AppID: "org.example.editor", ID: "session-0123456789abcdef01234567"}
	if _, e := c.Create(context.Background(), provider, s); e == nil || f.creates != 0 {
		t.Fatal("unbound lab request accepted")
	}
	s.Native = &runtimeprovider.NativeAppBinding{}
	if _, e := c.Create(context.Background(), provider, s); e != nil || f.creates != 1 {
		t.Fatal("bound request not delegated", e)
	}
	s.AppID = "org.nelvi.dev.native-fixture"
	if _, e := c.Create(context.Background(), provider, s); e == nil || f.creates != 1 {
		t.Fatal("fixture identity accepted in installed lab")
	}
}
