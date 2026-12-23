package postgresstate

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"nelvi/internal/pgclient"
	"nelvi/internal/statebackend"
	"nelvi/internal/workspace"
)

const (
	workspaceMutationRetention  = 512
	workspaceMutationPruneEvery = 64
)

var _ workspace.Store = (*Backend)(nil)

func (b *Backend) Create(ctx context.Context, input workspace.CreateInput) (workspace.Session, error) {
	userID := strings.TrimSpace(input.UserID)
	if userID == "" {
		return workspace.Session{}, errors.New("workspace create: userId is required")
	}
	now := time.Now().UTC()
	for attempts := 0; attempts < 8; attempts++ {
		id, err := postgresWorkspaceID()
		if err != nil {
			return workspace.Session{}, err
		}
		err = b.pool.Tx(ctx, func(conn *pgclient.Conn) error {
			return conn.Exec(ctx, `INSERT INTO nelvi_workspace_sessions(id,user_id,organization_id,status,revision,checkpoint_revision,created_at,updated_at,access_scope) VALUES($1,$2,$3,$4,0,0,$5,$5,$6)`, id, userID, strings.TrimSpace(input.OrganizationID), string(workspace.StatusSuspended), now, input.AccessScope)
		})
		if err != nil {
			// ID collisions are extraordinarily unlikely; retry only when the row
			// already exists, otherwise preserve the original database error.
			if errors.Is(err, statebackend.ErrCommitUnknown) {
				return workspace.Session{}, err
			}
			if strings.Contains(strings.ToLower(err.Error()), "duplicate key") {
				continue
			}
			return workspace.Session{}, err
		}
		return workspace.Session{ID: id, UserID: userID, OrganizationID: strings.TrimSpace(input.OrganizationID), AccessScope: input.AccessScope, Status: workspace.StatusSuspended, CreatedAt: now, UpdatedAt: now}, nil
	}
	return workspace.Session{}, errors.New("workspace create: could not allocate unique id")
}

func (b *Backend) GetSession(ctx context.Context, id string) (workspace.Session, error) {
	var out workspace.Session
	err := b.pool.WithConn(ctx, func(conn *pgclient.Conn) error {
		session, _, err := loadWorkspaceSession(ctx, conn, id, false)
		if err != nil {
			return err
		}
		out = session
		return nil
	})
	return out, err
}

func (b *Backend) Get(ctx context.Context, id string) (workspace.Snapshot, error) {
	var snapshot workspace.Snapshot
	err := b.pool.Tx(ctx, func(conn *pgclient.Conn) error {
		if err := conn.Exec(ctx, "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY"); err != nil {
			return err
		}
		session, _, err := loadWorkspaceSession(ctx, conn, id, false)
		if err != nil {
			return err
		}
		snapshot.Session = session
		result, err := conn.Query(ctx, `SELECT provider_id,provider_kind,schema_version::text,revision::text,payload::text,updated_at::text FROM nelvi_workspace_recovery WHERE session_id=$1 ORDER BY provider_id`, id)
		if err != nil {
			return err
		}
		snapshot.Providers = make([]workspace.RecoveryProviderState, 0, result.Rows())
		for row := 0; row < result.Rows(); row++ {
			provider, err := scanProvider(result, row)
			if err != nil {
				return err
			}
			snapshot.Providers = append(snapshot.Providers, provider)
		}
		return nil
	})
	if errors.Is(err, statebackend.ErrCommitUnknown) {
		return workspace.Snapshot{}, fmt.Errorf("%w: %v", statebackend.ErrUnavailable, err)
	}
	return snapshot, err
}

func (b *Backend) ListRecoverable(ctx context.Context, userID, organizationID string) ([]workspace.Session, error) {
	userID = strings.TrimSpace(userID)
	organizationID = strings.TrimSpace(organizationID)
	if userID == "" {
		return []workspace.Session{}, nil
	}
	result, err := b.pool.Query(ctx, workspaceSessionSelect+` WHERE user_id=$1 AND organization_id=$2 AND status<>$3 ORDER BY updated_at DESC,id`, userID, organizationID, string(workspace.StatusEnded))
	if err != nil {
		return nil, err
	}
	out := make([]workspace.Session, 0, result.Rows())
	for row := 0; row < result.Rows(); row++ {
		session, _, err := scanWorkspaceSession(result, row)
		if err != nil {
			return nil, err
		}
		out = append(out, session)
	}
	return out, nil
}

