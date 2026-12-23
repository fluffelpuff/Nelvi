package compose

import (
	"context"
	"encoding/json"
	"errors"
	"nelvi/internal/store"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type demoGuest struct{ calls int }

func (g *demoGuest) ResolveGuestView(_ context.Context, host, page, slot string) (json.RawMessage, error) {
	g.calls++
	if host != "guest.example.test" || page != "/" || slot != "0" {
		return nil, errors.New("bad coordinates")
	}
	return json.RawMessage(`{"appId":"com.example.public","ui":"safe","mode":"guest-declarative-readonly"}`), nil
}
func TestComposeGuestViewNoPublicCredentialsOrUnpublishedSlots(t *testing.T) {
	page := store.ComposePublicPage{Path: "/", Document: store.ComposeDocument{Version: 3, Nodes: []store.ComposeNode{{Type: "app", Template: "app.inline", AppID: "com.example.public", Display: "inline"}, {Type: "text"}}}}
	fixture := routingFixture{hosts: map[string]bool{"guest.example.test": true}, pages: map[string]store.ComposePublicPage{"/": page}}
	guest := &demoGuest{}
	handler := RoutedPublicHandler(t.TempDir(), "test", func() bool { return true }, fixture, guest)
	run := func(host, path string) (int, string, http.Header) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "http://"+host+path, nil)
		r.Host = host
		r.Header.Set("Authorization", "NelviSession attacker")
		r.Header.Set("X-Forwarded-Host", "guest.example.test")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code, w.Body.String(), w.Header()
	}
	for _, tc := range []struct {
		host, path string
		want       int
	}{
		{"guest.example.test", "/_nelvi/compose/guest-view.json?path=%2F&slot=0", 200},
		{"evil.example.test", "/_nelvi/compose/guest-view.json?path=%2F&slot=0", 404},
		{"guest.example.test", "/_nelvi/compose/guest-view.json?path=%2F&slot=1", 404},
		{"guest.example.test", "/_nelvi/compose/guest-view.json?path=%2F&slot=0&appId=evil", 404},
		{"guest.example.test", "/_nelvi/compose/guest-view.json?path=%2F&slot=0&slot=0", 404},
	} {
		code, body, headers := run(tc.host, tc.path)
		if code != tc.want {
			t.Errorf("%v got %d %s", tc, code, body)
		}
		if code == 200 && (headers.Get("Cache-Control") != "no-store" || !strings.Contains(body, `"ui":"safe"`)) {
			t.Fatal("missing view security")
		}
	}
	if guest.calls != 1 {
		t.Fatalf("Core resolver called %d times, want once", guest.calls)
	}
}
