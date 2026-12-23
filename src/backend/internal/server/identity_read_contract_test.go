package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"nelvi/internal/authz"
	"nelvi/internal/config"
	"nelvi/internal/persistence"
	"nelvi/internal/protocol"
	"nelvi/internal/runtimeprovider"
	secretservice "nelvi/internal/secrets"
	"nelvi/internal/store"
)

// Fault injection at the existing repository port: no alternative auth path.
type identityReadFault struct {
	persistence.Repository
	sessionUnavailable, sessionListUnavailable bool
}

func (f *identityReadFault) ResolveSession(ctx context.Context, token string) (store.PublicUser, store.PublicSession, bool, error) {
	if f.sessionUnavailable {
		return store.PublicUser{}, store.PublicSession{}, false, errors.New("state unavailable")
	}
	return f.Repository.ResolveSession(ctx, token)
}
func (f *identityReadFault) ListSessions(ctx context.Context, user string) ([]store.PublicSession, error) {
	if f.sessionListUnavailable {
		return nil, errors.New("state unavailable")
	}
	return f.Repository.ListSessions(ctx, user)
}
func TestIdentityReadFailureDoesNotRevokeSession(t *testing.T) {
	ctx := context.Background()
	db := testStore(t)
	admin, ok, err := db.Authenticate(ctx, "admin", "AdminPass123!")
	if err != nil || !ok {
		t.Fatalf("admin: %v", err)
	}
	token, auth, err := db.CreateSession(context.Background(), admin.ID, "identity-read-test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	repo := &identityReadFault{Repository: db}
	srv, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), StaticDir: t.TempDir(), EventReplayCapacity: 32}, repo)
	if err != nil {
		t.Fatal(err)
	}
	c := &client{}
	c.setAuth(admin, token, auth)
	rpc := func(method string) protocol.Response {
		return srv.dispatch(&requestContext{Context: ctx, server: srv, client: c, request: protocol.Request{ID: "read-contract", Method: method}}).response
	}
	checkUnavailable := func(r protocol.Response) {
		t.Helper()
		if r.OK || r.Error == nil || r.Error.Code != "SERVICE_UNAVAILABLE" || r.Error.Category != "unavailable" || !r.Error.Retryable {
			t.Fatalf("unexpected response: %+v", r)
		}
	}
	repo.sessionUnavailable = true
	checkUnavailable(rpc("system.bootstrap"))
	if _, _, _, cached := c.authSnapshot(); !cached {
		t.Fatal("database failure cleared existing identity")
	}
	if _, _, valid, err := srv.resumeSession(ctx, token); err == nil || valid {
		t.Fatalf("resume failure: valid=%v err=%v", valid, err)
	}
	repo.sessionUnavailable = false
	if _, valid, err := srv.currentAuthenticatedUser(ctx, c); err != nil || !valid {
		t.Fatalf("resume after recovery: %v %v", valid, err)
	}
	repo.sessionListUnavailable = true
	if valid, err := srv.nativeLoginBindingCurrent(ctx, runtimeprovider.Session{UserID: admin.ID}); err == nil || valid {
		t.Fatal("unknown native login binding accepted")
	}
	repo.sessionListUnavailable = false
	if revoked, err := db.RevokeSession(context.Background(), auth.ID); err != nil || !revoked {
		t.Fatal("revoke failed", err)
	}
	if _, valid, err := srv.currentAuthenticatedUser(ctx, c); err != nil || valid {
		t.Fatalf("revocation not distinguished: %v %v", valid, err)
	}
	if _, _, _, cached := c.authSnapshot(); cached {
		t.Fatal("verified revocation did not clear identity")
	}
}

// Check the public HTTP boundary and OAuth's direct record access independently
// of an authenticated session, since providers are advertised before login.
type identityDirectoryFault struct {
	persistence.Repository
	unavailable bool
}