// Cleanup uses row-locking UPDATE/DELETE statements in one transaction. A
// concurrent renewal or takeover cannot be deleted after it commits: its row
// status and updated_at are rechecked by the database under the row lock.
func (b *Backend) Cleanup(ctx context.Context, now time.Time, retention time.Duration) (workspace.CleanupResult, error) {
	if retention <= 0 {
		return workspace.CleanupResult{}, errors.New("workspace cleanup: retention must be positive")
	}
	now = workspaceNow(now)
	var out workspace.CleanupResult
	err := b.pool.Tx(ctx, func(conn *pgclient.Conn) error {
		suspended, err := conn.Query(ctx, `UPDATE nelvi_workspace_sessions SET status=$2, lease_client_instance_id='', lease_connection_id='', lease_expires_at=NULL WHERE status=$3 AND (lease_expires_at IS NULL OR lease_expires_at<=$1) RETURNING id`, now, string(workspace.StatusSuspended), string(workspace.StatusActive))
		if err != nil {
			return err
		}
		out.Suspended = suspended.Rows()
		removed, err := conn.Query(ctx, `DELETE FROM nelvi_workspace_sessions WHERE status<>$2 AND updated_at<=$1 RETURNING id`, now.Add(-retention), string(workspace.StatusActive))
		if err != nil {
			return err
		}
		out.Removed = removed.Rows()
		return nil
	})
	return out, err
}

func (b *Backend) AcquireLease(ctx context.Context, input workspace.AcquireLeaseInput) (workspace.Session, error) {
	clientID := strings.TrimSpace(input.ClientInstanceID)
	userID := strings.TrimSpace(input.UserID)
	if clientID == "" || userID == "" || strings.TrimSpace(input.ConnectionID) == "" || input.TTL <= 0 {
		return workspace.Session{}, errors.New("workspace acquire lease: invalid input")
	}
	now := workspaceNow(input.Now)
	var out workspace.Session
	err := b.pool.Tx(ctx, func(conn *pgclient.Conn) error {
		session, lastGeneration, err := loadWorkspaceSession(ctx, conn, input.SessionID, true)
		if err != nil {
			return err
		}
		if session.Status == workspace.StatusEnded {
			return workspace.ErrEnded
		}
		if session.UserID != userID || session.AccessScope != input.AccessScope {
			return workspace.ErrNotFound
		}
		if session.Lease != nil && session.Lease.ValidAt(now) {
			// Reattach must go through ReattachLease with the current generation.
			// clientInstanceId is identity metadata, not a secret bearer token.
			return workspace.ErrLeaseHeld
		}
		if lastGeneration >= workspace.MaxLeaseGeneration {
			return workspace.ErrLeaseGenerationExhausted
		}
		generation := lastGeneration + 1
		expires := now.Add(input.TTL)
		result, err := conn.Query(ctx, `UPDATE nelvi_workspace_sessions SET status=$2,lease_client_instance_id=$3,lease_connection_id=$4,lease_generation=$5,lease_expires_at=$6,updated_at=$7 WHERE id=$1 RETURNING `+workspaceSessionColumns,
			input.SessionID, string(workspace.StatusActive), clientID, strings.TrimSpace(input.ConnectionID), generation, expires, now)
		if err != nil {
			return err
		}
		out, _, err = scanWorkspaceSession(result, 0)
		return err
	})
	return out, err
}

