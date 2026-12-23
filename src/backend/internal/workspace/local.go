package workspace

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	localDirName          = "workspace-sessions"
	localSessionFile      = "session.json"
	localProvidersDirName = "providers"
	localMutationLimit    = 512
)

// LocalStore is the dedicated single-node persistence implementation for
// workspace sessions. Recovery payloads are stored independently from Nelvi's
// monolithic local state file so frequent recovery writes never rewrite the
// complete Nelvi domain snapshot.
//
// Provider payloads are immutable revision files. session.json contains only
// small metadata plus provider heads. A provider write becomes visible only
// after the atomic session metadata commit points its head to that revision.
// This keeps a crashed/incomplete recovery batch from becoming visible later.
type LocalStore struct {
	root string
	mu   sync.Mutex
}

type localSessionRecord struct {
	Session             Session           `json:"session"`
	LastLeaseGeneration uint64            `json:"lastLeaseGeneration"`
	ProviderHeads       map[string]uint64 `json:"providerHeads,omitempty"`
	Mutations           map[string]uint64 `json:"mutations,omitempty"`
	MutationHashes      map[string]string `json:"mutationHashes,omitempty"`
}

func OpenLocal(dataDir string) (*LocalStore, error) {
	dataDir = strings.TrimSpace(dataDir)
	if dataDir == "" {
		return nil, errors.New("workspace local store: data directory is required")
	}
	root := filepath.Join(dataDir, localDirName)
	if err := recoverInterruptedLocalRestore(dataDir, root); err != nil {
		return nil, fmt.Errorf("workspace local restore recovery: %w", err)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("workspace local store: %w", err)
	}
	return &LocalStore{root: root}, nil
}

func (s *LocalStore) Create(ctx context.Context, input CreateInput) (Session, error) {
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	userID := strings.TrimSpace(input.UserID)
	if userID == "" {
		return Session{}, fmt.Errorf("workspace create: userId is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()
	for attempts := 0; attempts < 8; attempts++ {
		id, err := newWorkspaceID()
		if err != nil {
			return Session{}, err
		}
		path, err := s.sessionDir(id)
		if err != nil {
			return Session{}, err
		}
		if _, err := os.Stat(path); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return Session{}, err
		}
		if err := os.MkdirAll(filepath.Join(path, localProvidersDirName), 0o700); err != nil {
			return Session{}, err
		}
		record := localSessionRecord{
			Session: Session{
				ID:             id,
				UserID:         userID,
				OrganizationID: strings.TrimSpace(input.OrganizationID),
				AccessScope:    input.AccessScope,
				Status:         StatusSuspended,
				CreatedAt:      now,
				UpdatedAt:      now,
			},
			ProviderHeads:  map[string]uint64{},
			Mutations:      map[string]uint64{},
			MutationHashes: map[string]string{},
		}
		if err := s.saveRecord(record); err != nil {
			_ = os.RemoveAll(path)
			return Session{}, err
		}
		return cloneSession(record.Session), nil
	}
	return Session{}, errors.New("workspace create: could not allocate unique id")
}

func (s *LocalStore) GetSession(ctx context.Context, id string) (Session, error) {
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.loadRecord(id)
	if err != nil {
		return Session{}, err
	}
	return cloneSession(record.Session), nil
}

func (s *LocalStore) Get(ctx context.Context, id string) (Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.loadRecord(id)
	if err != nil {
		return Snapshot{}, err
	}
	providers := make([]RecoveryProviderState, 0, len(record.ProviderHeads))
	ids := make([]string, 0, len(record.ProviderHeads))
	for providerID := range record.ProviderHeads {
		ids = append(ids, providerID)
	}
	sort.Strings(ids)
	for _, providerID := range ids {
		state, err := s.loadProvider(id, providerID, record.ProviderHeads[providerID])
		if err != nil {
			return Snapshot{}, err
		}
		providers = append(providers, state)
	}
	return Snapshot{Session: cloneSession(record.Session), Providers: providers}, nil
}

func (s *LocalStore) ListRecoverable(ctx context.Context, userID, organizationID string) ([]Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	userID = strings.TrimSpace(userID)
	organizationID = strings.TrimSpace(organizationID)
	if userID == "" {
		return []Session{}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil, err
	}
	out := make([]Session, 0)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		record, err := s.loadRecord(entry.Name())
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if record.Session.UserID != userID || record.Session.OrganizationID != organizationID || record.Session.Status == StatusEnded {
			continue
		}
		out = append(out, cloneSession(record.Session))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

// Cleanup releases expired leases and prunes unowned recovery state older than
// retention. A live lease is never purged even if metadata looks stale.
// Keep the original last-activity timestamp when an expired lease is suspended:
// maintenance itself must not extend a recovery point's retention period.
func (s *LocalStore) Cleanup(ctx context.Context, now time.Time, retention time.Duration) (CleanupResult, error) {
	if err := ctx.Err(); err != nil {
		return CleanupResult{}, err
	}
	if retention <= 0 {
		return CleanupResult{}, fmt.Errorf("workspace cleanup: retention must be positive")
	}
	now = normalizedNow(now)
	cutoff := now.Add(-retention)
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return CleanupResult{}, err
	}
	var result CleanupResult
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if !entry.IsDir() {
			continue
		}
		record, err := s.loadRecord(entry.Name())
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return result, err
		}
		if record.Session.HasActiveLeaseAt(now) {
			continue
		}
		if !record.Session.UpdatedAt.After(cutoff) {
			dir, err := s.sessionDir(record.Session.ID)
			if err != nil {
				return result, err
			}
			if err := os.RemoveAll(dir); err != nil {
				return result, err
			}
			result.Removed++
			continue
		}
		if record.Session.Status == StatusActive {
			record.Session.Status = StatusSuspended
			record.Session.Lease = nil // generation is retained in LastLeaseGeneration
			if err := s.saveRecord(record); err != nil {
				return result, err
			}
			result.Suspended++
		}
	}
	return result, nil
}

