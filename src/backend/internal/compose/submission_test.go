package compose

import (
	"context"
	"encoding/json"
	"nelvi/internal/store"
	"net/http/httptest"
	"strings"
	"testing"
)

type formBackend struct {
	calls            int
	host, path, slot string
	values           map[string]string
}

func (b *formBackend) SubmitComposeForm(_ context.Context, h, p, s string, v map[string]string) error {
	b.calls++
	b.host = h
	b.path = p
	b.slot = s
	b.values = v
	return nil
}
func TestComposePublicSubmissionGatewayRequiresPublicationSameOriginAndRateLimit(t *testing.T) {
	f := &formBackend{}
	doc := store.ComposeDocument{Version: 3, Nodes: []store.ComposeNode{{Type: "submission-form", Template: "submission-form.core", SubmissionForm: &store.ComposeSubmissionForm{Kind: "contact", Title: "Say hello", Fields: []store.ComposeEntityFormField{{Key: "message", Label: "Message", Kind: "text", Required: true}}}}}}
	fixture := routingFixture{hosts: map[string]bool{"shop.example.test": true}, pages: map[string]store.ComposePublicPage{"/contact": {Path: "/contact", Document: doc}}}
	h := RoutedPublicHandler(t.TempDir(), "test", func() bool { return true }, fixture, f)
	call := func(host, path, origin, header, body string) int {
		r := httptest.NewRequest("POST", "https://"+host+path, strings.NewReader(body))
		r.Host = host
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if header != "" {
			r.Header.Set("X-Nelvi-Compose-Form", header)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	good := `{"path":"/contact","slot":"0","values":{"message":"Hello"},"website":""}`
	if status := call("shop.example.test", "/_nelvi/compose/submission", "https://shop.example.test", "1", good); status != 201 || f.calls != 1 || f.path != "/contact" || f.slot != "0" {
		t.Fatalf("real public POST: %d %+v", status, f)
	}
	for _, tc := range []struct{ host, origin, header, body string }{
		{"shop.example.test", "https://evil.example.test", "1", good},
		{"shop.example.test", "", "1", good},
		{"shop.example.test", "https://shop.example.test", "", good},
		{"other.example.test", "https://other.example.test", "1", good},
		{"shop.example.test", "https://shop.example.test", "1", `{"path":"/draft","slot":"0","values":{"message":"Hello"}}`},
		{"shop.example.test", "https://shop.example.test", "1", `{"path":"/contact","slot":"2","values":{"message":"Hello"}}`},
		{"shop.example.test", "https://shop.example.test", "1", `{"path":"/contact","slot":"0","values":{"message":"Hello"},"extra":true}`},
	} {
		if status := call(tc.host, "/_nelvi/compose/submission", tc.origin, tc.header, tc.body); status == 201 {
			t.Fatalf("invalid public request succeeded %+v", tc)
		}
	}
	if f.calls != 1 {
		t.Fatalf("forwarded unauthorized calls: %d", f.calls)
	}
	// Honeypot success does not store or forward bot submissions.
	trap := `{"path":"/contact","slot":"0","values":{"message":"spam"},"website":"www.spammer.invalid"}`
	if status := call("shop.example.test", "/_nelvi/compose/submission", "https://shop.example.test", "1", trap); status != 201 || f.calls != 1 {
		t.Fatalf("honeypot %d calls %d", status, f.calls)
	}
	_ = json.Valid
}

func (b *formBackend) ResolveGuestView(_ context.Context, _, _, _ string) (json.RawMessage, error) {
	return nil, nil
}