// TakeoverLease locks the row and replaces the live owner in one transaction.
// All old recovery writes/checkpoints are fenced by generation + connection.
func (b *Backend) TakeoverLease(ctx context.Context, input workspace.TakeoverLeaseInput) (workspace.Session, error) {
	if strings.TrimSpace(input.UserID) == "" || strings.TrimSpace(input.ClientInstanceID) == "" || strings.TrimSpace(input.ConnectionID) == "" || input.TTL <= 0 {
		return workspace.Session{}, workspace.ErrNotFound
	}
	now := workspaceNow(input.Now)
	var out workspace.Session
	err := b.pool.Tx(ctx, func(conn *pgclient.Conn) error {
		session, lastGen, err := loadWorkspaceSession(ctx, conn, input.SessionID, true)
		if err != nil {
			return err
		}
		if session.Status == workspace.StatusEnded || session.UserID != strings.TrimSpace(input.UserID) || session.OrganizationID != strings.TrimSpace(input.OrganizationID) || session.AccessScope != input.AccessScope {
			return workspace.ErrNotFound
		}
		if input.RecoveryRetention > 0 && !session.HasActiveLeaseAt(now) && !session.UpdatedAt.After(now.Add(-input.RecoveryRetention)) {
			return workspace.ErrNotFound
		}
		if lastGen >= workspace.MaxLeaseGeneration {
			return workspace.ErrLeaseGenerationExhausted
		}
		result, err := conn.Query(ctx, `UPDATE nelvi_workspace_sessions SET status=$2,lease_client_instance_id=$3,lease_connection_id=$4,lease_generation=$5,lease_expires_at=$6,updated_at=$7 WHERE id=$1 RETURNING `+workspaceSessionColumns, input.SessionID, string(workspace.StatusActive), strings.TrimSpace(input.ClientInstanceID), strings.TrimSpace(input.ConnectionID), lastGen+1, now.Add(input.TTL), now)
		if err != nil {
			return err
		}
		out, _, err = scanWorkspaceSession(result, 0)
		return err
	})
	return out, err
}

// EndOwnedSessions closes every workspace of this account in the selected
// organization in one database transaction. Unrelated tenants are untouched.
func (b *Backend) EndOwnedSessions(ctx context.Context, input workspace.EndOwnedInput) (int, error) {
	if strings.TrimSpace(input.UserID) == "" {
		return 0, workspace.ErrNotFound
	}
	now := workspaceNow(input.Now)
	ended := 0
	err := b.pool.Tx(ctx, func(conn *pgclient.Conn) error {
		result, err := conn.Query(ctx, `UPDATE nelvi_workspace_sessions SET status=$3,lease_client_instance_id='',lease_connection_id='',lease_expires_at=NULL,ended_at=$4,updated_at=$4 WHERE user_id=$1 AND organization_id=$2 AND status<>$3 AND access_scope=$5 RETURNING id`, strings.TrimSpace(input.UserID), strings.TrimSpace(input.OrganizationID), string(workspace.StatusEnded), now, input.AccessScope)
		if err != nil {
			return err
		}
		ended = result.Rows()
		return nil
	})
	return ended, err
}

func (b *Backend) ReattachLease(ctx context.Context, input workspace.ReattachLeaseInput) (workspace.Session, error) {
	clientID := strings.TrimSpace(input.ClientInstanceID)
	connectionID := strings.TrimSpace(input.ConnectionID)
	if clientID == "" || connectionID == "" || input.Generation == 0 || input.TTL <= 0 {
		return workspace.Session{}, errors.New("workspace reattach lease: invalid input")
	}
	now := workspaceNow(input.Now)
	var out workspace.Session
	err := b.pool.Tx(ctx, func(conn *pgclient.Conn) error {
		session, _, err := loadWorkspaceSession(ctx, conn, input.SessionID, true)
		if err != nil {
			return err
		}
		if session.AccessScope != input.AccessScope {
			return workspace.ErrNotFound
		}
		if session.Status == workspace.StatusEnded {
			return workspace.ErrEnded
		}
		if !workspaceLeaseIdentityMatches(session.Lease, clientID, input.Generation) || !session.Lease.ValidAt(now) {
			return workspace.ErrLeaseLost
		}
		expires := now.Add(input.TTL)
		result, err := conn.Query(ctx, `UPDATE nelvi_workspace_sessions SET status=$2,lease_connection_id=$3,lease_expires_at=$4,updated_at=$5 WHERE id=$1 RETURNING `+workspaceSessionColumns,
			input.SessionID, string(workspace.StatusActive), connectionID, expires, now)
		if err != nil {
			return err
		}
		out, _, err = scanWorkspaceSession(result, 0)
		return err
	})
	return out, err
}