func (s *LocalStore) AcquireLease(ctx context.Context, input AcquireLeaseInput) (Session, error) {
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	if strings.TrimSpace(input.ClientInstanceID) == "" || strings.TrimSpace(input.UserID) == "" || strings.TrimSpace(input.ConnectionID) == "" || input.TTL <= 0 {
		return Session{}, fmt.Errorf("workspace acquire lease: invalid input")
	}
	now := normalizedNow(input.Now)
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.loadRecord(input.SessionID)
	if err != nil {
		return Session{}, err
	}
	if record.Session.Status == StatusEnded {
		return Session{}, ErrEnded
	}
	if record.Session.UserID != strings.TrimSpace(input.UserID) || record.Session.AccessScope != input.AccessScope {
		return Session{}, ErrNotFound
	}
	if record.Session.Lease != nil && record.Session.Lease.ValidAt(now) {
		// A live lease is never reacquired, even by a client presenting the same
		// clientInstanceId. Reconnect/reattach must prove possession of the
		// current fencing generation through ReattachLease. This prevents a cloned
		// browser sessionStorage value from impersonating the current owner.
		return Session{}, ErrLeaseHeld
	}
	if record.Session.Lease != nil && record.Session.Lease.Generation > record.LastLeaseGeneration {
		record.LastLeaseGeneration = record.Session.Lease.Generation
	}
	if record.LastLeaseGeneration >= MaxLeaseGeneration {
		return Session{}, ErrLeaseGenerationExhausted
	}
	record.LastLeaseGeneration++
	record.Session.LastLeaseGeneration = record.LastLeaseGeneration
	record.Session.Lease = &Lease{
		ClientInstanceID: strings.TrimSpace(input.ClientInstanceID),
		ConnectionID:     strings.TrimSpace(input.ConnectionID),
		Generation:       record.LastLeaseGeneration,
		ExpiresAt:        now.Add(input.TTL),
	}
	record.Session.Status = StatusActive
	record.Session.UpdatedAt = now
	if err := s.saveRecord(record); err != nil {
		return Session{}, err
	}
	return cloneSession(record.Session), nil
}