func (f *identityDirectoryFault) OAuthRecords(ctx context.Context, prefix string) ([]store.OAuthStateRecord, error) {
	if f.unavailable {
		return nil, errors.New("state unavailable")
	}
	return f.Repository.OAuthRecords(ctx, prefix)
}
func (f *identityDirectoryFault) OAuthRecord(ctx context.Context, key string) (store.OAuthStateRecord, bool, error) {
	if f.unavailable {
		return store.OAuthStateRecord{}, false, errors.New("state unavailable")
	}
	return f.Repository.OAuthRecord(ctx, key)
}
func (f *identityDirectoryFault) AuthorizationSnapshot(ctx context.Context, userID, orgID, bundleID string) (store.AuthorizationSnapshot, error) {
	if f.unavailable {
		return store.AuthorizationSnapshot{}, errors.New("state unavailable")
	}
	return f.Repository.AuthorizationSnapshot(ctx, userID, orgID, bundleID)
}
func TestIdentityDirectoryFailureOAuthAndGroups(t *testing.T) {
	ctx := context.Background()
	srv, db, _ := fileTestServer(t)
	repo := &identityDirectoryFault{Repository: db}
	protector, err := secretservice.NewAESGCMProtector([]byte("01234567890123456789012345678901"))
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.oauth.bind(repo, protector); err != nil {
		t.Fatal(err)
	}
	srv.authz = authz.New(repo)
	srv.store = repo
	created, err := db.CreateUser(context.Background(), "ordinary", "Ordinary", "user", "Password123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetOrganizationAssignment(context.Background(), store.DefaultOrganizationID, created.ID, "admin", nil); err != nil {
		t.Fatal(err)
	}
	user, _, err := db.ContextualUser(ctx, created.ID, store.DefaultOrganizationID)
	if err != nil {
		t.Fatal(err)
	}
	response := func() int {
		w := httptest.NewRecorder()
		srv.handleOAuthProviders(w, httptest.NewRequest(http.MethodGet, "https://workspace.example/_nelvi/oauth/providers", nil))
		return w.Code
	}
	if code := response(); code != http.StatusOK {
		t.Fatalf("healthy providers HTTP %d", code)
	}
	repo.unavailable = true
	if code := response(); code != http.StatusServiceUnavailable {
		t.Fatalf("unavailable providers HTTP %d", code)
	}
	if _, ok, err := srv.oauth.provider(ctx, "missing"); ok || !errors.Is(err, errOAuthStateUnavailable) {
		t.Fatalf("provider: %v %v", ok, err)
	}
	if _, ok, err := srv.oauth.getConnection(ctx, "missing"); ok || !errors.Is(err, errOAuthStateUnavailable) {
		t.Fatalf("connection: %v %v", ok, err)
	}
	if _, err := srv.oauth.listConnections(ctx, ""); !errors.Is(err, errOAuthStateUnavailable) {
		t.Fatalf("connections: %v", err)
	}
	if d, err := srv.authz.Decide(ctx, user, "nelvi.registry.read"); d.Allowed || err == nil {
		t.Fatalf("grant on failed group read: %+v %v", d, err)
	}
	if p, err := srv.authz.Effective(ctx, user); len(p) != 0 || err == nil {
		t.Fatalf("permissions on failed group read: %v %v", p, err)
	}
	if allowed, err := srv.oauthPermissionApproved(ctx, user, "example", "nelvi.oauth2.connect"); allowed || err == nil {
		t.Fatalf("OAuth permission: %v %v", allowed, err)
	}
	repo.unavailable = false
	if code := response(); code != http.StatusOK {
		t.Fatalf("recovered providers HTTP %d", code)
	}
	if _, ok, err := srv.oauth.getConnection(ctx, "missing"); ok || err != nil {
		t.Fatalf("missing connection: %v %v", ok, err)
	}
	if d, err := srv.authz.Decide(ctx, user, "nelvi.registry.read"); !d.Allowed || err != nil {
		t.Fatalf("recovered grant: %+v %v", d, err)
	}
}
