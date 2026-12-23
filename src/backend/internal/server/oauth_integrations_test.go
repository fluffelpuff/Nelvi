package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"nelvi/internal/lockservice"
	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/oauthclient"
	"nelvi/internal/protocol"
	"nelvi/internal/secrets"
)

func TestOAuthIntegrationApprovalTracksAppProviderAndScope(t *testing.T) {
	components := func(scope string) []narstore.Component {
		return []narstore.Component{{ID: "com.example.app", OAuthIntegrations: []nar.OAuthIntegration{
			{Provider: "example", Scopes: []string{scope, "profile"}},
		}}}
	}
	current := components("read")
	if oauthInstallNeedsApproval(current, current) {
		t.Fatal("unchanged declarations require repeated approval")
	}
	for _, next := range [][]narstore.Component{components("write"), nil} {
		if !oauthInstallNeedsApproval(next, current) {
			t.Fatalf("changed declaration did not require approval: %#v", next)
		}
	}
	if !oauthInstallNeedsApproval(current, nil) {
		t.Fatal("new integration did not require approval")
	}
}

func TestOAuthIntegrationTLSLifecycle(t *testing.T) {
	srv, data, admin := fileTestServer(t)
	ctx := context.Background()
	protector, err := secrets.NewAESGCMProtector([]byte("01234567890123456789012345678901"))
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.oauth.bind(data, protector); err != nil {
		t.Fatal(err)
	}

	tokenEndpointCalled := make(chan string, 4)
	pkceChallenge := make(chan string, 1)
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/register":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"client_id":"registered","token_endpoint_auth_method":"none"}`))
		case "/token":
			if err := r.ParseForm(); err != nil || r.Form.Get("client_id") != "registered" {
				http.Error(w, "invalid client", http.StatusBadRequest)
				return
			}
			grant := r.Form.Get("grant_type")
			if grant == "authorization_code" && oauthclient.Challenge(r.Form.Get("code_verifier")) != <-pkceChallenge {
				http.Error(w, "invalid PKCE", http.StatusBadRequest)
				return
			}
			tokenEndpointCalled <- grant
			_, _ = w.Write([]byte(`{"access_token":"test-token","refresh_token":"test-refresh","token_type":"Bearer","scope":"files.read","expires_in":30}`))
		case "/files":
			if r.Header.Get("Authorization") != "Bearer test-token" {
				http.Error(w, "invalid token", http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"files":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()
	srv.oauth.httpClient = provider.Client()

	const host = "workspace.example"
	const appID = "com.example.oauth"
	const providerID = "example"
	p := oauthclient.Provider{ID: providerID, Kind: "connection", Name: "Test provider",
		AuthorizationEndpoint: provider.URL + "/authorize", TokenEndpoint: provider.URL + "/token",
		RegistrationEndpoint: provider.URL + "/register", RedirectURI: "https://" + host + "/_nelvi/oauth/callback",
		AllowedOrigins: []string{provider.URL}, Scopes: []string{"files.read", "files.write"}}
	if err := srv.oauth.saveProvider(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	app := nar.NewDocument(nar.FormatApp, appID, "1.0.0", "OAuth test")
	app.Permissions = []string{"nelvi.oauth2.connect", "nelvi.oauth2.request"}
	app.App = &nar.AppSpec{
		Targets:           []string{"workspace"},
		Windows:           []nar.WindowDefinition{{ID: "main", Title: "Test", UI: "ui.main", Initial: true}},
		OAuthIntegrations: []nar.OAuthIntegration{{Provider: providerID, Scopes: []string{"files.read"}}},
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
	srv.provisionInstalledOAuth(&requestContext{Context: ctx, client: &client{workspaceHost: host}}, admin, installed)
	if registered, ok, err := srv.oauth.provider(context.Background(), providerID); err != nil || !ok || registered.ClientID != "registered" {
		t.Fatal("trusted client registration did not persist")
	}

	browser := strings.Repeat("a", 43)
	connection := &client{workspaceHost: host, oauthBrowser: browser}
	token, session, err := srv.createSession(context.Background(), admin.ID, protocol.ClientInfo{Kind: "web"})
	if err != nil {
		t.Fatal(err)
	}
	connection.setAuth(admin, token, session)
	dispatch := func(method string, params map[string]string) protocol.Response {
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		return srv.dispatch(&requestContext{Context: ctx, server: srv, client: connection, request: protocol.Request{
			ID: "oauth-test", Method: method, Params: raw, Context: &protocol.ClientContext{AppID: appID},
		}}).response
	}
	start := dispatch("auth.oauth2.connection.open", map[string]string{"provider": providerID})
	if !start.OK {
		t.Fatalf("start denied: %+v", start.Error)
	}
	request := func(path string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "https://"+host+path, nil)
		r.AddCookie(&http.Cookie{Name: oauthBrowserCookie, Value: browser})
		return r
	}
	connect := httptest.NewRecorder()
	srv.handleOAuthConnect(connect, request(start.Result.(map[string]any)["url"].(string)))
	if connect.Code != http.StatusFound {
		t.Fatalf("connect status %d: %s", connect.Code, connect.Body)
	}
	redirect, err := url.Parse(connect.Header().Get("Location"))
	if err != nil || redirect.Query().Get("scope") != "files.read" {
		t.Fatalf("unapproved scope in authorization request: %v %v", redirect, err)
	}
	pkceChallenge <- redirect.Query().Get("code_challenge")
	callback := httptest.NewRecorder()
	srv.handleOAuthCallback(callback, request("/_nelvi/oauth/callback?code=test-code&state="+url.QueryEscape(redirect.Query().Get("state"))))
	if callback.Code != http.StatusSeeOther {
		t.Fatalf("callback status %d: %s", callback.Code, callback.Body)
	}
	api := dispatch("auth.oauth2.connection.request", map[string]string{"provider": providerID, "url": provider.URL + "/files"})
	if !api.OK || api.Result.(map[string]any)["status"] != http.StatusOK {
		t.Fatalf("OAuth resource request failed: %+v", api)
	}
	for _, want := range []string{"authorization_code", "refresh_token"} {
		select {
		case got := <-tokenEndpointCalled:
			if got != want {
				t.Fatalf("grant=%s, want %s", got, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("expected %s grant", want)
		}
	}
	if _, err := srv.narStore.SetEnabled(context.Background(), installed.ID, false); err != nil {
		t.Fatal(err)
	}
	if denied := dispatch("auth.oauth2.connection.request", map[string]string{"provider": providerID, "url": provider.URL + "/files"}); denied.OK {
		t.Fatal("disabled app still had OAuth access")
	}
	if _, err := srv.narStore.SetEnabled(context.Background(), installed.ID, true); err != nil {
		t.Fatal(err)
	}
	if !dispatch("auth.oauth2.connection.disconnect", map[string]string{"provider": providerID}).OK {
		t.Fatal("disconnect failed")
	}
	if denied := dispatch("auth.oauth2.connection.request", map[string]string{"provider": providerID, "url": provider.URL + "/files"}); denied.OK {
		t.Fatal("disconnected OAuth token was still usable")
	}
	// A callback that already exchanged its authorization code must not
	// recreate a connection after uninstall and successful cleanup.
	start = dispatch("auth.oauth2.connection.open", map[string]string{"provider": providerID})
	if !start.OK {
		t.Fatalf("late flow start: %+v", start.Error)
	}
	connect = httptest.NewRecorder()
	srv.handleOAuthConnect(connect, request(start.Result.(map[string]any)["url"].(string)))
	if connect.Code != http.StatusFound {
		t.Fatalf("late flow connect: %d", connect.Code)
	}
	redirect, err = url.Parse(connect.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	pkceChallenge <- redirect.Query().Get("code_challenge")
	originalLocks := srv.locks
	var removed bool
	srv.locks = s106LifecycleAcquireHook{delegate: originalLocks, run: func() {
		srv.locks = originalLocks
		result := dispatchNARTest(t, srv, admin, "nar.installations.uninstall", map[string]any{"id": installed.ID})
		if !result.OK {
			t.Fatalf("intervening uninstall: %+v", result.Error)
		}
		srv.flushOAuthCleanup()
		removed = true
	}}
	callback = httptest.NewRecorder()
	srv.handleOAuthCallback(callback, request("/_nelvi/oauth/callback?code=test-code&state="+url.QueryEscape(redirect.Query().Get("state"))))
	if !removed || callback.Code != http.StatusForbidden {
		t.Fatalf("late callback was not rejected after cleanup: removed=%v status=%d", removed, callback.Code)
	}
	if _, ok, err := srv.oauth.getConnection(ctx, admin.ID+"|"+admin.OrganizationID+"|"+appID+"|"+providerID); err != nil || ok {
		t.Fatalf("late callback recreated credentials: %v %v", ok, err)
	}
}

type s106LifecycleAcquireHook struct {
	delegate lockservice.Service
	run      func()
}

func (l s106LifecycleAcquireHook) Acquire(ctx context.Context, key string) (lockservice.Guard, error) {
	if key == "nar.component-store" {
		l.run()
	}
	return l.delegate.Acquire(ctx, key)
}