// TakeoverLease serializes ownership change with recovery writes using the
// same store mutex. Existing owner's fencing generation becomes invalid.
func (s *LocalStore) TakeoverLease(ctx context.Context, input TakeoverLeaseInput) (Session, error) {
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	if strings.TrimSpace(input.UserID) == "" || strings.TrimSpace(input.ClientInstanceID) == "" || strings.TrimSpace(input.ConnectionID) == "" || input.TTL <= 0 {
		return Session{}, ErrNotFound
	}
	now := normalizedNow(input.Now)
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.loadRecord(input.SessionID)
	if err != nil {
		return Session{}, err
	}
	if record.Session.UserID != strings.TrimSpace(input.UserID) || record.Session.OrganizationID != strings.TrimSpace(input.OrganizationID) || record.Session.AccessScope != input.AccessScope || record.Session.Status == StatusEnded {
		return Session{}, ErrNotFound
	}
	if record.Session.Lease != nil && record.Session.Lease.Generation > record.LastLeaseGeneration {
		record.LastLeaseGeneration = record.Session.Lease.Generation
	}
	if input.RecoveryRetention > 0 && !record.Session.HasActiveLeaseAt(now) && !record.Session.UpdatedAt.After(now.Add(-input.RecoveryRetention)) {
		return Session{}, ErrNotFound
	}
	if record.LastLeaseGeneration >= MaxLeaseGeneration {
		return Session{}, ErrLeaseGenerationExhausted
	}
	record.LastLeaseGeneration++
	record.Session.LastLeaseGeneration = record.LastLeaseGeneration
	record.Session.Lease = &Lease{ClientInstanceID: strings.TrimSpace(input.ClientInstanceID), ConnectionID: strings.TrimSpace(input.ConnectionID), Generation: record.LastLeaseGeneration, ExpiresAt: now.Add(input.TTL)}
	record.Session.Status = StatusActive
	record.Session.UpdatedAt = now
	if err := s.saveRecord(record); err != nil {
		return Session{}, err
	}
	return cloneSession(record.Session), nil
}

// EndOwnedSessions is invoked only after the owner explicitly chooses to
// discard all previous workspaces in the current organization. Ended state
// fences active clients immediately while normal cleanup prunes the files.
func (s *LocalStore) EndOwnedSessions(ctx context.Context, input EndOwnedInput) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if strings.TrimSpace(input.UserID) == "" {
		return 0, ErrNotFound
	}
	now := normalizedNow(input.Now)
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return 0, err
	}
	ended := 0
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return ended, err
		}
		if !entry.IsDir() {
			continue
		}
		record, err := s.loadRecord(entry.Name())
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return ended, err
		}
		if record.Session.UserID != strings.TrimSpace(input.UserID) || record.Session.OrganizationID != strings.TrimSpace(input.OrganizationID) || record.Session.AccessScope != input.AccessScope || record.Session.Status == StatusEnded {
			continue
		}
		record.Session.Status = StatusEnded
		record.Session.Lease = nil
		record.Session.EndedAt = &now
		record.Session.UpdatedAt = now
		if err := s.saveRecord(record); err != nil {
			return ended, err
		}
		ended++
	}
	return ended, nil
}

func (s *LocalStore) ReattachLease(ctx context.Context, input ReattachLeaseInput) (Session, error) {
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	if strings.TrimSpace(input.ClientInstanceID) == "" || strings.TrimSpace(input.ConnectionID) == "" || input.Generation == 0 || input.TTL <= 0 {
		return Session{}, fmt.Errorf("workspace reattach lease: invalid input")
	}
	now := normalizedNow(input.Now)
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.loadRecord(input.SessionID)
	if err != nil {
		return Session{}, err
	}
	if record.Session.AccessScope != input.AccessScope {
		return Session{}, ErrNotFound
	}
	if record.Session.Status == StatusEnded {
		return Session{}, ErrEnded
	}
	// Reattach is the only operation allowed to rotate ConnectionID while
	// retaining the same fencing generation. Once committed, every operation
	// from the previous WebSocket connection is fenced immediately.
	if !leaseIdentityMatches(record.Session.Lease, input.ClientInstanceID, input.Generation) || !record.Session.Lease.ValidAt(now) {
		return Session{}, ErrLeaseLost
	}
	lease := *record.Session.Lease
	lease.ConnectionID = strings.TrimSpace(input.ConnectionID)
	lease.ExpiresAt = now.Add(input.TTL)
	record.Session.Lease = &lease
	record.Session.Status = StatusActive
	record.Session.UpdatedAt = now
	if err := s.saveRecord(record); err != nil {
		return Session{}, err
	}
	return cloneSession(record.Session), nil
}

