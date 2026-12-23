package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/oauthclient"
	"nelvi/internal/protocol"
	"nelvi/internal/secrets"
)

type oauthRoundTrip func(*http.Request) (*http.Response, error)

func (r oauthRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return r(req) }

func TestOAuthAppInstallAutomaticallyConfiguresProviderWithoutAdminIDs(t *testing.T) {
	srv, data, admin := fileTestServer(t)
	protector, err := secrets.NewAESGCMProtector([]byte("01234567890123456789012345678901"))
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.oauth.bind(data, protector); err != nil {
		t.Fatal(err)
	}
	const appID = "com.example.autooauth"
	const providerID = "provider-example"
	const host = "workspace.example.org"
	registrationCalls := 0
	srv.oauth.httpClient = &http.Client{Transport: oauthRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == "https://identity.example.org/token" {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"access_token":"member-token","refresh_token":"member-refresh","token_type":"Bearer","scope":"files.read","expires_in":3600}`)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		}
		if r.URL.String() != "https://identity.example.org/register" {
			t.Errorf("unexpected endpoint %s", r.URL)
			return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
		}
		registrationCalls++
		var payload struct {
			RedirectURIs []string `json:"redirect_uris"`
			Scope        string   `json:"scope"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if len(payload.RedirectURIs) != 1 || payload.RedirectURIs[0] != "https://"+host+"/_nelvi/oauth/callback" || payload.Scope != "files.read" {
			t.Fatalf("incorrect registration payload %#v", payload)
		}
		return &http.Response{StatusCode: 201, Body: io.NopCloser(strings.NewReader(`{"client_id":"server-issued-client","token_endpoint_auth_method":"none"}`)), Header: http.Header{}}, nil
	})}
	app := nar.NewDocument(nar.FormatApp, appID, "1.0.0", "Auto OAuth integration")
	app.Permissions = []string{"nelvi.oauth2.connect", "nelvi.oauth2.request"}
	app.App = &nar.AppSpec{
		Targets: []string{"workspace"}, Windows: []nar.WindowDefinition{{ID: "main", Title: "Auto OAuth", UI: "ui.main", Initial: true}},
		OAuthIntegrations: []nar.OAuthIntegration{{Provider: providerID, Scopes: []string{"files.read"}, Registration: &nar.OAuthProviderRegistration{
			Name: "Example Login", AuthorizationEndpoint: "https://identity.example.org/authorize",
			TokenEndpoint: "https://identity.example.org/token", RegistrationEndpoint: "https://identity.example.org/register",
			AllowedOrigins: []string{"https://api.example.org"},
		}}},
	}
	app.Resources = []nar.Resource{nar.NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	raw, err := nar.Encode(app)
	if err != nil {
		t.Fatal(err)
	}
	installed, err := srv.narStore.InstallArtifact(appID+".napp", raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := data.AssignOrganizationBundle(context.Background(), admin.OrganizationID, installed.ID, installed.BundleID, true); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := srv.oauth.provider(context.Background(), providerID); err != nil || ok {
		t.Fatal("provider unexpectedly preconfigured")
	}
	installClient := &client{workspaceHost: host}
	rc := &requestContext{Context: context.Background(), client: installClient}
	srv.provisionInstalledOAuth(rc, admin, installed)
	p, ok, readErr := srv.oauth.provider(context.Background(), providerID)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !ok || p.ClientID != "server-issued-client" || p.RedirectURI != "https://"+host+"/_nelvi/oauth/callback" {
		t.Fatalf("provider not provisioned: %#v, %v", p, ok)
	}
	if registrationCalls != 1 {
		t.Fatalf("registration count = %d, want 1", registrationCalls)
	}
	srv.provisionInstalledOAuth(rc, admin, installed)
	if registrationCalls != 1 {
		t.Fatal("reinstall registered duplicate external OAuth client")
	}
	// Installation approval grants *this* app's personal OAuth action to
	// ordinary members without global OAuth IAM or manual user/group IDs.
	member, err := data.CreateUser(context.Background(), "oauth-member", "OAuth Member", "user", "Password123!")
	if err != nil {
		t.Fatal(err)
	}
	ordinary, ok := mustContextualUserRead(t, data, member.ID, admin.OrganizationID)
	if !ok {
		t.Fatal("member organization context unavailable")
	}
	decision, decisionErr := srv.authz.Decide(context.Background(), ordinary, "nelvi.oauth2.connect")
	if decisionErr != nil {
		t.Fatal(decisionErr)
	}
	if decision.Allowed {
		t.Fatal("test member unexpectedly has a global OAuth grant")
	}
	for _, check := range []struct {
		app, permission string
		want            bool
	}{
		{appID, "nelvi.oauth2.connect", true}, {appID, "nelvi.oauth2.request", true},
		{"com.example.other", "nelvi.oauth2.connect", false}, {"", "nelvi.oauth2.request", false},
	} {
		allowed, err := srv.oauthPermissionApproved(context.Background(), ordinary, check.app, check.permission)
		if err != nil || allowed != check.want {
			t.Fatalf("OAuth permission %s/%s: %v, %v", check.app, check.permission, allowed, err)
		}
	}
	memberClient := &client{workspaceHost: host, oauthBrowser: strings.Repeat("c", 43)}
	memberToken, memberSession, err := srv.createSession(context.Background(), ordinary.ID, protocol.ClientInfo{Kind: "web"})
	if err != nil {
		t.Fatal(err)
	}
	memberClient.setAuth(ordinary, memberToken, memberSession)
	memberResult := srv.dispatch(&requestContext{Context: context.Background(), server: srv, client: memberClient, request: protocol.Request{
		ID: "member-login", Method: "auth.oauth2.connection.open", Params: json.RawMessage(`{"provider":"provider-example"}`), Context: &protocol.ClientContext{AppID: appID},
	}}).response
	if !memberResult.OK {
		t.Fatalf("ordinary app user could not open OAuth login: %+v", memberResult.Error)
	}
	// The same ordinary member also completes the existing PKCE/browser-bound
	// callback path. No synthetic token is exposed to apps or the browser.
	loginURL := memberResult.Result.(map[string]any)["url"].(string)
	loginRequest := httptest.NewRequest(http.MethodGet, "https://"+host+loginURL, nil)
	loginRequest.AddCookie(&http.Cookie{Name: oauthBrowserCookie, Value: memberClient.oauthBrowser})
	loginResponse := httptest.NewRecorder()
	srv.handleOAuthConnect(loginResponse, loginRequest)
	if loginResponse.Code != http.StatusFound {
		t.Fatalf("member connect failed: %d %s", loginResponse.Code, loginResponse.Body.String())
	}
	providerRedirect, err := url.Parse(loginResponse.Header().Get("Location"))
	if err != nil || providerRedirect.Query().Get("state") == "" {
		t.Fatalf("member redirect invalid: %v", err)
	}
	callbackRequest := httptest.NewRequest(http.MethodGet, "https://"+host+"/_nelvi/oauth/callback?code=issued-code&state="+url.QueryEscape(providerRedirect.Query().Get("state")), nil)
	callbackRequest.AddCookie(&http.Cookie{Name: oauthBrowserCookie, Value: memberClient.oauthBrowser})
	callbackResponse := httptest.NewRecorder()
	srv.handleOAuthCallback(callbackResponse, callbackRequest)
	if callbackResponse.Code != http.StatusSeeOther {
		t.Fatalf("member callback failed: %d %s", callbackResponse.Code, callbackResponse.Body.String())
	}
	if len(installed.Components) != 1 {
		t.Fatalf("missing installed component %#v", installed.Components)
	}
	if !oauthInstallNeedsApproval([]narstore.Component{installed.Components[0]}, nil) {
		t.Fatal("install must require original app approval")
	}
	// A user can now obtain the normal, browser-bound OAuth login ticket.
	installClient.oauthBrowser = strings.Repeat("b", 43)
	token, session, err := srv.createSession(context.Background(), admin.ID, protocol.ClientInfo{Kind: "web"})
	if err != nil {
		t.Fatal(err)
	}
	installClient.setAuth(admin, token, session)
	result := srv.dispatch(&requestContext{Context: context.Background(), server: srv, client: installClient, request: protocol.Request{
		ID: "auto-login", Method: "auth.oauth2.connection.open", Params: json.RawMessage(`{"provider":"provider-example"}`), Context: &protocol.ClientContext{AppID: appID},
	}}).response
	if !result.OK {
		t.Fatalf("login ticket denied after automatic provisioning: %+v", result.Error)
	}
}

func TestOAuthAutoprovisionRejectsUndeclaredAndUnsafeDestinations(t *testing.T) {
	basic := nar.OAuthIntegration{Provider: "example", Scopes: []string{"files.read"}, Registration: &nar.OAuthProviderRegistration{
		Name: "Example", AuthorizationEndpoint: "https://identity.example.org/authorize", TokenEndpoint: "https://identity.example.org/token", RegistrationEndpoint: "https://identity.example.org/register", AllowedOrigins: []string{"https://api.example.org"},
	}}
	for _, tc := range []struct {
		name   string
		change func(*nar.OAuthIntegration)
	}{
		{"localhost registration", func(i *nar.OAuthIntegration) {
			i.Registration.AuthorizationEndpoint = "https://localhost/authorize"
			i.Registration.RegistrationEndpoint = "https://localhost/register"
		}},
		{"private IP token", func(i *nar.OAuthIntegration) { i.Registration.TokenEndpoint = "https://127.0.0.1/token" }},
		{"no registration", func(i *nar.OAuthIntegration) { i.Registration.RegistrationEndpoint = "" }},
		{"different registration origin", func(i *nar.OAuthIntegration) {
			i.Registration.RegistrationEndpoint = "https://other.example.org/register"
		}},
		{"invalid origin", func(i *nar.OAuthIntegration) {
			i.Registration.AllowedOrigins = []string{"https://api.example.org/private"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := basic
			spec := *basic.Registration
			item.Registration = &spec
			tc.change(&item)
			if err := nar.ValidateOAuthIntegrations([]nar.OAuthIntegration{item}, []string{"nelvi.oauth2.connect"}, ""); err == nil {
				t.Fatal("unsafe provider metadata accepted")
			}
		})
	}
}

// Compile-time verification that automatic registration uses the canonical type.
var _ = oauthclient.Provider{}
