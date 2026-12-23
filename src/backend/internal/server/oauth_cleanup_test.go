package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/oauthclient"
	"nelvi/internal/persistence"
	"nelvi/internal/secrets"
	"nelvi/internal/statebackend"
	"nelvi/internal/store"
)

// Fail one physical OAuth deletion, not the installation transaction.
type cleanupFaultStorage struct {
	oauthStateStorage
	failKey string
}

func (f *cleanupFaultStorage) DeleteOAuthRecordIfMatch(ctx context.Context, expected store.OAuthStateRecord) (bool, error) {
	if f.failKey == expected.Key {
		return false, statebackend.ErrUnavailable
	}
	return f.oauthStateStorage.DeleteOAuthRecordIfMatch(ctx, expected)
}

type cleanupFaultRepository struct {
	persistence.Repository
	enqueueErr  error
	finalizeErr error
	ackErr      error
}

func (f *cleanupFaultRepository) EnqueueOAuthCleanup(ctx context.Context, job store.OAuthCleanup) error {
	if f.enqueueErr != nil {
		return f.enqueueErr
	}
	return f.Repository.EnqueueOAuthCleanup(ctx, job)
}
func (f *cleanupFaultRepository) UnassignAllOrganizationBundlesByInstallation(ctx context.Context, id string) (int, error) {
	if f.finalizeErr != nil {
		return 0, f.finalizeErr
	}
	return f.Repository.UnassignAllOrganizationBundlesByInstallation(ctx, id)
}
func (f *cleanupFaultRepository) AcknowledgeOutbox(ctx context.Context, ids []string) error {
	if f.ackErr != nil {
		return f.ackErr
	}
	return f.Repository.AcknowledgeOutbox(ctx, ids)
}

