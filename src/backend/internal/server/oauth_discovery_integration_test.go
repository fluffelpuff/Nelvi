package server

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"nelvi/internal/nar"
	"nelvi/internal/secrets"
)

// Regression: an installed NAR can discover RFC 7591 registration without
// asking an administrator or a user for a client ID, using the canonical store.
func TestOAuthInstallationDiscoversAndRegistersOnce(t *testing.T) {
	srv, data, admin := fileTestServer(t)
	protector, err := secrets.NewAESGCMProtector([]byte("01234567890123456789012345678901"))
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.oauth.bind(data, protector); err != nil {
		t.Fatal(err)
	}
	const appID = "org.example.discovery"
	const providerID = "discovery-provider"
	const host = "workspace.example.org"
	calls := 0
	srv.oauth.httpClient = &http.Client{Transport: oauthRoundTrip(func(r *http.Request) (*http.Response, error) {
		var body string
		code := 200
		switch r.URL.String() {
		case "https://accounts.example.org/.well-known/openid-configuration":
			body = `{"issuer":"https://accounts.example.org","authorization_endpoint":"https://accounts.example.org/authorize","token_endpoint":"https://accounts.example.org/token","jwks_uri":"https://accounts.example.org/jwks","registration_endpoint":"https://accounts.example.org/register"}`
		case "https://accounts.example.org/register":
			calls++
			code = 201
			body = `{"client_id":"issued-client","token_endpoint_auth_method":"none"}`
		default:
			t.Errorf("unexpected OAuth request: %s", r.URL)
			code = 404
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
	})}
	doc := nar.NewDocument(nar.FormatApp, appID, "1.0.0", "Discovery")
	doc.Permissions = []string{"nelvi.oauth2.connect"}
	doc.App = &nar.AppSpec{Windows: []nar.WindowDefinition{{ID: "main", Title: "Discovery", UI: "ui.main", Initial: true}}, OAuthIntegrations: []nar.OAuthIntegration{{Provider: providerID, Scopes: []string{"openid", "read"}, Registration: &nar.OAuthProviderRegistration{Name: "Account", Issuer: "https://accounts.example.org", AuthorizationEndpoint: "https://accounts.example.org/authorize", TokenEndpoint: "https://accounts.example.org/token", DiscoverRegistration: true, AllowedOrigins: []string{"https://api.example.org"}}}}}
	doc.Resources = []nar.Resource{nar.NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	raw, err := nar.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	install, err := srv.narStore.InstallArtifact(appID+".napp", raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = data.AssignOrganizationBundle(context.Background(), admin.OrganizationID, install.ID, install.BundleID, true); err != nil {
		t.Fatal(err)
	}
	rc := &requestContext{Context: context.Background(), client: &client{workspaceHost: host}}
	srv.provisionInstalledOAuth(rc, admin, install)
	p, ok, readErr := srv.oauth.provider(context.Background(), providerID)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !ok || p.ClientID != "issued-client" || p.JWKSURI != "https://accounts.example.org/jwks" || calls != 1 {
		t.Fatalf("registration incomplete: provider=%+v ok=%v calls=%d", p, ok, calls)
	}
	srv.provisionInstalledOAuth(rc, admin, install)
	if calls != 1 {
		t.Fatal("repeated installation must reuse existing client")
	}
	_, _, status := srv.oauthAppProvider(context.Background(), appID, providerID, host, false)
	if status != "ready" {
		t.Fatalf("expected ready integration, got %s", status)
	}
}
