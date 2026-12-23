package server

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"nelvi/internal/oauthclient"
)

func TestBuild050SSEFramesAndLimits(t *testing.T) {
	text := ": heartbeat\n\nevent: response.output_text.delta\nid: 42\ndata: {\"delta\":\"Hel\"}\ndata: {\"delta\":\"lo\"}\n\ndata: [DONE]"
	response := &http.Response{Body: io.NopCloser(strings.NewReader(text))}
	var results []map[string]any
	if err := forwardOAuthSSE(response, func(value map[string]any) bool { results = append(results, value); return true }); err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 || results[0]["type"] != "event" || results[0]["event"] != "response.output_text.delta" || results[0]["id"] != "42" || results[0]["data"] != "{\"delta\":\"Hel\"}\n{\"delta\":\"lo\"}" || results[1]["data"] != "[DONE]" {
		t.Fatalf("incorrect SSE framing: %+v", results)
	}
	if err := forwardOAuthSSE(&http.Response{Body: io.NopCloser(strings.NewReader("data: " + strings.Repeat("X", 256*1024) + "\n\n"))}, func(map[string]any) bool { return true }); err == nil {
		t.Fatal("unbounded SSE line accepted")
	}
	if err := forwardOAuthSSE(&http.Response{Body: io.NopCloser(strings.NewReader("data: x\n\n"))}, func(map[string]any) bool { return false }); err == nil {
		t.Fatal("failed WS send ignored")
	}
}
func TestBuild050OAuthStreamRetainsAppPermissions(t *testing.T) {
	definitions := describeCoreMethods(true)
	found := false
	for _, def := range definitions {
		if def.Name != "auth.oauth2.connection.stream" {
			continue
		}
		found = true
		if !def.AppCallable || len(def.Permissions) != 1 || def.Permissions[0] != "nelvi.oauth2.request" {
			t.Fatalf("stream permission regression: %+v", def)
		}
	}
	if !found {
		t.Fatal("stream Core method absent")
	}
	if err := oauthclient.ValidateProvider(oauthclient.Provider{ID: "connection", Kind: "connection", ClientID: "id", AuthorizationEndpoint: "https://auth.example.com/authorize", TokenEndpoint: "https://auth.example.com/token", RedirectURI: "https://workspace.example.com/_nelvi/oauth/callback", AllowedOrigins: []string{"https://api.example.com"}}); err != nil {
		t.Fatal(err)
	}
}