func (s *LocalStore) RenewLease(ctx context.Context, input RenewLeaseInput) (Session, error) {
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	if strings.TrimSpace(input.ClientInstanceID) == "" || strings.TrimSpace(input.ConnectionID) == "" || input.Generation == 0 || input.TTL <= 0 {
		return Session{}, fmt.Errorf("workspace renew lease: invalid input")
	}
	now := normalizedNow(input.Now)
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.loadRecord(input.SessionID)
	if err != nil {
		return Session{}, err
	}
	if record.Session.AccessScope != input.AccessScope {
		return Session{}, ErrNotFound
	}
	if record.Session.Status == StatusEnded {
		return Session{}, ErrEnded
	}
	if !leaseConnectionMatches(record.Session.Lease, input.ClientInstanceID, input.ConnectionID, input.Generation) || !record.Session.Lease.ValidAt(now) {
		return Session{}, ErrLeaseLost
	}
	lease := *record.Session.Lease
	lease.ExpiresAt = now.Add(input.TTL)
	record.Session.Lease = &lease
	record.Session.Status = StatusActive
	record.Session.UpdatedAt = now
	if err := s.saveRecord(record); err != nil {
		return Session{}, err
	}
	return cloneSession(record.Session), nil
}

func (s *LocalStore) ReleaseLease(ctx context.Context, input ReleaseLeaseInput) (Session, error) {
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	now := normalizedNow(input.Now)
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.loadRecord(input.SessionID)
	if err != nil {
		return Session{}, err
	}
	if record.Session.Status == StatusEnded {
		return Session{}, ErrEnded
	}
	if !leaseConnectionMatches(record.Session.Lease, input.ClientInstanceID, input.ConnectionID, input.Generation) {
		return Session{}, ErrLeaseLost
	}
	record.Session.Lease = nil
	record.Session.Status = StatusSuspended
	record.Session.UpdatedAt = now
	if err := s.saveRecord(record); err != nil {
		return Session{}, err
	}
	return cloneSession(record.Session), nil
}

func (s *LocalStore) ApplyRecovery(ctx context.Context, input ApplyInput) (ApplyResult, error) {
	if err := ctx.Err(); err != nil {
		return ApplyResult{}, err
	}
	if err := ValidateApplyInput(input); err != nil {
		return ApplyResult{}, err
	}
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.loadRecord(input.SessionID)
	if err != nil {
		return ApplyResult{}, err
	}
	if record.Session.Status == StatusEnded {
		return ApplyResult{}, ErrEnded
	}
	if !leaseConnectionMatches(record.Session.Lease, input.ClientInstanceID, input.ConnectionID, input.LeaseGeneration) || !record.Session.Lease.ValidAt(now) {
		return ApplyResult{}, ErrLeaseLost
	}
	digest := MutationDigest(input)
	if revision, ok := record.Mutations[input.MutationID]; ok {
		if existing := record.MutationHashes[input.MutationID]; existing != "" && existing != digest {
			return ApplyResult{}, ErrMutationConflict
		}
		return ApplyResult{Revision: revision, Replayed: true}, nil
	}
	if record.Session.Revision != input.ExpectedRevision {
		return ApplyResult{}, ErrRevisionConflict
	}
	if record.Session.Revision >= MaxRevision {
		return ApplyResult{}, ErrRevisionExhausted
	}
	nextRevision := record.Session.Revision + 1
	for _, provider := range input.Providers {
		state := RecoveryProviderState{
			ProviderID:    strings.TrimSpace(provider.ProviderID),
			ProviderKind:  strings.TrimSpace(provider.ProviderKind),
			SchemaVersion: provider.SchemaVersion,
			Revision:      nextRevision,
			Payload:       append(json.RawMessage(nil), provider.Payload...),
			UpdatedAt:     now,
		}
		if err := s.saveProvider(input.SessionID, state); err != nil {
			return ApplyResult{}, err
		}
	}
	if record.ProviderHeads == nil {
		record.ProviderHeads = map[string]uint64{}
	}
	for _, provider := range input.Providers {
		record.ProviderHeads[strings.TrimSpace(provider.ProviderID)] = nextRevision
	}
	if record.Mutations == nil {
		record.Mutations = map[string]uint64{}
	}
	if record.MutationHashes == nil {
		record.MutationHashes = map[string]string{}
	}
	record.Mutations[input.MutationID] = nextRevision
	record.MutationHashes[input.MutationID] = digest
	pruneMutationMaps(record.Mutations, record.MutationHashes)
	record.Session.Revision = nextRevision
	record.Session.UpdatedAt = now
	if err := s.saveRecord(record); err != nil {
		return ApplyResult{}, err
	}
	for _, provider := range input.Providers {
		s.gcProviderVersions(input.SessionID, strings.TrimSpace(provider.ProviderID), nextRevision)
	}
	return ApplyResult{Revision: nextRevision}, nil
}

