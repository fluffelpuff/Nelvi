package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nelvi/internal/oauthclient"
	"nelvi/internal/protocol"
	secretservice "nelvi/internal/secrets"
	"nelvi/internal/store"
)

func TestRC12119OAuthEncryptedPersistenceAndOneTimeFlows(t *testing.T) {
	dir := t.TempDir()
	repository, _, err := store.Open(dir, "admin", "SafePassword123!")
	if err != nil {
		t.Fatal(err)
	}
	key := []byte("01234567890123456789012345678901")
	protector, err := secretservice.NewAESGCMProtector(key)
	if err != nil {
		t.Fatal(err)
	}
	first, _ := loadOAuthManager("")
	if err := first.bind(repository, protector); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	conn := oauthConnection{UserID: "user", OrganizationID: "org", AppID: "example", ProviderID: "api", Token: oauthclient.Token{AccessToken: "TOP_SECRET_ACCESS", RefreshToken: "TOP_SECRET_REFRESH", ExpiresAt: now.Add(time.Hour), TokenType: "Bearer"}, Updated: now}
	if err := first.putConnection(context.Background(), "user|org|example|api", conn); err != nil {
		t.Fatal(err)
	}
	if err := first.putPending(context.Background(), oauthPending{Mode: "login", State: "state", Nonce: "NONCE_SECRET", Host: "workspace.example", Expires: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if err := first.putTicket(context.Background(), "ticket", oauthPending{Mode: "connection", Verifier: "VERIFIER_SECRET", Expires: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if err := first.putGrant(context.Background(), "grant", oidcGrant{UserID: "user", Expires: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	provider := oauthclient.Provider{ID: "zitadel", Name: "Zitadel", Kind: "login", Issuer: "https://id.example.com", ClientID: "client", ClientSecret: "TOP_SECRET_CLIENT", RedirectURI: "https://workspace.example/_nelvi/oauth/callback"}
	if err := first.saveProvider(context.Background(), provider); err != nil {
		t.Fatal(err)
	}
	state, err := os.ReadFile(filepath.Join(dir, "nelvi-state.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"TOP_SECRET_ACCESS", "TOP_SECRET_REFRESH", "TOP_SECRET_CLIENT", "NONCE_SECRET", "VERIFIER_SECRET"} {
		if strings.Contains(string(state), secret) {
			t.Fatalf("plaintext secret %s in durable state", secret)
		}
	}
	reopened, _, err := store.Open(dir, "", "")
	if err != nil {
		t.Fatal(err)
	}
	other, _ := loadOAuthManager("")
	if err := other.bind(reopened, protector); err != nil {
		t.Fatal(err)
	}
	restored, ok, err := other.getConnection(context.Background(), "user|org|example|api")
	if err != nil || !ok || restored.Token.RefreshToken != "TOP_SECRET_REFRESH" || restored.Token.ExpiresAt.IsZero() {
		t.Fatalf("connection lost on restart: %v %v %+v", ok, err, restored)
	}
	if _, ok, err := other.takePending(context.Background(), "state"); err != nil || !ok {
		t.Fatalf("pending flow not recovered: %v %v", ok, err)
	}
	if _, ok, err := other.takePending(context.Background(), "state"); err != nil || ok {
		t.Fatal("replayed state succeeded", ok, err)
	}
	if _, ok, err := other.takeTicket(context.Background(), "ticket"); err != nil || !ok {
		t.Fatalf("ticket not recovered: %v %v", ok, err)
	}
	if _, ok, err := other.takeGrant(context.Background(), "grant"); err != nil || !ok {
		t.Fatalf("grant not recovered: %v %v", ok, err)
	}
	listed, err := other.providerSummary(context.Background())
	if err != nil || len(listed) != 1 {
		t.Fatal(err, listed)
	}
	serialized, _ := json.Marshal(listed)
	if strings.Contains(string(serialized), "TOP_SECRET_CLIENT") {
		t.Fatal("client secret disclosed in provider summary")
	}
	wrongKey, _ := secretservice.NewAESGCMProtector([]byte("abcdefghijklmnopqrstuvwxyz123456"))
	third, _ := loadOAuthManager("")
	if err := third.bind(reopened, wrongKey); err == nil {
		t.Fatal("wrong master key was accepted")
	}
}

func TestRC12119OAuthAdminEndpointsDenyOrganizationAdmins(t *testing.T) {
	srv, _, _ := fileTestServer(t)
	for _, method := range []string{"auth.oauth2.providers.manage.list", "auth.oauth2.providers.manage.save", "auth.oauth2.providers.manage.delete", "auth.oauth2.providers.manage.subject.bind", "auth.oauth2.providers.manage.subject.unbind"} {
		input, _ := json.Marshal(map[string]string{"id": "zitadel"})
		rc := &requestContext{Context: context.Background(), server: srv, request: protocol.Request{ID: "test", Method: method, Params: input}}
		output, handled := srv.dispatchOAuthAdministration(rc, store.PublicUser{Role: "user", OrganizationRole: "admin", OrganizationID: "org"})
		if !handled || output.response.OK {
			t.Fatalf("organization admin was allowed to call %s", method)
		}
	}
}

// OIDC subject links must use an existing Nelvi user and the encrypted provider
// persistence. The administrative API never accepts an arbitrary user ID as a
// free-form UI field, and an organization admin must not be allowed to bind it.
func TestOIDCSubjectBindingsUseExistingHumanAccounts(t *testing.T) {
	srv, repository, admin := fileTestServer(t)
	key, err := secretservice.NewAESGCMProtector([]byte("01234567890123456789012345678901"))
	if err != nil {
		t.Fatal(err)
	}
	manager, err := loadOAuthManager("")
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.bind(repository, key); err != nil {
		t.Fatal(err)
	}
	srv.oauth = manager
	provider := oauthclient.Provider{ID: "test-idp", Name: "Test Identity Provider", Kind: "login", Issuer: "https://id.example.com", ClientID: "test-client", RedirectURI: "https://workspace.example.com/_nelvi/oauth/callback"}
	if err := manager.saveProvider(context.Background(), provider); err != nil {
		t.Fatal(err)
	}
	dispatch := func(method string, params map[string]any, as store.PublicUser) protocol.Response {
		t.Helper()
		input, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		rc := &requestContext{Context: context.Background(), server: srv, request: protocol.Request{ID: "oidc-test", Method: method, Params: input}}
		response, handled := srv.dispatchOAuthAdministration(rc, as)
		if !handled {
			t.Fatalf("method %s was not handled", method)
		}
		return response.response
	}
	params := map[string]any{"providerId": "test-idp", "subject": "stable-oidc-subject", "userId": admin.ID}
	memberBase, err := repository.CreateUserInOrganization(context.Background(), "oidc-org-admin", "Organization Admin", "user", "Password123!", nil, store.DefaultOrganizationID, "admin", nil)
	if err != nil {
		t.Fatal(err)
	}
	member, ok := mustContextualUserRead(t, repository, memberBase.ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("organization admin missing")
	}
	if response := dispatch("auth.oauth2.providers.manage.subject.bind", params, member); response.OK {
		t.Fatal("organization admin linked a user")
	}
	if response := dispatch("auth.oauth2.providers.manage.subject.bind", map[string]any{"providerId": "test-idp", "subject": "not-a-user", "userId": "invented-user-id"}, admin); response.OK {
		t.Fatal("nonexistent user accepted")
	}
	if response := dispatch("auth.oauth2.providers.manage.subject.bind", params, admin); !response.OK {
		t.Fatalf("binding failed: %#v", response.Error)
	}
	stored, ok, readErr := manager.provider(context.Background(), "test-idp")
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !ok || stored.SubjectUserIDs["stable-oidc-subject"] != admin.ID {
		t.Fatalf("stored OIDC binding mismatch: %+v", stored.SubjectUserIDs)
	}
	if response := dispatch("auth.oauth2.providers.manage.list", nil, admin); !response.OK {
		t.Fatalf("provider list failed: %#v", response.Error)
	} else {
		bindings := objectList(resultObject(t, response.Result)["bindings"])
		if len(bindings) != 1 || bindings[0]["username"] != admin.Username {
			t.Fatalf("missing named binding: %+v", bindings)
		}
	}
	if response := dispatch("auth.oauth2.providers.manage.subject.unbind", map[string]any{"providerId": "test-idp", "subject": "stable-oidc-subject"}, admin); !response.OK {
		t.Fatalf("unbind failed: %#v", response.Error)
	}
	stored, _, readErr = manager.provider(context.Background(), "test-idp")
	if readErr != nil {
		t.Fatal(readErr)
	}
	if _, exists := stored.SubjectUserIDs["stable-oidc-subject"]; exists {
		t.Fatal("OIDC binding not removed")
	}
}
