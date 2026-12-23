package store

import (
	"context"
	"errors"
	"nelvi/internal/statebackend"
	"sync"
	"testing"
	"time"
)

type memoryBackend struct {
	mu       sync.Mutex
	raw      []byte
	failSave bool
}

func (m *memoryBackend) Load(context.Context) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.raw) == 0 {
		return nil, false, nil
	}
	return append([]byte(nil), m.raw...), true, nil
}
func (m *memoryBackend) Save(_ context.Context, raw []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failSave {
		return errors.New("save failed")
	}
	m.raw = append([]byte(nil), raw...)
	return nil
}
func (m *memoryBackend) Health(context.Context) error { return nil }
func (m *memoryBackend) Close() error                 { return nil }
func (m *memoryBackend) Name() string                 { return "memory" }

func TestOpenWithBackendPersistsSameStoreSemantics(t *testing.T) {
	backend := &memoryBackend{}
	s, _, err := OpenWithBackend(backend, "", "admin", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	if s.BackendName() != "memory" {
		t.Fatalf("backend=%q", s.BackendName())
	}
	if len(mustListUsers(t, s)) != 1 {
		t.Fatalf("users=%d", len(mustListUsers(t, s)))
	}
	s2, _, err := OpenWithBackend(backend, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(mustListUsers(t, s2)) != 1 {
		t.Fatalf("reloaded users=%d", len(mustListUsers(t, s2)))
	}
}

func TestBackendSaveFailureRollsBackMutation(t *testing.T) {
	backend := &memoryBackend{}
	s, _, err := OpenWithBackend(backend, "", "admin", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	before := len(mustListUsers(t, s))
	backend.failSave = true
	if _, err := s.CreateUser(context.Background(), "second", "Second", "user", "0123456789abcdef"); err == nil {
		t.Fatal("expected save failure")
	}
	if got := len(mustListUsers(t, s)); got != before {
		t.Fatalf("mutation not rolled back: %d -> %d", before, got)
	}
}

type coordinatedMemoryBackend struct {
	stateMu       sync.Mutex
	lockMu        sync.Mutex
	raw           []byte
	rev           uint64
	failRead      bool
	failLock      bool
	guardedLoads  int
	guardedSaves  int
	guardReleases int
}

func (m *coordinatedMemoryBackend) Load(ctx context.Context) ([]byte, bool, error) {
	raw, found, _, err := m.LoadVersioned(ctx)
	return raw, found, err
}
func (m *coordinatedMemoryBackend) LoadVersioned(context.Context) ([]byte, bool, uint64, error) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	if m.failRead {
		return nil, false, 0, errors.New("shared database unavailable")
	}
	if len(m.raw) == 0 {
		return nil, false, m.rev, nil
	}
	return append([]byte(nil), m.raw...), true, m.rev, nil
}
func (m *coordinatedMemoryBackend) Revision(context.Context) (uint64, error) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	if m.failRead {
		return 0, errors.New("shared database unavailable")
	}
	return m.rev, nil
}
func (m *coordinatedMemoryBackend) Save(ctx context.Context, raw []byte) error {
	_, err := m.SaveVersioned(ctx, raw)
	return err
}
func (m *coordinatedMemoryBackend) SaveVersioned(_ context.Context, raw []byte) (uint64, error) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.rev++
	m.raw = append([]byte(nil), raw...)
	return m.rev, nil
}
func (m *coordinatedMemoryBackend) Health(context.Context) error { return nil }
func (m *coordinatedMemoryBackend) Close() error                 { return nil }
func (m *coordinatedMemoryBackend) Name() string                 { return "coordinated-memory" }
func (m *coordinatedMemoryBackend) AcquireState(context.Context) (statebackend.StateGuard, error) {
	if m.failLock {
		return nil, errors.New("shared lock unavailable")
	}
	m.lockMu.Lock()
	return &memoryStateGuard{m}, nil
}

type memoryStateGuard struct{ *coordinatedMemoryBackend }

func (g *memoryStateGuard) Release() { g.guardReleases++; g.lockMu.Unlock() }
func (g *memoryStateGuard) LoadVersioned(ctx context.Context) ([]byte, bool, uint64, error) {
	g.guardedLoads++
	return g.coordinatedMemoryBackend.LoadVersioned(ctx)
}
func (g *memoryStateGuard) SaveVersioned(ctx context.Context, raw []byte) (uint64, error) {
	g.guardedSaves++
	return g.coordinatedMemoryBackend.SaveVersioned(ctx, raw)
}