func (b *Backend) RenewLease(ctx context.Context, input workspace.RenewLeaseInput) (workspace.Session, error) {
	clientID := strings.TrimSpace(input.ClientInstanceID)
	connectionID := strings.TrimSpace(input.ConnectionID)
	if clientID == "" || connectionID == "" || input.Generation == 0 || input.TTL <= 0 {
		return workspace.Session{}, errors.New("workspace renew lease: invalid input")
	}
	now := workspaceNow(input.Now)
	var out workspace.Session
	err := b.pool.Tx(ctx, func(conn *pgclient.Conn) error {
		session, _, err := loadWorkspaceSession(ctx, conn, input.SessionID, true)
		if err != nil {
			return err
		}
		if session.AccessScope != input.AccessScope {
			return workspace.ErrNotFound
		}
		if session.Status == workspace.StatusEnded {
			return workspace.ErrEnded
		}
		if !workspaceLeaseConnectionMatches(session.Lease, clientID, connectionID, input.Generation) || !session.Lease.ValidAt(now) {
			return workspace.ErrLeaseLost
		}
		expires := now.Add(input.TTL)
		result, err := conn.Query(ctx, `UPDATE nelvi_workspace_sessions SET status=$2,lease_expires_at=$3,updated_at=$4 WHERE id=$1 RETURNING `+workspaceSessionColumns,
			input.SessionID, string(workspace.StatusActive), expires, now)
		if err != nil {
			return err
		}
		out, _, err = scanWorkspaceSession(result, 0)
		return err
	})
	return out, err
}

func (b *Backend) ReleaseLease(ctx context.Context, input workspace.ReleaseLeaseInput) (workspace.Session, error) {
	now := workspaceNow(input.Now)
	var out workspace.Session
	err := b.pool.Tx(ctx, func(conn *pgclient.Conn) error {
		session, _, err := loadWorkspaceSession(ctx, conn, input.SessionID, true)
		if err != nil {
			return err
		}
		if session.Status == workspace.StatusEnded {
			return workspace.ErrEnded
		}
		if !workspaceLeaseConnectionMatches(session.Lease, input.ClientInstanceID, input.ConnectionID, input.Generation) {
			return workspace.ErrLeaseLost
		}
		result, err := conn.Query(ctx, `UPDATE nelvi_workspace_sessions SET status=$2,lease_client_instance_id='',lease_connection_id='',lease_expires_at=NULL,updated_at=$3 WHERE id=$1 RETURNING `+workspaceSessionColumns,
			input.SessionID, string(workspace.StatusSuspended), now)
		if err != nil {
			return err
		}
		out, _, err = scanWorkspaceSession(result, 0)
		return err
	})
	return out, err
}

