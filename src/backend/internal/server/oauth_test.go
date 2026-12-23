package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nelvi/internal/oauthclient"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

func TestRC12118OIDCGrantIsBoundToBrowserAndHostAndSingleUse(t *testing.T) {
	srv, db, _ := fileTestServer(t)
	org, _ := db.CreateOrganization(context.Background(), "OIDC Org", "oidc-test-org")
	user, _ := db.CreateUser(context.Background(), "oidc-grantee", "OIDC user", "user", "LongPassword123456!")
	if _, err := db.SetOrganizationAssignment(context.Background(), org.ID, user.ID, "member", nil); err != nil {
		t.Fatal(err)
	}
	d, err := db.SaveWorkspaceDomain(context.Background(), store.WorkspaceDomain{Hostname: "localhost:9443", OwnerOrganizationID: org.ID, AccessMode: "selected", AllowedOrganizationIDs: []string{org.ID}})
	if err != nil || d.Status != "verified" {
		t.Fatalf("domain %v %v", d, err)
	}
	other, _ := db.CreateOrganization(context.Background(), "Foreign Org", "oidc-foreign")
	foreign, _ := db.CreateUser(context.Background(), "oidc-foreign", "Foreign", "user", "LongPassword123456!")
	db.SetOrganizationAssignment(context.Background(), other.ID, foreign.ID, "member", nil)
	srv.oauth = &oauthManager{providers: map[string]oauthclient.Provider{}, pending: map[string]oauthPending{}, grants: map[string]oidcGrant{}, tickets: map[string]oauthPending{}, connections: map[string]oauthConnection{}}
	exchange := func(grant, host, browser string) protocol.Response {
		data, _ := json.Marshal(map[string]string{"grant": grant})
		rc := &requestContext{Context: context.Background(), server: srv, client: &client{workspaceHost: host, oauthBrowser: browser, clientInfo: protocol.ClientInfo{Kind: "web", Name: "browser"}}, request: protocol.Request{ID: "oidc", Method: "auth.oidc.exchange", Params: data}}
		return srv.dispatch(rc).response
	}
	put := func(id, userID string) {
		srv.oauth.grants[id] = oidcGrant{UserID: userID, Host: "localhost:9443", Browser: "browser-123", Expires: time.Now().Add(time.Minute)}
	}
	put("stolen", user.ID)
	if response := exchange("stolen", "localhost:9443", "other-browser"); response.OK {
		t.Fatal("grant stolen by other browser")
	}
	if response := exchange("stolen", "localhost:9443", "browser-123"); response.OK {
		t.Fatal("grant replay succeeded")
	}
	put("wrong-host", user.ID)
	if response := exchange("wrong-host", "evil.example", "browser-123"); response.OK {
		t.Fatal("cross host grant accepted")
	}
	put("foreign", foreign.ID)
	if response := exchange("foreign", "localhost:9443", "browser-123"); response.OK {
		t.Fatal("foreign organization bypass")
	}
	put("success", user.ID)
	if response := exchange("success", "localhost:9443", "browser-123"); !response.OK {
		t.Fatalf("legitimate identity rejected %+v", response.Error)
	}
	if response := exchange("success", "localhost:9443", "browser-123"); response.OK {
		t.Fatal("grant replay accepted")
	}
}
func TestRC12118OAuthCallbackRejectsMissingStateAndCookie(t *testing.T) {
	srv, _, _ := fileTestServer(t)
	srv.oauth = &oauthManager{providers: map[string]oauthclient.Provider{}, pending: map[string]oauthPending{}, grants: map[string]oidcGrant{}, tickets: map[string]oauthPending{}, connections: map[string]oauthConnection{}}
	p := oauthclient.Provider{ID: "test", Kind: "login", Issuer: "https://login.example", ClientID: "test", RedirectURI: "https://workspace.example/_nelvi/oauth/callback"}
	srv.oauth.providers[p.ID] = p
	srv.oauth.pending["a"] = oauthPending{ProviderID: "test", Host: "workspace.example", Browser: "browser-123", Expires: time.Now().Add(time.Minute)}
	rec := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "https://workspace.example/_nelvi/oauth/callback?state=a&code=code", nil)
	srv.handleOAuthCallback(rec, r)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing browser cookie accepted %d", rec.Code)
	}
	if _, exists := srv.oauth.pending["a"]; exists {
		t.Fatal("callback state not consumed")
	}
	rec = httptest.NewRecorder()
	srv.handleOAuthCallback(rec, r)
	if rec.Code != http.StatusUnauthorized {
		t.Fatal("replayed state accepted")
	}
}