func (s *LocalStore) Checkpoint(ctx context.Context, input CheckpointInput) (Checkpoint, error) {
	if err := ctx.Err(); err != nil {
		return Checkpoint{}, err
	}
	now := normalizedNow(input.Now)
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.loadRecord(input.SessionID)
	if err != nil {
		return Checkpoint{}, err
	}
	if record.Session.Status == StatusEnded {
		return Checkpoint{}, ErrEnded
	}
	if !leaseConnectionMatches(record.Session.Lease, input.ClientInstanceID, input.ConnectionID, input.LeaseGeneration) || !record.Session.Lease.ValidAt(now) {
		return Checkpoint{}, ErrLeaseLost
	}
	if record.Session.Revision != input.ExpectedRevision {
		return Checkpoint{}, ErrRevisionConflict
	}
	if record.Session.CheckpointRevision != record.Session.Revision {
		record.Session.CheckpointRevision = record.Session.Revision
		record.Session.UpdatedAt = now
		if err := s.saveRecord(record); err != nil {
			return Checkpoint{}, err
		}
	}
	return Checkpoint{SessionID: record.Session.ID, Revision: record.Session.Revision, CheckpointRevision: record.Session.CheckpointRevision, CreatedAt: now}, nil
}

func (s *LocalStore) End(ctx context.Context, sessionID, clientInstanceID, connectionID string, generation uint64, now time.Time) (Session, error) {
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	now = normalizedNow(now)
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.loadRecord(sessionID)
	if err != nil {
		return Session{}, err
	}
	if record.Session.Status == StatusEnded {
		return cloneSession(record.Session), nil
	}
	if !leaseConnectionMatches(record.Session.Lease, clientInstanceID, connectionID, generation) || !record.Session.Lease.ValidAt(now) {
		return Session{}, ErrLeaseLost
	}
	record.Session.Lease = nil
	record.Session.Status = StatusEnded
	record.Session.UpdatedAt = now
	record.Session.EndedAt = &now
	if err := s.saveRecord(record); err != nil {
		return Session{}, err
	}
	return cloneSession(record.Session), nil
}

func (s *LocalStore) Health(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Stat(s.root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("workspace local store root is not a directory")
	}
	return nil
}

func (s *LocalStore) loadRecord(id string) (localSessionRecord, error) {
	dir, err := s.sessionDir(id)
	if err != nil {
		return localSessionRecord{}, ErrNotFound
	}
	raw, err := os.ReadFile(filepath.Join(dir, localSessionFile))
	if errors.Is(err, os.ErrNotExist) {
		return localSessionRecord{}, ErrNotFound
	}
	if err != nil {
		return localSessionRecord{}, err
	}
	var record localSessionRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return localSessionRecord{}, fmt.Errorf("workspace %s metadata: %w", id, err)
	}
	record.Session.LastLeaseGeneration = record.LastLeaseGeneration
	if record.ProviderHeads == nil {
		record.ProviderHeads = map[string]uint64{}
	}
	if record.Mutations == nil {
		record.Mutations = map[string]uint64{}
	}
	if record.MutationHashes == nil {
		record.MutationHashes = map[string]string{}
	}
	return record, nil
}

func (s *LocalStore) saveRecord(record localSessionRecord) error {
	dir, err := s.sessionDir(record.Session.ID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(dir, localProvidersDirName), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(dir, localSessionFile), raw, 0o600)
}

func (s *LocalStore) saveProvider(sessionID string, state RecoveryProviderState) error {
	dir, err := s.providerDir(sessionID, state.ProviderID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(dir, strconv.FormatUint(state.Revision, 10)+".json"), raw, 0o600)
}

func (s *LocalStore) loadProvider(sessionID, providerID string, revision uint64) (RecoveryProviderState, error) {
	dir, err := s.providerDir(sessionID, providerID)
	if err != nil {
		return RecoveryProviderState{}, err
	}
	raw, err := os.ReadFile(filepath.Join(dir, strconv.FormatUint(revision, 10)+".json"))
	if err != nil {
		return RecoveryProviderState{}, fmt.Errorf("workspace provider %s revision %d: %w", providerID, revision, err)
	}
	var state RecoveryProviderState
	if err := json.Unmarshal(raw, &state); err != nil {
		return RecoveryProviderState{}, fmt.Errorf("workspace provider %s revision %d: %w", providerID, revision, err)
	}
	if state.ProviderID != providerID || state.Revision != revision {
		return RecoveryProviderState{}, fmt.Errorf("workspace provider %s revision %d metadata mismatch", providerID, revision)
	}
	return state, nil
}

