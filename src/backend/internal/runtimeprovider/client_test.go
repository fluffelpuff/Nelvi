package runtimeprovider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestClientUsesRuntimeContractAndServiceAuth(t *testing.T) {
	var path, auth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		auth = r.Header.Get("Authorization")
		if auth != "NelviService test-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(ProviderResponse{State: SessionRunning, Attachment: map[string]any{"surfaceId": "s-1"}})
	}))
	defer ts.Close()
	client := Client{Token: "test-token", HTTP: ts.Client()}
	resp, err := client.Create(context.Background(), Provider{ID: "p", Endpoint: ts.URL}, Session{ID: "session-1"})
	if err != nil {
		t.Fatal(err)
	}
	if path != "/_nelvi/runtime/v1/sessions" || auth != "NelviService test-token" || resp.State != SessionRunning {
		t.Fatalf("path=%q auth=%q resp=%#v", path, auth, resp)
	}
	_, err = client.Action(context.Background(), Provider{ID: "p", Endpoint: ts.URL}, "session-1", "resize", map[string]any{"width": 800})
	if err != nil {
		t.Fatal(err)
	}
	if path != "/_nelvi/runtime/v1/sessions/session-1/actions" {
		t.Fatalf("action path=%q", path)
	}
}

func TestManagedRegistrationTracksEgressWithoutDroppingProvider(t *testing.T) {
	var ready atomic.Bool
	registrations := make(chan Provider, 8)
	var unregisters atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_nelvi/internal/runtime/providers/register":
			var p Provider
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			registrations <- p
			_ = json.NewEncoder(w).Encode(p)
		case "/_nelvi/internal/runtime/providers/heartbeat":
			_ = json.NewEncoder(w).Encode(Provider{ID: "p", State: ProviderOnline})
		case "/_nelvi/internal/runtime/providers/unregister":
			unregisters.Add(1)
			w.WriteHeader(200)
		default:
			w.WriteHeader(404)
		}
	}))
	defer ts.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	client := ControllerClient{CoreURL: ts.URL, Token: "test-token", HTTP: ts.Client()}
	go func() {
		done <- client.RunRegistration(ctx, Provider{ID: "p", NodeID: "n", Kind: "native-linux", Endpoint: "http://provider:8090", Capabilities: []string{"test.session", NativePublicInternetCapability}}, 100*time.Millisecond, func(context.Context) bool { return ready.Load() })
	}()
	defer func() { cancel(); <-done }()
	for i, want := range []bool{false, true, false} {
		ready.Store(want)
		select {
		case p := <-registrations:
			if p.ID != "p" || !HasCapabilities(p, []string{"test.session"}) || HasCapabilities(p, []string{NativePublicInternetCapability}) != want {
				t.Fatalf("transition %d: unexpected provider %+v", i, p)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("transition %d not registered", i)
		}
		if unregisters.Load() != 0 {
			t.Fatal("readiness change unregistered provider")
		}
	}
}

func TestControllerRunRegistrationRecoversAndUnregisters(t *testing.T) {
	var mu sync.Mutex
	registers, heartbeats, unregisters := 0, 0, 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "NelviService test-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/_nelvi/internal/runtime/providers/register":
			registers++
			var p Provider
			_ = json.NewDecoder(r.Body).Decode(&p)
			_ = json.NewEncoder(w).Encode(p)
		case "/_nelvi/internal/runtime/providers/heartbeat":
			heartbeats++
			_ = json.NewEncoder(w).Encode(Provider{ID: "p", State: ProviderOnline})
		case "/_nelvi/internal/runtime/providers/unregister":
			unregisters++
			_ = json.NewEncoder(w).Encode(map[string]any{"removed": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	client := ControllerClient{CoreURL: ts.URL, Token: "test-token", HTTP: ts.Client()}
	go func() {
		done <- client.RunRegistration(ctx, Provider{ID: "p", NodeID: "n", Kind: "smoke", Endpoint: "http://provider:8090", Capabilities: []string{"test.session"}}, 100*time.Millisecond)
	}()
	time.Sleep(230 * time.Millisecond)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if registers < 1 || heartbeats < 2 || unregisters != 1 {
		t.Fatalf("registers=%d heartbeats=%d unregisters=%d", registers, heartbeats, unregisters)
	}
}

func TestNativeEgressClientRejectsRedirectAndMissingDecision(t *testing.T) {
	var redirected bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirected = true
		_, _ = w.Write([]byte(`{"authorized":true}`))
	}))
	defer other.Close()
	for _, mode := range []string{"redirect", "empty", "false", "invalid", "denied", "allowed"} {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != NativeEgressAuthorizationPath || r.Header.Get("Authorization") != "NelviService test-token" {
				t.Error("wrong service request")
			}
			switch mode {
			case "redirect":
				http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
			case "empty":
				w.WriteHeader(http.StatusNoContent)
			case "false":
				_, _ = w.Write([]byte(`{"authorized":false}`))
			case "invalid":
				_, _ = w.Write([]byte(`invalid`))
			case "denied":
				w.WriteHeader(http.StatusForbidden)
			case "allowed":
				_, _ = w.Write([]byte(`{"authorized":true}`))
			}
		}))
		item := Session{ID: "session-1234567890abcdef12345678", State: SessionRunning, Native: &NativeAppBinding{}}
		item.Native.Spec.Network = "public-internet"
		c := ControllerClient{CoreURL: ts.URL, Token: "test-token", HTTP: ts.Client()}
		err := c.AuthorizeNativeEgress(context.Background(), item)
		ts.Close()
		if (err == nil) != (mode == "allowed") {
			t.Fatalf("mode=%s err=%v", mode, err)
		}
	}
	if redirected {
		t.Fatal("followed redirect")
	}
}