func TestCoordinatedBackendPreventsStaleSnapshotOverwrite(t *testing.T) {
	backend := &coordinatedMemoryBackend{}
	a, _, err := OpenWithBackend(backend, "", "admin", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := OpenWithBackend(backend, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateUser(context.Background(), "alice", "Alice", "user", "0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.CreateUser(context.Background(), "bob", "Bob", "user", "0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	users := mustListUsers(t, a)
	if len(users) != 3 {
		t.Fatalf("expected admin + alice + bob after cross-node writes, got %#v", users)
	}
}

func TestCoordinatedBackendSharesSessionRevocationAcrossNodes(t *testing.T) {
	backend := &coordinatedMemoryBackend{}
	a, _, err := OpenWithBackend(backend, "", "admin", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := OpenWithBackend(backend, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	admin := mustListUsers(t, a)[0]
	raw, session, err := a.CreateSession(context.Background(), admin.ID, "node-a", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, got, ok, readErr182 := b.ResolveSession(context.Background(), raw); readErr182 != nil || (!ok || got.ID != session.ID) {
		t.Fatalf("node-b did not observe session: ok=%v session=%#v", ok, got)
	}
	if revoked, err := a.RevokeSession(context.Background(), session.ID); err != nil || !revoked {
		t.Fatal("revoke failed")
	}
	if _, _, ok, readErr188 := b.ResolveSession(context.Background(), raw); readErr188 != nil || (ok) {
		t.Fatal("node-b still accepted session revoked on node-a")
	}
}

func TestCoordinatedBackendFirstWritePreservesSetupFoundation(t *testing.T) {
	backend := &coordinatedMemoryBackend{}
	s, _, err := OpenWithBackend(backend, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	// This mirrors Core startup before interactive setup. Before RC6.2.5 the
	// forced shared-state refresh inside this first write replaced the in-memory
	// organization foundation with a bare empty state.
	if err := s.InitializeOrganizationBundles(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	admin, err := s.CompleteInitialSetup(context.Background(), "admin", "Administrator", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	raw, created, err := s.CreateSession(context.Background(), admin.ID, "browser", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	user, resolved, ok, readErr213 := s.ResolveSession(context.Background(), raw)
	if readErr213 != nil {
		t.Fatal(readErr213)
	}
	if !ok {
		t.Fatal("session created immediately after interactive setup could not be resolved")
	}
	if resolved.ID != created.ID {
		t.Fatalf("resolved session=%q want=%q", resolved.ID, created.ID)
	}
	if resolved.OrganizationID != DefaultOrganizationID || user.OrganizationID != DefaultOrganizationID {
		t.Fatalf("default organization was lost: session=%#v user=%#v", resolved, user)
	}
	found := false
	for _, org := range mustListOrganizationsRead(t, s) {
		if org.ID == DefaultOrganizationID && org.Enabled {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("default organization was not persisted by the first shared-state write")
	}
}

func TestSharedStateRecoversAtUnchangedRevision(t *testing.T) {
	backend := &coordinatedMemoryBackend{}
	s, _, err := OpenWithBackend(backend, "", "admin", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	revision := backend.rev
	backend.failRead = true
	if users, readErr := s.ListUsers(context.Background()); readErr == nil || len(users) != 0 {
		t.Fatal("unavailable state was trusted")
	}
	if required, readErr := s.SetupRequired(context.Background()); required || readErr == nil {
		t.Fatal("outage authorized initial setup")
	}
	if _, _, err := s.Setting(context.Background(), SettingScopeSystem, "", "system-maintenance", "window"); err == nil {
		t.Fatal("missing authority was treated as absent setting")
	}
	called := false
	if deleted, err := s.DeleteUnreferencedFileBlob(context.Background(), "live", func() (bool, error) { called = true; return true, nil }); err == nil || deleted || called {
		t.Fatal("database failure authorized blob deletion")
	}
	backend.failRead = false
	if len(mustListUsers(t, s)) != 1 || backend.rev != revision {
		t.Fatal("unchanged revision was not reloaded")
	}
}

func TestSharedLockFailureDoesNotBlockOrPersist(t *testing.T) {
	backend := &coordinatedMemoryBackend{}
	s, _, err := OpenWithBackend(backend, "", "admin", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	revision := backend.rev
	backend.failLock = true
	if _, err = s.CreateUser(context.Background(), "alice", "Alice", "user", "0123456789abcdef"); err == nil {
		t.Fatal("write succeeded without lock")
	}
	if backend.rev != revision {
		t.Fatal("write persisted without lock")
	}
	if _, err := s.DeleteUnreferencedFileBlob(context.Background(), "orphan", func() (bool, error) { t.Fatal("delete without lock"); return true, nil }); err == nil {
		t.Fatal("missing lock error")
	}
	backend.failLock = false
	if _, err = s.CreateUser(context.Background(), "alice", "Alice", "user", "0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	if len(mustListUsers(t, s)) != 2 {
		t.Fatal("store did not recover")
	}
}

func TestPasswordChangeAndRevocationAreAtomic(t *testing.T) {
	backend := &memoryBackend{}
	s, _, err := OpenWithBackend(backend, "", "admin", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	user := mustListUsers(t, s)[0]
	token, _, err := s.CreateSession(context.Background(), user.ID, "test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	backend.failSave = true
	if err = s.SetPassword(context.Background(), user.ID, "fedcba9876543210"); err == nil {
		t.Fatal("expected failure")
	}
	if _, _, ok, readErr303 := s.ResolveSession(context.Background(), token); readErr303 != nil || (!ok) {
		t.Fatal("session changed despite failed password commit")
	}
	if _, ok, readErr306 := s.Authenticate(context.Background(), "admin", "0123456789abcdef"); readErr306 != nil || (!ok) {
		t.Fatal("old password not preserved")
	}
	backend.failSave = false
	if err = s.SetPassword(context.Background(), user.ID, "fedcba9876543210"); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, readErr313 := s.ResolveSession(context.Background(), token); readErr313 != nil || (ok) {
		t.Fatal("old session survived password commit")
	}
	if _, ok, readErr316 := s.Authenticate(context.Background(), "admin", "fedcba9876543210"); readErr316 != nil || (!ok) {
		t.Fatal("new password not committed")
	}
}

func TestSharedMutationUsesGuardedLoadAndCommit(t *testing.T) {
	backend := &coordinatedMemoryBackend{}
	s, _, err := OpenWithBackend(backend, "", "admin", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	loads, saves, releases := backend.guardedLoads, backend.guardedSaves, backend.guardReleases
	if _, err := s.CreateUser(context.Background(), "guarded", "Guarded", "user", "0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	if backend.guardedLoads != loads+1 || backend.guardedSaves != saves+1 || backend.guardReleases != releases+1 {
		t.Fatalf("mutation did not load, save and release through guard: %d %d %d", backend.guardedLoads, backend.guardedSaves, backend.guardReleases)
	}
}

func TestSharedGuardReleasedOnReloadFailure(t *testing.T) {
	backend := &coordinatedMemoryBackend{}
	s, _, err := OpenWithBackend(backend, "", "admin", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	rev, releases := backend.rev, backend.guardReleases
	backend.failRead = true
	if _, err = s.CreateUser(context.Background(), "blocked", "Blocked", "user", "0123456789abcdef"); err == nil {
		t.Fatal("write succeeded without snapshot authority")
	}
	if backend.rev != rev || backend.guardReleases != releases+1 {
		t.Fatal("guard not released or durable state changed after reload failure")
	}
	backend.failRead = false
	if _, err = s.CreateUser(context.Background(), "recovered", "Recovered", "user", "0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
}

func TestLocalWriteAcquireHonorsCancelledContext(t *testing.T) {
	var m coordinatedMutex
	if err := m.AcquireWrite(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer m.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := m.AcquireWrite(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected bounded acquisition, got %v", err)
	}
}

func TestReadAcquireHonorsDeadlineAndReleasesOnFailure(t *testing.T) {
	var m coordinatedMutex
	if err := m.AcquireWrite(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	if err := m.AcquireRead(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected bounded read, got %v", err)
	}
	m.Unlock()
	if err := m.AcquireRead(context.Background()); err != nil {
		t.Fatal(err)
	}
	m.RUnlock()
	b := &coordinatedMemoryBackend{}
	s, _, err := OpenWithBackend(b, "", "admin", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	b.failRead = true
	if _, err := s.ExportSnapshot(context.Background()); err == nil {
		t.Fatal("snapshot read failure swallowed")
	}
	if _, _, err := s.IdempotencyReplay(context.Background(), MutationMeta{}); err == nil {
		t.Fatal("idempotency authority failure swallowed")
	}
	b.failRead = false
	if _, err := s.ExportSnapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
}
func TestLegacyMutatorsReturnLockFailures(t *testing.T) {
	b := &coordinatedMemoryBackend{}
	s, _, err := OpenWithBackend(b, "", "admin", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	b.failLock = true
	if _, err := s.RevokeSession(context.Background(), "session"); err == nil {
		t.Fatal("session revoke swallowed lock error")
	}
	if _, err := s.RevokeAPIToken(context.Background(), "token"); err == nil {
		t.Fatal("token revoke swallowed lock error")
	}
	if _, err := s.CleanupExpiredFiles(context.Background(), time.Now()); err == nil {
		t.Fatal("cleanup swallowed lock error")
	}
	if err := s.ReleaseFileReservation(context.Background(), "reservation"); err == nil {
		t.Fatal("reservation release swallowed lock error")
	}
	if err := s.RevokeFileDelegation(context.Background(), "delegation"); err == nil {
		t.Fatal("delegation revoke swallowed lock error")
	}
	b.failLock = false
	if _, err := s.RevokeSession(context.Background(), "session"); err != nil {
		t.Fatal(err)
	}
}
