package oauthclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type metadataRoundTrip func(*http.Request) (*http.Response, error)

func (f metadataRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestIssuerDiscoveryReusesPinnedRFC7591Registration(t *testing.T) {
	p := Provider{ID: "test", Kind: "connection", Name: "Test", Issuer: "https://id.example.org", AuthorizationEndpoint: "https://id.example.org/authorize", TokenEndpoint: "https://id.example.org/token", AllowedOrigins: []string{"https://api.example.org"}, RedirectURI: "https://nelvi.example.org/_nelvi/oauth/callback", DiscoverRegistration: true}
	payload := `{"issuer":"https://id.example.org","authorization_endpoint":"https://id.example.org/authorize","token_endpoint":"https://id.example.org/token","jwks_uri":"https://id.example.org/jwks","registration_endpoint":"https://id.example.org/register"}`
	hc := &http.Client{Transport: metadataRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://id.example.org/.well-known/openid-configuration" {
			t.Errorf("untrusted discovery URL %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload)), Header: http.Header{}}, nil
	})}
	got, jwks, err := DiscoverClientRegistration(context.Background(), hc, p)
	if err != nil || got != "https://id.example.org/register" || jwks != "https://id.example.org/jwks" {
		t.Fatalf("discovery: %q %q %v", got, jwks, err)
	}
	for _, tc := range []struct {
		name, payload string
		unsupported   bool
	}{
		{"missing registration", `{"issuer":"https://id.example.org","authorization_endpoint":"https://id.example.org/authorize","token_endpoint":"https://id.example.org/token","jwks_uri":"https://id.example.org/jwks"}`, true},
		{"cross-origin registration", strings.Replace(payload, `https://id.example.org/register`, `https://other.example.org/register`, 1), false},
		{"changed token endpoint", strings.Replace(payload, `https://id.example.org/token`, `https://other.example.org/token`, 1), false},
		{"private network registration", strings.Replace(payload, `https://id.example.org/register`, `https://127.0.0.1/register`, 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hc.Transport = metadataRoundTrip(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.payload)), Header: http.Header{}}, nil
			})
			_, _, err := DiscoverClientRegistration(context.Background(), hc, p)
			if err == nil {
				t.Fatal("unsafe or unsupported discovery accepted")
			}
			if errors.Is(err, ErrRegistrationUnsupported) != tc.unsupported {
				t.Fatalf("wrong unsupported classification: %v", err)
			}
		})
	}
}