func (s *LocalStore) gcProviderVersions(sessionID, providerID string, keep uint64) {
	dir, err := s.providerDir(sessionID, providerID)
	if err != nil {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	keepName := strconv.FormatUint(keep, 10) + ".json"
	for _, entry := range entries {
		if entry.IsDir() || entry.Name() == keepName || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		_ = os.Remove(filepath.Join(dir, entry.Name()))
	}
}

func (s *LocalStore) sessionDir(id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\\`) {
		return "", fmt.Errorf("invalid workspace session id")
	}
	return filepath.Join(s.root, id), nil
}

func (s *LocalStore) providerDir(sessionID, providerID string) (string, error) {
	sessionDir, err := s.sessionDir(sessionID)
	if err != nil {
		return "", err
	}
	providerID = strings.TrimSpace(providerID)
	if providerID == "" {
		return "", fmt.Errorf("invalid workspace provider id")
	}
	encoded := base64.RawURLEncoding.EncodeToString([]byte(providerID))
	return filepath.Join(sessionDir, localProvidersDirName, encoded), nil
}

func newWorkspaceID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "workspace-" + hex.EncodeToString(buf), nil
}

func atomicWriteFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".nelvi-workspace-*")
	if err != nil {
		return err
	}
	tmp := file.Name()
	remove := true
	defer func() {
		_ = file.Close()
		if remove {
			_ = os.Remove(tmp)
		}
	}()
	if err := file.Chmod(mode); err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := atomicReplace(tmp, path); err != nil {
		return err
	}
	remove = false
	if dirHandle, err := os.Open(dir); err == nil {
		_ = dirHandle.Sync()
		_ = dirHandle.Close()
	}
	return nil
}

func cloneSession(value Session) Session {
	out := value
	if value.Lease != nil {
		lease := *value.Lease
		out.Lease = &lease
	}
	if value.EndedAt != nil {
		ended := *value.EndedAt
		out.EndedAt = &ended
	}
	return out
}

func leaseIdentityMatches(lease *Lease, clientInstanceID string, generation uint64) bool {
	return lease != nil && strings.TrimSpace(clientInstanceID) != "" && generation > 0 && lease.ClientInstanceID == strings.TrimSpace(clientInstanceID) && lease.Generation == generation
}

func leaseConnectionMatches(lease *Lease, clientInstanceID, connectionID string, generation uint64) bool {
	return leaseIdentityMatches(lease, clientInstanceID, generation) && strings.TrimSpace(connectionID) != "" && lease.ConnectionID == strings.TrimSpace(connectionID)
}

func normalizedNow(now time.Time) time.Time {
	if now.IsZero() {
		return time.Now().UTC()
	}
	return now.UTC()
}

func pruneMutationMaps(mutations map[string]uint64, hashes map[string]string) {
	if len(mutations) <= localMutationLimit {
		return
	}
	type item struct {
		id       string
		revision uint64
	}
	items := make([]item, 0, len(mutations))
	for id, revision := range mutations {
		items = append(items, item{id: id, revision: revision})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].revision == items[j].revision {
			return items[i].id < items[j].id
		}
		return items[i].revision < items[j].revision
	})
	for len(items) > localMutationLimit {
		id := items[0].id
		delete(mutations, id)
		delete(hashes, id)
		items = items[1:]
	}
}

func (s *LocalStore) UpdateExecution(ctx context.Context, in ExecutionInput) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.loadRecord(in.SessionID)
	if err != nil {
		return err
	}
	execution, err := AdvanceExecution(record.Session, in, time.Now().UTC())
	if err != nil {
		return err
	}
	record.Session.Execution = execution
	return s.saveRecord(record)
}

func (s *LocalStore) ListExecutionSessions(ctx context.Context) ([]Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil, err
	}
	out := []Session{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		record, err := s.loadRecord(entry.Name())
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if record.Session.Status != StatusEnded && (record.Session.Execution != nil || record.Session.Status == StatusActive) {
			out = append(out, cloneSession(record.Session))
		}
	}
	return out, nil
}