func (b *Backend) ApplyRecovery(ctx context.Context, input workspace.ApplyInput) (workspace.ApplyResult, error) {
	if err := workspace.ValidateApplyInput(input); err != nil {
		return workspace.ApplyResult{}, err
	}
	now := time.Now().UTC()
	var out workspace.ApplyResult
	err := b.pool.Tx(ctx, func(conn *pgclient.Conn) error {
		session, _, err := loadWorkspaceSession(ctx, conn, input.SessionID, true)
		if err != nil {
			return err
		}
		if session.Status == workspace.StatusEnded {
			return workspace.ErrEnded
		}
		if !workspaceLeaseConnectionMatches(session.Lease, input.ClientInstanceID, input.ConnectionID, input.LeaseGeneration) || !session.Lease.ValidAt(now) {
			return workspace.ErrLeaseLost
		}
		digest := workspace.MutationDigest(input)
		replay, err := conn.Query(ctx, `SELECT revision::text,request_hash FROM nelvi_workspace_mutations WHERE session_id=$1 AND mutation_id=$2`, input.SessionID, input.MutationID)
		if err != nil {
			return err
		}
		if replay.Rows() > 0 {
			revision, err := resultUint64(replay, 0, 0, "workspace mutation revision")
			if err != nil {
				return err
			}
			existingHash, _ := replay.String(0, 1)
			if existingHash != "" && existingHash != digest {
				return workspace.ErrMutationConflict
			}
			out = workspace.ApplyResult{Revision: revision, Replayed: true}
			return nil
		}
		if session.Revision != input.ExpectedRevision {
			return workspace.ErrRevisionConflict
		}
		if session.Revision >= workspace.MaxRevision {
			return workspace.ErrRevisionExhausted
		}
		nextRevision := session.Revision + 1
		for _, provider := range input.Providers {
			if err := conn.Exec(ctx, `INSERT INTO nelvi_workspace_recovery(session_id,provider_id,provider_kind,schema_version,revision,payload,updated_at) VALUES($1,$2,$3,$4,$5,$6::jsonb,$7) ON CONFLICT(session_id,provider_id) DO UPDATE SET provider_kind=EXCLUDED.provider_kind,schema_version=EXCLUDED.schema_version,revision=EXCLUDED.revision,payload=EXCLUDED.payload,updated_at=EXCLUDED.updated_at`,
				input.SessionID, strings.TrimSpace(provider.ProviderID), strings.TrimSpace(provider.ProviderKind), provider.SchemaVersion, nextRevision, []byte(provider.Payload), now); err != nil {
				return err
			}
		}
		if err := conn.Exec(ctx, `INSERT INTO nelvi_workspace_mutations(session_id,mutation_id,revision,request_hash,created_at) VALUES($1,$2,$3,$4,$5)`, input.SessionID, input.MutationID, nextRevision, digest, now); err != nil {
			return err
		}
		if err := conn.Exec(ctx, `UPDATE nelvi_workspace_sessions SET revision=$2,updated_at=$3 WHERE id=$1`, input.SessionID, nextRevision, now); err != nil {
			return err
		}
		// Keep idempotency storage bounded without running an ORDER BY/DELETE on
		// every Recovery commit. Pruning every 64 committed revisions caps the
		// temporary overshoot while removing this query from the write hot path.
		if nextRevision%workspaceMutationPruneEvery == 0 {
			if err := conn.Exec(ctx, `DELETE FROM nelvi_workspace_mutations WHERE session_id=$1 AND mutation_id IN (SELECT mutation_id FROM nelvi_workspace_mutations WHERE session_id=$1 ORDER BY created_at DESC,mutation_id DESC OFFSET $2)`, input.SessionID, workspaceMutationRetention); err != nil {
				return err
			}
		}
		out = workspace.ApplyResult{Revision: nextRevision}
		return nil
	})
	return out, err
}

func (b *Backend) Checkpoint(ctx context.Context, input workspace.CheckpointInput) (workspace.Checkpoint, error) {
	now := workspaceNow(input.Now)
	var out workspace.Checkpoint
	err := b.pool.Tx(ctx, func(conn *pgclient.Conn) error {
		session, _, err := loadWorkspaceSession(ctx, conn, input.SessionID, true)
		if err != nil {
			return err
		}
		if session.Status == workspace.StatusEnded {
			return workspace.ErrEnded
		}
		if !workspaceLeaseConnectionMatches(session.Lease, input.ClientInstanceID, input.ConnectionID, input.LeaseGeneration) || !session.Lease.ValidAt(now) {
			return workspace.ErrLeaseLost
		}
		if session.Revision != input.ExpectedRevision {
			return workspace.ErrRevisionConflict
		}
		if session.CheckpointRevision != session.Revision {
			if err := conn.Exec(ctx, `UPDATE nelvi_workspace_sessions SET checkpoint_revision=revision,updated_at=$2 WHERE id=$1`, input.SessionID, now); err != nil {
				return err
			}
		}
		out = workspace.Checkpoint{SessionID: session.ID, Revision: session.Revision, CheckpointRevision: session.Revision, CreatedAt: now}
		return nil
	})
	return out, err
}

func (b *Backend) End(ctx context.Context, sessionID, clientInstanceID, connectionID string, generation uint64, now time.Time) (workspace.Session, error) {
	now = workspaceNow(now)
	var out workspace.Session
	err := b.pool.Tx(ctx, func(conn *pgclient.Conn) error {
		session, _, err := loadWorkspaceSession(ctx, conn, sessionID, true)
		if err != nil {
			return err
		}
		if session.Status == workspace.StatusEnded {
			out = session
			return nil
		}
		if !workspaceLeaseConnectionMatches(session.Lease, clientInstanceID, connectionID, generation) || !session.Lease.ValidAt(now) {
			return workspace.ErrLeaseLost
		}
		result, err := conn.Query(ctx, `UPDATE nelvi_workspace_sessions SET status=$2,lease_client_instance_id='',lease_connection_id='',lease_expires_at=NULL,ended_at=$3,updated_at=$3 WHERE id=$1 RETURNING `+workspaceSessionColumns,
			sessionID, string(workspace.StatusEnded), now)
		if err != nil {
			return err
		}
		out, _, err = scanWorkspaceSession(result, 0)
		return err
	})
	return out, err
}

