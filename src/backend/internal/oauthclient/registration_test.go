package oauthclient

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type registrationRoundTrip func(*http.Request) (*http.Response, error)

func (fn registrationRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func TestBuild050DynamicRegistrationUsesExistingOAuthCallbackAndPKCEClient(t *testing.T) {
	p := Provider{ID: "provider", Name: "Example", Kind: "connection", AuthorizationEndpoint: "https://auth.example.com/oauth/authorize", TokenEndpoint: "https://auth.example.com/oauth/token", RedirectURI: "https://workspace.example.com/_nelvi/oauth/callback", AllowedOrigins: []string{"https://api.example.com"}, Scopes: []string{"read"}}
	called := 0
	hc := &http.Client{Transport: registrationRoundTrip(func(r *http.Request) (*http.Response, error) {
		called++
		if r.Method != "POST" || r.URL.String() != "https://auth.example.com/oauth/register" {
			t.Errorf("unexpected registration request %s %s", r.Method, r.URL)
		}
		payload, _ := io.ReadAll(r.Body)
		body := string(payload)
		for _, expected := range []string{`"token_endpoint_auth_method":"none"`, `"response_types":["code"]`, `"redirect_uris":["https://workspace.example.com/_nelvi/oauth/callback"]`} {
			if !strings.Contains(body, expected) {
				t.Errorf("missing registered metadata %s: %s", expected, body)
			}
		}
		return &http.Response{StatusCode: 201, Body: io.NopCloser(strings.NewReader(`{"client_id":"registered-123","token_endpoint_auth_method":"none"}`)), Header: make(http.Header)}, nil
	})}
	r, err := Register(context.Background(), hc, p, "https://auth.example.com/oauth/register")
	if err != nil || r.ClientID != "registered-123" || called != 1 {
		t.Fatalf("register %+v %v called %d", r, err, called)
	}
	p.ClientID = r.ClientID
	if err := ValidateProvider(p); err != nil {
		t.Fatal(err)
	}
	u, err := AuthorizationURL(p, p.AuthorizationEndpoint, "state", "", "verifier")
	if err != nil || !strings.Contains(u, "code_challenge_method=S256") {
		t.Fatalf("PKCE lost after DCR: %s %v", u, err)
	}
}
func TestBuild050DynamicRegistrationRejectsUnsafeTargetsAndResponses(t *testing.T) {
	p := Provider{ID: "provider", Name: "Example", Kind: "connection", AuthorizationEndpoint: "https://auth.example.com/authorize", TokenEndpoint: "https://auth.example.com/token", RedirectURI: "https://workspace.example.com/_nelvi/oauth/callback", AllowedOrigins: []string{"https://api.example.com"}}
	hc := &http.Client{Transport: registrationRoundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 201, Body: io.NopCloser(strings.NewReader(`{"client_id":"created","token_endpoint_auth_method":"client_secret_basic"}`)), Header: make(http.Header)}, nil
	})}
	for _, url := range []string{"http://auth.example.com/register", "https://evil.example.com/register", "https://auth.example.com@evil.example.com/register", "https://auth.example.com/register?redirect=https://evil.com", "https://127.0.0.1/register"} {
		if _, err := Register(context.Background(), hc, p, url); err == nil {
			t.Errorf("unsafe registration URL accepted: %s", url)
		}
	}
	if _, err := Register(context.Background(), hc, p, "https://auth.example.com/register"); err == nil {
		t.Fatal("unsupported token authentication accepted")
	}
	p.ClientID = "already-registered"
	if _, err := Register(context.Background(), hc, p, "https://auth.example.com/register"); err == nil {
		t.Fatal("existing OAuth client overwritten")
	}
}