func TestManagedRegistrationTracksImageBuildWithoutDroppingSessions(t *testing.T) {
	var internet, build atomic.Bool
	internet.Store(true)
	registrations := make(chan Provider, 8)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_nelvi/internal/runtime/providers/register":
			var p Provider
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			registrations <- p
			_ = json.NewEncoder(w).Encode(p)
		case "/_nelvi/internal/runtime/providers/heartbeat":
			_ = json.NewEncoder(w).Encode(Provider{ID: "p", State: ProviderOnline})
		case "/_nelvi/internal/runtime/providers/unregister":
			w.WriteHeader(200)
		default:
			w.WriteHeader(404)
		}
	}))
	defer ts.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	client := ControllerClient{CoreURL: ts.URL, Token: "test-token", HTTP: ts.Client()}
	go func() {
		done <- client.RunRegistration(ctx, Provider{ID: "p", NodeID: "n", Kind: "native-linux", Endpoint: "http://provider:8090", Capabilities: []string{"test.session", NativePublicInternetCapability, NativeImageBuildCapability}}, 100*time.Millisecond, func(context.Context) bool { return internet.Load() }, func(context.Context) bool { return build.Load() })
	}()
	defer func() { cancel(); <-done }()
	for _, want := range []bool{false, true, false} {
		build.Store(want)
		select {
		case p := <-registrations:
			if !HasCapabilities(p, []string{"test.session", NativePublicInternetCapability}) || HasCapabilities(p, []string{NativeImageBuildCapability}) != want {
				t.Fatal("wrong capability transition", p)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("build readiness transition not registered")
		}
	}
}

func TestNativeV2RegistrationRequiresVerifiedRuntimeAndDrains(t *testing.T) {
	var ready atomic.Bool
	var observed atomic.Bool
	var registrations atomic.Int32
	var unregisters atomic.Int32
	states := make(chan string, 32)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_nelvi/internal/runtime/providers/register":
			var p Provider
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			registrations.Add(1)
			states <- p.State
			_ = json.NewEncoder(w).Encode(p)
		case "/_nelvi/internal/runtime/providers/heartbeat":
			var h Heartbeat
			if err := json.NewDecoder(r.Body).Decode(&h); err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			states <- h.State
			_ = json.NewEncoder(w).Encode(Provider{ID: h.ProviderID, State: h.State})
		case "/_nelvi/internal/runtime/providers/unregister":
			unregisters.Add(1)
			w.WriteHeader(200)
		default:
			w.WriteHeader(404)
		}
	}))
	defer ts.Close()
	c := ControllerClient{CoreURL: ts.URL, Token: "test", HTTP: ts.Client()}
	p := Provider{ID: "p", NodeID: "n", Kind: "native-linux", Endpoint: ts.URL, Metadata: map[string]any{"nativeRuntimeContract": NativeRuntimeV2Contract}}
	c.RegistrationObserved = func(p Provider) { observed.Store(p.ID == "p" && p.State == ProviderOnline) }
	if e := c.RunRegistration(context.Background(), p, 100*time.Millisecond); e == nil {
		t.Fatal("missing authority accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- c.RunRegistration(ctx, p, 100*time.Millisecond, nil, nil, func(context.Context) bool { return ready.Load() })
	}()
	defer func() {
		cancel()
		if e := <-done; e != nil {
			t.Error(e)
		}
	}()
	select {
	case s := <-states:
		t.Fatalf("unready provider advertised: %s", s)
	case <-time.After(150 * time.Millisecond):
	}
	wait := func(want string) {
		t.Helper()
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		for {
			select {
			case s := <-states:
				if s == want {
					return
				}
			case <-timer.C:
				t.Fatalf("missing state %s", want)
			}
		}
	}
	ready.Store(true)
	wait(ProviderOnline)
	ready.Store(false)
	wait(ProviderDraining)
	if observed.Load() {
		t.Fatal("stale registration evidence after dependency loss")
	}
	if unregisters.Load() != 0 {
		t.Fatal("dependency loss removed provider")
	}
	ready.Store(true)
	wait(ProviderOnline)
	if registrations.Load() != 2 {
		t.Fatal("same provider not registered again")
	}
}