const workspaceSessionColumns = `id,user_id,organization_id,status,revision::text,checkpoint_revision::text,lease_client_instance_id,lease_connection_id,lease_generation::text,lease_expires_at::text,created_at::text,updated_at::text,ended_at::text,execution::text,access_scope`
const workspaceSessionSelect = `SELECT ` + workspaceSessionColumns + ` FROM nelvi_workspace_sessions`

func loadWorkspaceSession(ctx context.Context, conn *pgclient.Conn, id string, forUpdate bool) (workspace.Session, uint64, error) {
	query := workspaceSessionSelect + ` WHERE id=$1`
	if forUpdate {
		query += ` FOR UPDATE`
	}
	result, err := conn.Query(ctx, query, strings.TrimSpace(id))
	if err != nil {
		return workspace.Session{}, 0, err
	}
	if result.Rows() == 0 {
		return workspace.Session{}, 0, workspace.ErrNotFound
	}
	return scanWorkspaceSession(result, 0)
}

func scanWorkspaceSession(result pgclient.Result, row int) (workspace.Session, uint64, error) {
	id, _ := result.String(row, 0)
	userID, _ := result.String(row, 1)
	organizationID, _ := result.String(row, 2)
	statusRaw, _ := result.String(row, 3)
	revision, err := resultUint64(result, row, 4, "workspace revision")
	if err != nil {
		return workspace.Session{}, 0, err
	}
	checkpointRevision, err := resultUint64(result, row, 5, "workspace checkpoint revision")
	if err != nil {
		return workspace.Session{}, 0, err
	}
	leaseClient, _ := result.String(row, 6)
	leaseConnection, _ := result.String(row, 7)
	leaseGeneration, err := resultUint64(result, row, 8, "workspace lease generation")
	if err != nil {
		return workspace.Session{}, 0, err
	}
	leaseExpiresRaw, leaseExpiresSet := result.String(row, 9)
	createdRaw, _ := result.String(row, 10)
	updatedRaw, _ := result.String(row, 11)
	endedRaw, endedSet := result.String(row, 12)
	createdAt, err := parsePostgresTime(createdRaw)
	if err != nil {
		return workspace.Session{}, 0, fmt.Errorf("workspace createdAt: %w", err)
	}
	updatedAt, err := parsePostgresTime(updatedRaw)
	if err != nil {
		return workspace.Session{}, 0, fmt.Errorf("workspace updatedAt: %w", err)
	}
	accessScope, _ := result.String(row, 14)
	session := workspace.Session{AccessScope: accessScope, ID: id, UserID: userID, OrganizationID: organizationID, Status: workspace.Status(statusRaw), Revision: revision, CheckpointRevision: checkpointRevision, LastLeaseGeneration: leaseGeneration, CreatedAt: createdAt, UpdatedAt: updatedAt}
	if raw, ok := result.String(row, 13); ok && raw != "" {
		if err := json.Unmarshal([]byte(raw), &session.Execution); err != nil {
			return workspace.Session{}, 0, err
		}
	}
	if leaseClient != "" && leaseGeneration > 0 && leaseExpiresSet && leaseExpiresRaw != "" {
		expiresAt, err := parsePostgresTime(leaseExpiresRaw)
		if err != nil {
			return workspace.Session{}, 0, fmt.Errorf("workspace lease expiresAt: %w", err)
		}
		session.Lease = &workspace.Lease{ClientInstanceID: leaseClient, ConnectionID: leaseConnection, Generation: leaseGeneration, ExpiresAt: expiresAt}
	}
	if endedSet && endedRaw != "" {
		endedAt, err := parsePostgresTime(endedRaw)
		if err != nil {
			return workspace.Session{}, 0, fmt.Errorf("workspace endedAt: %w", err)
		}
		session.EndedAt = &endedAt
	}
	return session, leaseGeneration, nil
}