func cleanupTestApp(t *testing.T, srv *Server, id string) (narstore.Installation, []byte) {
	t.Helper()
	doc := nar.NewDocument(nar.FormatApp, id, "1.0.0", "Cleanup Test")
	doc.Permissions = []string{"nelvi.oauth2.connect"}
	doc.App = &nar.AppSpec{Targets: []string{"workspace"}, Windows: []nar.WindowDefinition{{ID: "main", Title: "Test", UI: "ui.main", Initial: true}}, OAuthIntegrations: []nar.OAuthIntegration{{Provider: "example", Scopes: []string{"read"}}}}
	doc.Resources = []nar.Resource{nar.NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	raw, err := nar.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = srv.narStore.InstallArtifact(id+".napp", raw); err != nil {
		t.Fatal(err)
	}
	inst, ok, err := srv.narStore.Get(id)
	if err != nil || !ok {
		t.Fatalf("get installation: %v %v", ok, err)
	}
	return inst, raw
}

func cleanupTestConnection(t *testing.T, manager *oauthManager, user, org, app, binding string, generation time.Time) string {
	t.Helper()
	key := user + "|" + org + "|" + app + "|example"
	err := manager.putConnection(context.Background(), key, oauthConnection{UserID: user, OrganizationID: org, AppID: app, ProviderID: "example", Binding: binding, InstalledAt: generation, Updated: time.Now(), Token: oauthclient.Token{AccessToken: "TEST_SECRET_ACCESS", RefreshToken: "TEST_SECRET_REFRESH"}})
	if err != nil {
		t.Fatal(err)
	}
	return key
}
func cleanupTestAssertConnection(t *testing.T, manager *oauthManager, key string, want bool) {
	t.Helper()
	_, ok, err := manager.getConnection(context.Background(), key)
	if err != nil || ok != want {
		t.Fatalf("connection %s: found=%v want=%v err=%v", key, ok, want, err)
	}
}
func cleanupTestPending(t *testing.T, db *store.Store, want int) []store.OutboxEvent {
	t.Helper()
	jobs, err := db.PendingOutboxForDispatch(context.Background(), 0, true)
	if err != nil || len(jobs) != want {
		t.Fatalf("private outbox: count=%d want=%d err=%v", len(jobs), want, err)
	}
	return jobs
}
func cleanupTestProtector(t *testing.T) *secrets.AESGCMProtector {
	t.Helper()
	p, err := secrets.NewAESGCMProtector([]byte("01234567890123456789012345678901"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestS106OAuthCleanupRetryRestartAndReinstall(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, _, err := store.Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{BundleDir: t.TempDir(), DataDir: t.TempDir(), EventReplayCapacity: 32, SecretsMasterKey: base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901"))}
	srv, err := newTestServer(t, cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	admin, ok := mustContextualUserRead(t, db, mustListUsers(t, db)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("admin missing")
	}
	protector := cleanupTestProtector(t)
	if err := srv.oauth.bind(db, protector); err != nil {
		t.Fatal(err)
	}
	inst, raw := cleanupTestApp(t, srv, "com.example.oauth-cleanup")
	old1 := cleanupTestConnection(t, srv.oauth, "user1", "org1", inst.ID, "old-binding", inst.InstalledAt)
	old2 := cleanupTestConnection(t, srv.oauth, "user2", "org2", inst.ID, "old-binding", inst.InstalledAt)
	replaced := cleanupTestConnection(t, srv.oauth, "user3", "org2", inst.ID, "old-binding", inst.InstalledAt)
	legacy := cleanupTestConnection(t, srv.oauth, "user4", "org2", inst.ID, "", inst.InstalledAt)
	other := cleanupTestConnection(t, srv.oauth, "user1", "org1", "com.example.other", "other", inst.InstalledAt)
	srv.oauth.storage = &cleanupFaultStorage{oauthStateStorage: db, failKey: oauthKey("connection", old2)}
	result := dispatchNARTest(t, srv, admin, "nar.installations.uninstall", map[string]any{"id": inst.ID, "deleteArtifacts": true})
	if !result.OK {
		t.Fatalf("uninstall: %+v", result.Error)
	}
	jobs := cleanupTestPending(t, db, 1)
	if strings.Contains(string(jobs[0].Data), "TEST_SECRET") || strings.Contains(string(jobs[0].Data), "user1") {
		t.Fatal("private job contains credential or user data")
	}
	// Public outbox dispatch must neither publish nor acknowledge the cleanup job.
	srv.flushOutbox()
	cleanupTestPending(t, db, 1)
	srv.flushOAuthCleanup()
	cleanupTestPending(t, db, 1)
	cleanupTestAssertConnection(t, srv.oauth, old1, false)
	cleanupTestAssertConnection(t, srv.oauth, old2, true)
	// Reopen both stores and OAuth manager using the same persisted state/key.
	reopened, _, err := store.Open(dir, "", "")
	if err != nil {
		t.Fatal(err)
	}
	restarted, err := newTestServer(t, cfg, reopened)
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.oauth.bind(reopened, protector); err != nil {
		t.Fatal(err)
	}
	cleanupTestPending(t, reopened, 1)
	if _, err := restarted.narStore.InstallArtifact(inst.ID+".napp", raw); err != nil {
		t.Fatal(err)
	}
	current, ok, err := restarted.narStore.Get(inst.ID)
	if err != nil || !ok || current.InstalledAt.Equal(inst.InstalledAt) {
		t.Fatalf("reinstall generation: %v %v", current.InstalledAt, err)
	}
	newKey := cleanupTestConnection(t, restarted.oauth, "user3", "org2", inst.ID, "new-binding", current.InstalledAt)
	if newKey != replaced {
		t.Fatal("test must overwrite exact connection key")
	}
	restarted.flushOAuthCleanup()
	cleanupTestPending(t, reopened, 0)
	cleanupTestAssertConnection(t, restarted.oauth, old1, false)
	cleanupTestAssertConnection(t, restarted.oauth, old2, false)
	cleanupTestAssertConnection(t, restarted.oauth, newKey, true)
	cleanupTestAssertConnection(t, restarted.oauth, legacy, true)
	cleanupTestAssertConnection(t, restarted.oauth, other, true)
	// At-least-once delivery: stale duplicate is harmless.
	if err := restarted.dispatchOAuthCleanup(ctx, jobs[0]); err != nil {
		t.Fatal(err)
	}
	cleanupTestAssertConnection(t, restarted.oauth, newKey, true)
	snapshot, err := os.ReadFile(filepath.Join(dir, "nelvi-state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(snapshot), "TEST_SECRET") {
		t.Fatal("plaintext credential persisted")
	}
}

func TestS106OAuthCleanupPreparationAndRollback(t *testing.T) {
	srv, db, admin := fileTestServer(t)
	if err := srv.oauth.bind(db, cleanupTestProtector(t)); err != nil {
		t.Fatal(err)
	}
	inst, _ := cleanupTestApp(t, srv, "com.example.oauth-rollback")
	key := cleanupTestConnection(t, srv.oauth, admin.ID, admin.OrganizationID, inst.ID, "binding", inst.InstalledAt)
	fail := &cleanupFaultRepository{Repository: db, enqueueErr: statebackend.ErrUnavailable}
	srv.store = fail
	uninstall := func() bool {
		return dispatchNARTest(t, srv, admin, "nar.installations.uninstall", map[string]any{"id": inst.ID}).OK
	}
	if uninstall() {
		t.Fatal("uninstall succeeded without durable intent")
	}
	if _, ok, err := srv.narStore.Get(inst.ID); err != nil || !ok {
		t.Fatalf("installation lost: %v", err)
	}
	cleanupTestPending(t, db, 0)
	fail.enqueueErr = nil
	fail.finalizeErr = statebackend.ErrUnavailable
	if uninstall() {
		t.Fatal("failed finalize reported success")
	}
	if _, ok, err := srv.narStore.Get(inst.ID); err != nil || !ok {
		t.Fatalf("rollback did not restore installation: %v", err)
	}
	cleanupTestPending(t, db, 1)
	srv.flushOAuthCleanup()
	cleanupTestPending(t, db, 0)
	cleanupTestAssertConnection(t, srv.oauth, key, true)
	fail.finalizeErr = nil
	if !uninstall() {
		t.Fatal("uninstall retry failed")
	}
	fail.ackErr = statebackend.ErrUnavailable
	srv.flushOAuthCleanup()
	cleanupTestPending(t, db, 1)
	cleanupTestAssertConnection(t, srv.oauth, key, false)
	fail.ackErr = nil
	srv.flushOAuthCleanup()
	cleanupTestPending(t, db, 0)
}

func TestS106OAuthCleanupGuardAndPrivateDispatch(t *testing.T) {
	srv, db, admin := fileTestServer(t)
	if err := srv.oauth.bind(db, cleanupTestProtector(t)); err != nil {
		t.Fatal(err)
	}
	inst, _ := cleanupTestApp(t, srv, "com.example.oauth-guard")
	key := cleanupTestConnection(t, srv.oauth, admin.ID, admin.OrganizationID, inst.ID, "binding", inst.InstalledAt)
	result := dispatchNARTest(t, srv, admin, "nar.bundles.uninstall", map[string]any{"id": inst.ID})
	if !result.OK {
		t.Fatalf("uninstall: %+v", result.Error)
	}
	jobs := cleanupTestPending(t, db, 1)
	guard, err := srv.locks.Acquire(context.Background(), oauthConnectionLockKey(inst.ID, key))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	err = srv.dispatchOAuthCleanup(ctx, jobs[0])
	cancel()
	guard.Release()
	if !errors.Is(err, statebackend.ErrLockUnavailable) {
		t.Fatalf("cleanup ignored connection guard: %v", err)
	}
	cleanupTestPending(t, db, 1)
	cleanupTestAssertConnection(t, srv.oauth, key, true)
	forged := jobs[0]
	forged.Internal = false
	if err := srv.dispatchOAuthCleanup(context.Background(), forged); err == nil {
		t.Fatal("public event accepted as private work")
	}
	cleanupTestAssertConnection(t, srv.oauth, key, true)
	malformed := jobs[0]
	malformed.Data = json.RawMessage(`{"installationId":""}`)
	if err := srv.dispatchOAuthCleanup(context.Background(), malformed); err == nil {
		t.Fatal("invalid job accepted")
	}
	srv.flushOAuthCleanup()
	cleanupTestPending(t, db, 0)
	cleanupTestAssertConnection(t, srv.oauth, key, false)
}

type cleanupReplacingStorage struct {
	oauthStateStorage
	replace func() error
}

func (f *cleanupReplacingStorage) DeleteOAuthRecordIfMatch(ctx context.Context, expected store.OAuthStateRecord) (bool, error) {
	if f.replace != nil {
		replace := f.replace
		f.replace = nil
		if err := replace(); err != nil {
			return false, err
		}
	}
	return f.oauthStateStorage.DeleteOAuthRecordIfMatch(ctx, expected)
}

func TestS106OAuthCleanupChangedRecordAndUnavailableNAR(t *testing.T) {
	srv, db, admin := fileTestServer(t)
	if err := srv.oauth.bind(db, cleanupTestProtector(t)); err != nil {
		t.Fatal(err)
	}
	inst, _ := cleanupTestApp(t, srv, "com.example.oauth-compare")
	key := cleanupTestConnection(t, srv.oauth, admin.ID, admin.OrganizationID, inst.ID, "old", inst.InstalledAt)
	if result := dispatchNARTest(t, srv, admin, "nar.installations.uninstall", map[string]any{"id": inst.ID}); !result.OK {
		t.Fatalf("uninstall: %+v", result.Error)
	}
	jobs := cleanupTestPending(t, db, 1)
	statePath := filepath.Join(srv.cfg.DataDir, "nar-store", "nar-store.cbor")
	raw, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}
	if err := srv.dispatchOAuthCleanup(context.Background(), jobs[0]); !errors.Is(err, statebackend.ErrUnavailable) {
		t.Fatalf("missing catalog must not authorize deletion: %v", err)
	}
	cleanupTestAssertConnection(t, srv.oauth, key, true)
	cleanupTestPending(t, db, 1)
	if err := os.WriteFile(statePath, []byte("broken catalog"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := srv.dispatchOAuthCleanup(context.Background(), jobs[0]); !errors.Is(err, statebackend.ErrUnavailable) {
		t.Fatalf("invalid catalog must not authorize deletion: %v", err)
	}
	cleanupTestAssertConnection(t, srv.oauth, key, true)
	cleanupTestPending(t, db, 1)
	if err := os.WriteFile(statePath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	protector := srv.oauth.protector
	srv.oauth.protector = nil
	if err := srv.dispatchOAuthCleanup(context.Background(), jobs[0]); !errors.Is(err, statebackend.ErrUnavailable) {
		t.Fatalf("missing key acknowledged encrypted work: %v", err)
	}
	srv.oauth.protector = protector
	cleanupTestPending(t, db, 1)
	cleanupTestAssertConnection(t, srv.oauth, key, true)
	replacement := oauthConnection{UserID: admin.ID, OrganizationID: admin.OrganizationID, AppID: inst.ID, ProviderID: "example", Binding: "new", InstalledAt: inst.InstalledAt.Add(time.Second), Token: oauthclient.Token{AccessToken: "new-token"}}
	srv.oauth.storage = &cleanupReplacingStorage{oauthStateStorage: db, replace: func() error { return srv.oauth.putConnection(context.Background(), key, replacement) }}
	if err := srv.dispatchOAuthCleanup(context.Background(), jobs[0]); err == nil {
		t.Fatal("changed record must trigger retry")
	}
	cleanupTestPending(t, db, 1)
	got, ok, err := srv.oauth.getConnection(context.Background(), key)
	if err != nil || !ok || got.Binding != "new" {
		t.Fatalf("replacement removed: %v %v", ok, err)
	}
	srv.flushOAuthCleanup()
	cleanupTestPending(t, db, 0)
	cleanupTestAssertConnection(t, srv.oauth, key, true)
}