func TestRC12118AppScopedOAuthBindingsAndPermissions(t *testing.T) {
	u := store.PublicUser{ID: "user1", OrganizationID: "org1"}
	rc := &requestContext{Context: s1dTestContext(), request: protocol.Request{Context: &protocol.ClientContext{AppID: "app.one"}}}
	prefix := oauthConnectionKeyPrefix(rc, u)
	if prefix == oauthConnectionKeyPrefix(&requestContext{Context: s1dTestContext(), request: protocol.Request{Context: &protocol.ClientContext{AppID: "app.two"}}}, u) {
		t.Fatal("two apps share OAuth grant")
	}
	if prefix == oauthConnectionKeyPrefix(&requestContext{Context: s1dTestContext(), request: protocol.Request{}}, u) {
		t.Fatal("app inherited direct user OAuth grant")
	}
	for _, tc := range []struct{ name, permission string }{
		{"auth.oauth2.connection.request", "nelvi.oauth2.request"},
		{"auth.oauth2.connection.start", "nelvi.oauth2.connect"},
		{"auth.oauth2.connection.disconnect", "nelvi.oauth2.connect"},
	} {
		def, ok := coreMethod(tc.name)
		if !ok || !def.AppCallable || len(def.Permissions) != 1 || def.Permissions[0] != tc.permission {
			t.Fatalf("permission missing for %s: %#v", tc.name, def)
		}
	}
}

func TestRC12118AppConnectionTicketCannotBeRedeemedInOtherBrowser(t *testing.T) {
	srv, _, _ := fileTestServer(t)
	p := oauthclient.Provider{ID: "external", Name: "API", Kind: "connection", ClientID: "x", AuthorizationEndpoint: "https://identity.example/authorize", TokenEndpoint: "https://identity.example/token", RedirectURI: "https://workspace.example/_nelvi/oauth/callback"}
	browser := strings.Repeat("a", 43)
	srv.oauth = &oauthManager{providers: map[string]oauthclient.Provider{"external": p}, pending: map[string]oauthPending{}, grants: map[string]oidcGrant{}, tickets: map[string]oauthPending{}, connections: map[string]oauthConnection{}}
	putTicket := func() {
		srv.oauth.tickets["random-ticket"] = oauthPending{ProviderID: p.ID, Mode: "connection", Browser: browser, Host: "workspace.example", UserID: "u", OrganizationID: "o", AppID: "app", Expires: time.Now().Add(time.Minute)}
	}
	makeRequest := func(cookie string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "https://workspace.example/_nelvi/oauth/connect?ticket=random-ticket", nil)
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: oauthBrowserCookie, Value: cookie})
		}
		w := httptest.NewRecorder()
		srv.handleOAuthConnect(w, r)
		return w
	}
	putTicket()
	if w := makeRequest(strings.Repeat("b", 43)); w.Code != http.StatusForbidden {
		t.Fatalf("stolen ticket accepted %d", w.Code)
	}
	if w := makeRequest(browser); w.Code != http.StatusForbidden {
		t.Fatalf("stolen ticket replay accepted %d", w.Code)
	}
	putTicket()
	if w := makeRequest(browser); w.Code != http.StatusFound {
		t.Fatalf("correct browser rejected %d: %s", w.Code, w.Body)
	}
	if len(srv.oauth.pending) != 1 {
		t.Fatal("valid browser did not create pending OAuth state")
	}
}

func TestRC12118BrowserBindingCookieIsHttpOnlyAndStable(t *testing.T) {
	srv, _, _ := fileTestServer(t)
	r := httptest.NewRequest("GET", "https://workspace.example/_nelvi/oauth/browser", nil)
	w := httptest.NewRecorder()
	srv.handleOAuthBrowser(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("browser init status %d", w.Code)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != oauthBrowserCookie || !cookies[0].HttpOnly || !cookies[0].Secure || len(cookies[0].Value) != 43 {
		t.Fatalf("unsafe browser cookie: %#v", cookies)
	}
	r.AddCookie(cookies[0])
	w = httptest.NewRecorder()
	srv.handleOAuthBrowser(w, r)
	if w.Code != http.StatusNoContent || len(w.Result().Cookies()) != 0 {
		t.Fatal("existing browser cookie should not rotate on init")
	}
}

func TestRC12118ProvidersOnlyAdvertisedOnTheirOwnDomain(t *testing.T) {
	srv, _, _ := fileTestServer(t)
	srv.oauth = &oauthManager{providers: map[string]oauthclient.Provider{
		"one": {ID: "one", Name: "One", Kind: "login", RedirectURI: "https://one.example/_nelvi/oauth/callback"},
		"two": {ID: "two", Name: "Two", Kind: "login", RedirectURI: "https://two.example/_nelvi/oauth/callback"},
		"app": {ID: "app", Name: "API", Kind: "connection", RedirectURI: "https://one.example/_nelvi/oauth/callback"},
	}}
	for host, want := range map[string]string{"one.example": "one", "two.example": "two", "other.example": ""} {
		payload, err := srv.oauthPublicProviders(context.Background(), host)
		if err != nil {
			t.Fatal(err)
		}
		providers := payload["providers"].([]map[string]string)
		if want == "" && len(providers) != 0 || want != "" && (len(providers) != 1 || providers[0]["id"] != want) {
			t.Fatalf("host %s exposed %v", host, providers)
		}
	}
}