func scanProvider(result pgclient.Result, row int) (workspace.RecoveryProviderState, error) {
	providerID, _ := result.String(row, 0)
	providerKind, _ := result.String(row, 1)
	schemaVersion64, err := resultUint64(result, row, 2, "workspace provider schema version")
	if err != nil {
		return workspace.RecoveryProviderState{}, err
	}
	if schemaVersion64 > uint64(^uint32(0)) {
		return workspace.RecoveryProviderState{}, errors.New("workspace provider schema version overflow")
	}
	revision, err := resultUint64(result, row, 3, "workspace provider revision")
	if err != nil {
		return workspace.RecoveryProviderState{}, err
	}
	payload, ok := result.Bytes(row, 4)
	if !ok || !json.Valid(payload) {
		return workspace.RecoveryProviderState{}, errors.New("workspace provider payload is invalid")
	}
	updatedRaw, _ := result.String(row, 5)
	updatedAt, err := parsePostgresTime(updatedRaw)
	if err != nil {
		return workspace.RecoveryProviderState{}, err
	}
	return workspace.RecoveryProviderState{ProviderID: providerID, ProviderKind: providerKind, SchemaVersion: uint32(schemaVersion64), Revision: revision, Payload: append(json.RawMessage(nil), payload...), UpdatedAt: updatedAt}, nil
}

func resultUint64(result pgclient.Result, row, col int, label string) (uint64, error) {
	raw, ok := result.String(row, col)
	if !ok || strings.TrimSpace(raw) == "" {
		return 0, nil
	}
	value, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", label, err)
	}
	return value, nil
}

func parsePostgresTime(value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	layouts := []string{
		time.RFC3339Nano,
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999-07",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04:05-07",
	}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unsupported PostgreSQL timestamp %q", value)
}

func workspaceLeaseIdentityMatches(lease *workspace.Lease, clientInstanceID string, generation uint64) bool {
	return lease != nil && strings.TrimSpace(clientInstanceID) != "" && generation > 0 && lease.ClientInstanceID == strings.TrimSpace(clientInstanceID) && lease.Generation == generation
}

func workspaceLeaseConnectionMatches(lease *workspace.Lease, clientInstanceID, connectionID string, generation uint64) bool {
	return workspaceLeaseIdentityMatches(lease, clientInstanceID, generation) && strings.TrimSpace(connectionID) != "" && lease.ConnectionID == strings.TrimSpace(connectionID)
}

func workspaceNow(now time.Time) time.Time {
	if now.IsZero() {
		return time.Now().UTC()
	}
	return now.UTC()
}

func postgresWorkspaceID() (string, error) {
	// Reuse the workspace package's stable public prefix while keeping ID
	// generation local to this backend to avoid exposing storage internals.
	var data [16]byte
	if _, err := randRead(data[:]); err != nil {
		return "", err
	}
	return "workspace-" + fmt.Sprintf("%x", data[:]), nil
}

// randRead is a small seam for workspace ID generation and keeps the rest of
// this file focused on PostgreSQL transactions.
var randRead = rand.Read

func (b *Backend) UpdateExecution(ctx context.Context, in workspace.ExecutionInput) error {
	return b.pool.Tx(ctx, func(conn *pgclient.Conn) error {
		session, _, err := loadWorkspaceSession(ctx, conn, in.SessionID, true)
		if err != nil {
			return err
		}
		execution, err := workspace.AdvanceExecution(session, in, time.Now().UTC())
		if err != nil {
			return err
		}
		raw, err := json.Marshal(execution)
		if err != nil {
			return err
		}
		return conn.Exec(ctx, `UPDATE nelvi_workspace_sessions SET execution=$2::jsonb WHERE id=$1`, in.SessionID, raw)
	})
}
func (b *Backend) ListExecutionSessions(ctx context.Context) ([]workspace.Session, error) {
	result, err := b.pool.Query(ctx, workspaceSessionSelect+` WHERE status<>$1 AND (execution IS NOT NULL OR status=$2) ORDER BY id`, string(workspace.StatusEnded), string(workspace.StatusActive))
	if err != nil {
		return nil, err
	}
	out := []workspace.Session{}
	for row := 0; row < result.Rows(); row++ {
		session, _, err := scanWorkspaceSession(result, row)
		if err != nil {
			return nil, err
		}
		out = append(out, session)
	}
	return out, nil
}
