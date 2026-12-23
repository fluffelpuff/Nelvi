package postgresstate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"nelvi/internal/lockservice"
	"nelvi/internal/pgclient"
	"nelvi/internal/statebackend"
	"nelvi/internal/store"
)

const (
	SchemaVersion                       = 6
	baselineMigrationName               = "nelvi-1.0-rc1-baseline"
	workspaceMigrationName              = "nelvi-1.0-rc7-workspace-sessions"
	recoveryMutationMigrationName       = "nelvi-1.0-rc7-recovery-mutation-digest"
	organizationAssignmentMigrationName = "nelvi-1.0-rc10-organization-assignments"
	workspaceExecutionMigrationName     = "nelvi-workspace-execution"
)

type Backend struct {
	pool         *pgclient.Pool
	serviceSlots chan struct{}
	stateSlot    chan struct{}
	closed       chan struct{}
	closeOnce    sync.Once
	closeErr     error
}

// The pool is shared, but session locks must never consume the last two
// connections: one for a state/schema guard and one for ordinary queries.
// A waiting state guard must not itself occupy a database connection.
const minPoolSize = 3

func Open(ctx context.Context, dsn string, poolSize int) (*Backend, error) {
	b, err := openBackendPool(dsn, poolSize)
	if err != nil {
		return nil, err
	}
	if err := b.migrate(ctx); err != nil {
		_ = b.Close()
		return nil, err
	}
	return b, nil
}

// OpenExisting opens the canonical schema without running any migration.
// The Core is the schema owner; other processes retry until its work is complete.
func OpenExisting(ctx context.Context, dsn string, poolSize int) (*Backend, error) {
	report, err := InspectMigrations(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if report.Current != SchemaVersion || len(report.Pending) != 0 || report.RecognizedLegacy != "" {
		return nil, errors.New("Core database migration is not complete")
	}
	return openBackendPool(dsn, poolSize)
}

func openBackendPool(dsn string, poolSize int) (*Backend, error) {
	if poolSize < minPoolSize {
		poolSize = minPoolSize
	}
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return nil, errors.New("NELVI_POSTGRES_DSN is required for postgres persistence")
	}
	pool, err := pgclient.OpenPool(dsn, poolSize)
	if err != nil {
		return nil, err
	}
	return &Backend{
		pool: pool, serviceSlots: make(chan struct{}, poolSize-2),
		stateSlot: make(chan struct{}, 1), closed: make(chan struct{}),
	}, nil
}

func (b *Backend) Name() string { return "postgres" }
func (b *Backend) Close() error {
	b.closeOnce.Do(func() {
		close(b.closed)
		if b.pool != nil {
			b.closeErr = b.pool.Close()
		}
	})
	return b.closeErr
}
func (b *Backend) Health(ctx context.Context) error {
	result, err := b.pool.Query(ctx, "SELECT 1")
	if err != nil {
		return err
	}
	if result.Rows() != 1 {
		return errors.New("postgres health query returned no row")
	}
	return nil
}
func (b *Backend) Load(ctx context.Context) ([]byte, bool, error) {
	raw, found, _, err := b.LoadVersioned(ctx)
	return raw, found, err
}

func (b *Backend) LoadVersioned(ctx context.Context) ([]byte, bool, uint64, error) {
	return loadVersioned(ctx, b.pool)
}

type stateQueryer interface {
	Query(context.Context, string, ...any) (pgclient.Result, error)
}

func loadVersioned(ctx context.Context, db stateQueryer) ([]byte, bool, uint64, error) {
	result, err := db.Query(ctx, "SELECT payload::text, revision::text FROM nelvi_state WHERE id = 1")
	if err != nil {
		return nil, false, 0, err
	}
	if result.Rows() == 0 {
		return nil, false, 0, nil
	}
	value, ok := result.Bytes(0, 0)
	if !ok {
		return nil, false, 0, errors.New("postgres state payload is null")
	}
	var revision uint64
	if rawRevision, ok := result.String(0, 1); ok {
		if _, err := fmt.Sscanf(rawRevision, "%d", &revision); err != nil {
			return nil, false, 0, fmt.Errorf("postgres state revision: %w", err)
		}
	}
	return value, true, revision, nil
}

func (b *Backend) Revision(ctx context.Context) (uint64, error) {
	result, err := b.pool.Query(ctx, "SELECT COALESCE((SELECT revision FROM nelvi_state WHERE id=1),0)::text")
	if err != nil {
		return 0, err
	}
	var revision uint64
	if value, ok := result.String(0, 0); ok {
		if _, err := fmt.Sscanf(value, "%d", &revision); err != nil {
			return 0, fmt.Errorf("postgres state revision: %w", err)
		}
	}
	return revision, nil
}

func (b *Backend) Empty(ctx context.Context) (bool, error) {
	result, err := b.pool.Query(ctx, "SELECT EXISTS(SELECT 1 FROM nelvi_state WHERE id = 1)")
	if err != nil {
		return false, err
	}
	v, _ := result.String(0, 0)
	return v != "t", nil
}

func (b *Backend) Save(ctx context.Context, raw []byte) error {
	guard, err := b.AcquireState(ctx)
	if err != nil {
		return err
	}
	defer guard.Release()
	_, err = guard.SaveVersioned(ctx, raw)
	return err
}

func saveVersioned(ctx context.Context, conn *pgclient.Conn, raw []byte) (uint64, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return 0, fmt.Errorf("postgres state validate: %w", err)
	}
	var version int
	if v := doc["version"]; len(v) > 0 {
		_ = json.Unmarshal(v, &version)
	}
	if version <= 0 {
		return 0, errors.New("postgres state has invalid version")
	}
	var revision uint64
	err := conn.Tx(ctx, func(conn *pgclient.Conn) error {
		result, err := conn.Query(ctx, `INSERT INTO nelvi_state(id, state_version, payload, revision, updated_at) VALUES (1,$1,$2::jsonb,1,now()) ON CONFLICT (id) DO UPDATE SET state_version=EXCLUDED.state_version,payload=EXCLUDED.payload,revision=nelvi_state.revision+1,updated_at=now() RETURNING revision::text`, version, raw)
		if err != nil {
			return err
		}
		value, ok := result.String(0, 0)
		if !ok || value == "" {
			return errors.New("postgres state save returned no revision")
		}
		if _, err := fmt.Sscanf(value, "%d", &revision); err != nil {
			return fmt.Errorf("postgres state revision: %w", err)
		}
		if err := syncProjections(ctx, conn, doc); err != nil {
			return err
		}
		return lockservice.Validate(ctx)
	})
	return revision, err
}

type sessionGuard struct {
	mu   sync.Mutex
	conn *pgclient.Conn
	pool *pgclient.Pool
	key  string
	slot chan struct{}
}

const (
	stateLockKey  = "nelvi.persistence.state"
	schemaLockKey = "nelvi.persistence.schema"
)

func (b *Backend) AcquireState(ctx context.Context) (statebackend.StateGuard, error) {
	g, err := b.acquireSession(ctx, stateLockKey, b.stateSlot)
	if err != nil {
		return nil, statebackend.LockUnavailable(err)
	}
	return g, nil
}

func (g *sessionGuard) LoadVersioned(ctx context.Context) ([]byte, bool, uint64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.conn == nil {
		return nil, false, 0, statebackend.ErrLockLost
	}
	raw, found, rev, err := loadVersioned(ctx, g.conn)
	return raw, found, rev, statebackend.Unavailable(err)
}
func (g *sessionGuard) SaveVersioned(ctx context.Context, raw []byte) (uint64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.conn == nil {
		return 0, statebackend.ErrLockLost
	}
	revision, err := saveVersioned(ctx, g.conn, raw)
	return revision, statebackend.Unavailable(err)
}
func (g *sessionGuard) Release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.conn == nil {
		return
	}
	conn := g.conn
	g.conn = nil
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	result, err := conn.Query(ctx, "SELECT pg_advisory_unlock(hashtextextended($1, 0))", g.key)
	unlocked, _ := result.String(0, 0)
	if err != nil || unlocked != "t" {
		conn.Close()
	}
	g.pool.Release(conn)
	<-g.slot // return admission only after the actual connection is returned
}

func (b *Backend) Acquire(ctx context.Context, key string) (lockservice.Guard, error) {
	key = strings.TrimSpace(key)
	if key == stateLockKey || key == schemaLockKey {
		return nil, statebackend.LockUnavailable(errors.New("postgres persistence lock key is reserved"))
	}
	g, err := b.acquireSession(ctx, key, b.serviceSlots)
	if err != nil {
		if cause := lockservice.ContextError(ctx); cause != nil {
			err = errors.Join(err, cause)
		}
		return nil, statebackend.LockUnavailable(err)
	}
	return lockservice.NewGuard(ctx, g.Release, time.Second, func(ctx context.Context) error {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.conn == nil {
			return errors.New("postgres lock released")
		}
		return g.conn.Exec(ctx, "SELECT 1")
	}), nil
}

func (b *Backend) acquireSession(ctx context.Context, key string, slot chan struct{}) (*sessionGuard, error) {
	ctx, cancel := context.WithTimeout(ctx, lockservice.AcquireTimeout)
	defer cancel()
	if err := b.reserveSession(ctx, slot); err != nil {
		return nil, err
	}
	// Ownership of admission transfers to the guard only after acquisition.
	transferred := false
	defer func() {
		if !transferred {
			<-slot
		}
	}()
	conn, err := b.pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("postgres advisory lock acquire: %w", err)
	}
	key = strings.TrimSpace(key)
	if _, err := conn.Query(ctx, "SELECT pg_advisory_lock(hashtextextended($1, 0))", key); err != nil {
		conn.Close()
		b.pool.Release(conn)
		return nil, fmt.Errorf("postgres advisory lock: %w", err)
	}
	g := &sessionGuard{conn: conn, pool: b.pool, key: key, slot: slot}
	transferred = true
	if err := b.sessionError(ctx); err != nil {
		g.Release()
		return nil, err
	}
	return g, nil
}

func (b *Backend) sessionError(ctx context.Context) error {
	if err := lockservice.ContextError(ctx); err != nil {
		return err
	}
	select {
	case <-b.closed:
		return errors.New("postgres backend is closed")
	default:
		return nil
	}
}

func (b *Backend) reserveSession(ctx context.Context, slot chan struct{}) error {
	if err := b.sessionError(ctx); err != nil {
		return err
	}
	if slot == b.serviceSlots {
		// A caller may already hold a service guard and need a second one.
		// Never wait for capacity held by that caller or other nested callers.
		// LOCK_UNAVAILABLE is safe to retry at the existing operation boundary.
		select {
		case slot <- struct{}{}:
		default:
			return errors.New("postgres service lock capacity exhausted")
		}
	} else {
		// State and schema locks are serialized before borrowing a connection.
		select {
		case slot <- struct{}{}:
		case <-ctx.Done():
			return lockservice.ContextError(ctx)
		case <-b.closed:
			return errors.New("postgres backend is closed")
		}
	}
	if err := b.sessionError(ctx); err != nil {
		<-slot
		return err
	}
	return nil
}

func (b *Backend) migrate(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	guard, err := b.acquireSession(ctx, schemaLockKey, b.stateSlot)
	if err != nil {
		return err
	}
	defer guard.Release()
	registered, err := registryPresent(ctx, guard.conn)
	if err != nil {
		return fmt.Errorf("inspect PostgreSQL migration registry: %w", err)
	}
	if !registered {
		known, err := classifyLegacyBaseline(ctx, guard.conn)
		if err != nil {
			return err
		} // Fail closed on unrecognized nonempty legacy schemas.
		if known {
			// Reuse the exact same readonly state validator that gates isolated
			// migration proofs. A structure match alone is not authorization.
			rows, err := guard.conn.Query(ctx, `SELECT state_version::text, payload->>'version',payload::text FROM nelvi_state WHERE id=1`)
			if err != nil || rows.Rows() != 1 {
				return fmt.Errorf("legacy baseline has no canonical state: %v", err)
			}
			var a, c int
			sv, _ := rows.String(0, 0)
			pv, _ := rows.String(0, 1)
			payload, _ := rows.String(0, 2)
			if _, err = fmt.Sscanf(sv, "%d", &a); err != nil || a < 1 {
				return fmt.Errorf("invalid legacy state version")
			}
			if _, err = fmt.Sscanf(pv, "%d", &c); err != nil || a != c {
				return fmt.Errorf("legacy state version mismatch")
			}
			if a != store.SupportedStateVersion() || store.ValidateSnapshot([]byte(payload)) != nil {
				return fmt.Errorf("legacy state snapshot is incompatible with target Core")
			}
			if err = bootstrapBaselineRegistry(ctx, guard.conn); err != nil {
				return fmt.Errorf("canonical legacy baseline adoption: %w", err)
			}
		}
	}
	if err := guard.conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS nelvi_schema_migrations (version integer PRIMARY KEY, name text NOT NULL, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	result, err := guard.conn.Query(ctx, `SELECT version::text,name FROM nelvi_schema_migrations ORDER BY version ASC`)
	if err != nil {
		return err
	}
	applied := make([]appliedMigration, 0, result.Rows())
	for row := 0; row < result.Rows(); row++ {
		rawVersion, ok := result.String(row, 0)
		if !ok || strings.TrimSpace(rawVersion) == "" {
			return fmt.Errorf("PostgreSQL schema migration row %d has no version", row)
		}
		var version int
		if _, err := fmt.Sscanf(rawVersion, "%d", &version); err != nil {
			return fmt.Errorf("PostgreSQL schema migration row %d has invalid version %q: %w", row, rawVersion, err)
		}
		name, ok := result.String(row, 1)
		if !ok || strings.TrimSpace(name) == "" {
			return fmt.Errorf("PostgreSQL schema migration v%d has no name", version)
		}
		applied = append(applied, appliedMigration{version: version, name: name})
	}
	current, err := validateMigrationHistory(applied)
	if err != nil {
		return err
	}
	for _, migration := range migrations {
		if migration.version <= current {
			continue
		}
		if migration.version != current+1 {
			return fmt.Errorf("PostgreSQL schema migration gap: have v%d, next migration is v%d", current, migration.version)
		}
		if err := guard.conn.Tx(ctx, func(conn *pgclient.Conn) error {
			for _, statement := range migration.statements {
				if err := conn.Exec(ctx, statement); err != nil {
					return fmt.Errorf("schema %d %s: %w", migration.version, migration.name, err)
				}
			}
			return conn.Exec(ctx, `INSERT INTO nelvi_schema_migrations(version,name) VALUES($1,$2)`, migration.version, migration.name)
		}); err != nil {
			return err
		}
		current = migration.version
	}
	return nil
}

type appliedMigration struct {
	version int
	name    string
}

func validateMigrationHistory(applied []appliedMigration) (int, error) {
	if len(applied) == 0 {
		return 0, nil
	}
	for index, row := range applied {
		expectedVersion := index + 1
		if row.version != expectedVersion {
			return 0, fmt.Errorf("PostgreSQL schema migration history gap: expected v%d, found v%d (%s)", expectedVersion, row.version, row.name)
		}
		if row.version > SchemaVersion {
			return 0, fmt.Errorf("unsupported PostgreSQL schema version v%d (%s); this build supports up to v%d", row.version, row.name, SchemaVersion)
		}
		if index >= len(migrations) || migrations[index].version != row.version || migrations[index].name != row.name {
			return 0, fmt.Errorf("unsupported PostgreSQL schema migration v%d (%s)", row.version, row.name)
		}
	}
	return applied[len(applied)-1].version, nil
}

type migration struct {
	version    int
	name       string
	statements []string
}

var migrations = []migration{
	{1, baselineMigrationName, []string{
		`CREATE TABLE IF NOT EXISTS nelvi_state (id smallint PRIMARY KEY CHECK(id=1), state_version integer NOT NULL, payload jsonb NOT NULL, revision bigint NOT NULL DEFAULT 0, updated_at timestamptz NOT NULL DEFAULT now())`,
		`CREATE TABLE IF NOT EXISTS nelvi_users (id text PRIMARY KEY, username text NOT NULL UNIQUE, kind text NOT NULL, enabled boolean NOT NULL, payload jsonb NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS nelvi_groups (id text PRIMARY KEY, name text NOT NULL, organization_id text NOT NULL DEFAULT '', payload jsonb NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS nelvi_organizations (id text PRIMARY KEY, slug text NOT NULL UNIQUE, enabled boolean NOT NULL, payload jsonb NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS nelvi_organization_memberships (organization_id text NOT NULL, user_id text NOT NULL, role text NOT NULL, enabled boolean NOT NULL, payload jsonb NOT NULL, PRIMARY KEY(organization_id,user_id))`,
		`CREATE TABLE IF NOT EXISTS nelvi_organization_bundles (organization_id text NOT NULL, installation_id text NOT NULL, bundle_id text NOT NULL, enabled boolean NOT NULL, payload jsonb NOT NULL, PRIMARY KEY(organization_id,installation_id))`,
		`CREATE TABLE IF NOT EXISTS nelvi_settings (scope text NOT NULL, owner_id text NOT NULL, namespace text NOT NULL, key text NOT NULL, payload jsonb NOT NULL, PRIMARY KEY(scope,owner_id,namespace,key))`,
		`CREATE TABLE IF NOT EXISTS nelvi_entities (entity_type text NOT NULL, id text NOT NULL, revision bigint NOT NULL, organization_id text NOT NULL DEFAULT '', payload jsonb NOT NULL, PRIMARY KEY(entity_type,id))`,
		`CREATE TABLE IF NOT EXISTS nelvi_sessions (id text PRIMARY KEY, user_id text NOT NULL, organization_id text NOT NULL DEFAULT '', expires_at timestamptz NOT NULL, payload jsonb NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS nelvi_api_tokens (id text PRIMARY KEY, user_id text NOT NULL, expires_at timestamptz NOT NULL, payload jsonb NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS nelvi_outbox (id text PRIMARY KEY, created_at timestamptz NOT NULL, payload jsonb NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS nelvi_idempotency (scope text NOT NULL, key text NOT NULL, expires_at timestamptz NOT NULL, payload jsonb NOT NULL, PRIMARY KEY(scope,key))`,
		`CREATE TABLE IF NOT EXISTS nelvi_command_audit (id text PRIMARY KEY, time timestamptz NOT NULL, organization_id text NOT NULL DEFAULT '', payload jsonb NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS nelvi_secrets (id text PRIMARY KEY, reference text NOT NULL UNIQUE, organization_id text NOT NULL DEFAULT '', payload jsonb NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS nelvi_secret_audit (id text PRIMARY KEY, time timestamptz NOT NULL, organization_id text NOT NULL DEFAULT '', payload jsonb NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS nelvi_network_audit (id text PRIMARY KEY, time timestamptz NOT NULL, organization_id text NOT NULL DEFAULT '', payload jsonb NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS nelvi_addon_audit (id text PRIMARY KEY, time timestamptz NOT NULL, organization_id text NOT NULL DEFAULT '', payload jsonb NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS nelvi_bundle_audit (id text PRIMARY KEY, time timestamptz NOT NULL, organization_id text NOT NULL DEFAULT '', payload jsonb NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS nelvi_worker_jobs (id text PRIMARY KEY, state text NOT NULL, next_run_at timestamptz NULL, lease_owner text NOT NULL DEFAULT '', lease_expires_at timestamptz NULL, organization_id text NOT NULL DEFAULT '', payload jsonb NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS nelvi_files (id text PRIMARY KEY, path text NOT NULL UNIQUE, parent_path text NOT NULL, kind text NOT NULL, organization_id text NOT NULL DEFAULT '', payload jsonb NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS nelvi_sessions_user_idx ON nelvi_sessions(user_id,expires_at)`,
		`CREATE INDEX IF NOT EXISTS nelvi_sessions_org_idx ON nelvi_sessions(organization_id,user_id,expires_at)`,
		`CREATE INDEX IF NOT EXISTS nelvi_api_tokens_user_idx ON nelvi_api_tokens(user_id,expires_at)`,
		`CREATE INDEX IF NOT EXISTS nelvi_outbox_created_idx ON nelvi_outbox(created_at)`,
		`CREATE INDEX IF NOT EXISTS nelvi_idempotency_expires_idx ON nelvi_idempotency(expires_at)`,
		`CREATE INDEX IF NOT EXISTS nelvi_groups_org_idx ON nelvi_groups(organization_id,name)`,
		`CREATE INDEX IF NOT EXISTS nelvi_entities_org_type_idx ON nelvi_entities(organization_id,entity_type)`,
		`CREATE INDEX IF NOT EXISTS nelvi_worker_jobs_state_idx ON nelvi_worker_jobs(state,next_run_at)`,
		`CREATE INDEX IF NOT EXISTS nelvi_worker_jobs_lease_idx ON nelvi_worker_jobs(state,lease_expires_at,next_run_at)`,
		`CREATE INDEX IF NOT EXISTS nelvi_worker_jobs_org_state_idx ON nelvi_worker_jobs(organization_id,state,next_run_at)`,
		`CREATE INDEX IF NOT EXISTS nelvi_files_parent_idx ON nelvi_files(parent_path,path)`,
		`CREATE INDEX IF NOT EXISTS nelvi_files_org_parent_idx ON nelvi_files(organization_id,parent_path,path)`,
		`CREATE INDEX IF NOT EXISTS nelvi_command_audit_time_idx ON nelvi_command_audit(time DESC)`,
		`CREATE INDEX IF NOT EXISTS nelvi_organization_memberships_user_idx ON nelvi_organization_memberships(user_id,enabled)`,
		`CREATE INDEX IF NOT EXISTS nelvi_secrets_org_idx ON nelvi_secrets(organization_id)`,
	}},
	{2, workspaceMigrationName, []string{
		`CREATE TABLE IF NOT EXISTS nelvi_workspace_sessions (id text PRIMARY KEY, user_id text NOT NULL, organization_id text NOT NULL DEFAULT '', status text NOT NULL, revision bigint NOT NULL DEFAULT 0, checkpoint_revision bigint NOT NULL DEFAULT 0, lease_client_instance_id text NOT NULL DEFAULT '', lease_connection_id text NOT NULL DEFAULT '', lease_generation bigint NOT NULL DEFAULT 0, lease_expires_at timestamptz NULL, created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL, ended_at timestamptz NULL)`,
		`CREATE TABLE IF NOT EXISTS nelvi_workspace_recovery (session_id text NOT NULL REFERENCES nelvi_workspace_sessions(id) ON DELETE CASCADE, provider_id text NOT NULL, provider_kind text NOT NULL, schema_version bigint NOT NULL, revision bigint NOT NULL, payload jsonb NOT NULL, updated_at timestamptz NOT NULL, PRIMARY KEY(session_id,provider_id))`,
		`CREATE TABLE IF NOT EXISTS nelvi_workspace_mutations (session_id text NOT NULL REFERENCES nelvi_workspace_sessions(id) ON DELETE CASCADE, mutation_id text NOT NULL, revision bigint NOT NULL, created_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(session_id,mutation_id))`,
		`CREATE INDEX IF NOT EXISTS nelvi_workspace_sessions_user_idx ON nelvi_workspace_sessions(user_id,organization_id,status,updated_at DESC)`,
		`CREATE INDEX IF NOT EXISTS nelvi_workspace_sessions_lease_idx ON nelvi_workspace_sessions(status,lease_expires_at)`,
		`CREATE INDEX IF NOT EXISTS nelvi_workspace_mutations_created_idx ON nelvi_workspace_mutations(session_id,created_at DESC)`,
	}},

	{3, recoveryMutationMigrationName, []string{
		`ALTER TABLE nelvi_workspace_mutations ADD COLUMN IF NOT EXISTS request_hash text NOT NULL DEFAULT ''`,
	}},
	{4, organizationAssignmentMigrationName, []string{
		`CREATE TABLE IF NOT EXISTS nelvi_organization_assignments (user_id text PRIMARY KEY, organization_id text NOT NULL, role text NOT NULL, enabled boolean NOT NULL, payload jsonb NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS nelvi_organization_assignments_org_idx ON nelvi_organization_assignments(organization_id,user_id)`,
		`DROP TABLE IF EXISTS nelvi_organization_memberships`,
	}},
	{5, workspaceExecutionMigrationName, []string{
		`ALTER TABLE nelvi_workspace_sessions ADD COLUMN IF NOT EXISTS execution jsonb`,
	}},
	{6, "nelvi-workspace-access-scope", []string{
		`ALTER TABLE nelvi_workspace_sessions ADD COLUMN IF NOT EXISTS access_scope text NOT NULL DEFAULT ''`,
	}},
}

func syncProjections(ctx context.Context, conn *pgclient.Conn, doc map[string]json.RawMessage) error {
	tables := []string{"nelvi_users", "nelvi_groups", "nelvi_organizations", "nelvi_organization_assignments", "nelvi_organization_bundles", "nelvi_settings", "nelvi_entities", "nelvi_sessions", "nelvi_api_tokens", "nelvi_outbox", "nelvi_idempotency", "nelvi_command_audit", "nelvi_secrets", "nelvi_secret_audit", "nelvi_network_audit", "nelvi_addon_audit", "nelvi_bundle_audit", "nelvi_worker_jobs", "nelvi_files"}
	for _, table := range tables {
		if err := conn.Exec(ctx, "DELETE FROM "+table); err != nil {
			return err
		}
	}
	if err := projectArray(ctx, conn, doc["users"], func(m map[string]any, raw []byte) error {
		return conn.Exec(ctx, `INSERT INTO nelvi_users(id,username,kind,enabled,payload) VALUES($1,$2,$3,$4,$5::jsonb)`, str(m, "id"), str(m, "username"), defaultStr(str(m, "kind"), "human"), boolv(m, "enabled"), raw)
	}); err != nil {
		return err
	}
	if err := projectArray(ctx, conn, doc["groups"], func(m map[string]any, raw []byte) error {
		return conn.Exec(ctx, `INSERT INTO nelvi_groups(id,name,organization_id,payload) VALUES($1,$2,$3,$4::jsonb)`, str(m, "id"), str(m, "name"), str(m, "organizationId"), raw)
	}); err != nil {
		return err
	}
	if err := projectArray(ctx, conn, doc["organizations"], func(m map[string]any, raw []byte) error {
		return conn.Exec(ctx, `INSERT INTO nelvi_organizations(id,slug,enabled,payload) VALUES($1,$2,$3,$4::jsonb)`, str(m, "id"), str(m, "slug"), boolv(m, "enabled"), raw)
	}); err != nil {
		return err
	}
	if err := projectArray(ctx, conn, doc["organizationAssignments"], func(m map[string]any, raw []byte) error {
		return conn.Exec(ctx, `INSERT INTO nelvi_organization_assignments(user_id,organization_id,role,enabled,payload) VALUES($1,$2,$3,$4,$5::jsonb)`, str(m, "userId"), str(m, "organizationId"), str(m, "role"), boolv(m, "enabled"), raw)
	}); err != nil {
		return err
	}
	if err := projectArray(ctx, conn, doc["organizationBundles"], func(m map[string]any, raw []byte) error {
		return conn.Exec(ctx, `INSERT INTO nelvi_organization_bundles(organization_id,installation_id,bundle_id,enabled,payload) VALUES($1,$2,$3,$4,$5::jsonb)`, str(m, "organizationId"), str(m, "installationId"), str(m, "bundleId"), boolv(m, "enabled"), raw)
	}); err != nil {
		return err
	}
	if err := projectArray(ctx, conn, doc["settingValues"], func(m map[string]any, raw []byte) error {
		return conn.Exec(ctx, `INSERT INTO nelvi_settings(scope,owner_id,namespace,key,payload) VALUES($1,$2,$3,$4,$5::jsonb)`, str(m, "scope"), str(m, "ownerId"), str(m, "namespace"), str(m, "key"), raw)
	}); err != nil {
		return err
	}
	if err := projectEntities(ctx, conn, doc["entities"]); err != nil {
		return err
	}
	if err := projectArray(ctx, conn, doc["sessions"], func(m map[string]any, raw []byte) error {
		return conn.Exec(ctx, `INSERT INTO nelvi_sessions(id,user_id,organization_id,expires_at,payload) VALUES($1,$2,$3,NULLIF($4,'')::timestamptz,$5::jsonb)`, str(m, "id"), str(m, "userId"), str(m, "organizationId"), str(m, "expiresAt"), raw)
	}); err != nil {
		return err
	}
	if err := projectArray(ctx, conn, doc["apiTokens"], func(m map[string]any, raw []byte) error {
		return conn.Exec(ctx, `INSERT INTO nelvi_api_tokens(id,user_id,expires_at,payload) VALUES($1,$2,NULLIF($3,'')::timestamptz,$4::jsonb)`, str(m, "id"), str(m, "userId"), str(m, "expiresAt"), raw)
	}); err != nil {
		return err
	}
	if err := projectArray(ctx, conn, doc["outbox"], func(m map[string]any, raw []byte) error {
		return conn.Exec(ctx, `INSERT INTO nelvi_outbox(id,created_at,payload) VALUES($1,NULLIF($2,'')::timestamptz,$3::jsonb)`, str(m, "id"), str(m, "createdAt"), raw)
	}); err != nil {
		return err
	}
	if err := projectArray(ctx, conn, doc["idempotency"], func(m map[string]any, raw []byte) error {
		return conn.Exec(ctx, `INSERT INTO nelvi_idempotency(scope,key,expires_at,payload) VALUES($1,$2,NULLIF($3,'')::timestamptz,$4::jsonb)`, str(m, "scope"), str(m, "key"), str(m, "expiresAt"), raw)
	}); err != nil {
		return err
	}
	for _, pair := range []struct{ field, table string }{{"commandAudit", "nelvi_command_audit"}, {"secretAudit", "nelvi_secret_audit"}, {"networkAudit", "nelvi_network_audit"}, {"addonAudit", "nelvi_addon_audit"}, {"bundleAudit", "nelvi_bundle_audit"}} {
		if err := projectArray(ctx, conn, doc[pair.field], func(m map[string]any, raw []byte) error {
			return conn.Exec(ctx, `INSERT INTO `+pair.table+`(id,time,organization_id,payload) VALUES($1,NULLIF($2,'')::timestamptz,$3,$4::jsonb)`, str(m, "id"), str(m, "time"), str(m, "organizationId"), raw)
		}); err != nil {
			return err
		}
	}
	if err := projectArray(ctx, conn, doc["secrets"], func(m map[string]any, raw []byte) error {
		return conn.Exec(ctx, `INSERT INTO nelvi_secrets(id,reference,organization_id,payload) VALUES($1,$2,$3,$4::jsonb)`, str(m, "id"), str(m, "reference"), str(m, "organizationId"), raw)
	}); err != nil {
		return err
	}
	if err := projectArray(ctx, conn, doc["workerJobs"], func(m map[string]any, raw []byte) error {
		return conn.Exec(ctx, `INSERT INTO nelvi_worker_jobs(id,state,next_run_at,lease_owner,lease_expires_at,organization_id,payload) VALUES($1,$2,NULLIF($3,'')::timestamptz,$4,NULLIF($5,'')::timestamptz,$6,$7::jsonb)`, str(m, "id"), str(m, "state"), str(m, "nextRunAt"), str(m, "leaseOwner"), str(m, "leaseExpiresAt"), str(m, "organizationId"), raw)
	}); err != nil {
		return err
	}
	if err := projectArray(ctx, conn, doc["files"], func(m map[string]any, raw []byte) error {
		return conn.Exec(ctx, `INSERT INTO nelvi_files(id,path,parent_path,kind,organization_id,payload) VALUES($1,$2,$3,$4,$5,$6::jsonb)`, str(m, "id"), str(m, "path"), str(m, "parentPath"), str(m, "kind"), str(m, "organizationId"), raw)
	}); err != nil {
		return err
	}
	return nil
}

func projectEntities(ctx context.Context, conn *pgclient.Conn, raw json.RawMessage) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var groups map[string]map[string]json.RawMessage
	if err := json.Unmarshal(raw, &groups); err != nil {
		return err
	}
	types := make([]string, 0, len(groups))
	for typ := range groups {
		types = append(types, typ)
	}
	sort.Strings(types)
	for _, typ := range types {
		ids := make([]string, 0, len(groups[typ]))
		for id := range groups[typ] {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			item := groups[typ][id]
			var m map[string]any
			if err := json.Unmarshal(item, &m); err != nil {
				return err
			}
			if err := conn.Exec(ctx, `INSERT INTO nelvi_entities(entity_type,id,revision,organization_id,payload) VALUES($1,$2,$3,$4,$5::jsonb)`, typ, id, int64v(m, "revision"), str(m, "organizationId"), item); err != nil {
				return err
			}
		}
	}
	return nil
}
func projectArray(ctx context.Context, conn *pgclient.Conn, raw json.RawMessage, fn func(map[string]any, []byte) error) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return err
	}
	for _, item := range items {
		var m map[string]any
		if err := json.Unmarshal(item, &m); err != nil {
			return err
		}
		if err := fn(m, item); err != nil {
			return err
		}
	}
	return nil
}
func str(m map[string]any, key string) string {
	if v, ok := m[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}
func boolv(m map[string]any, key string) bool { v, _ := m[key].(bool); return v }
func int64v(m map[string]any, key string) int64 {
	if v, ok := m[key].(float64); ok {
		return int64(v)
	}
	return 0
}
func defaultStr(v, d string) string {
	if strings.TrimSpace(v) == "" {
		return d
	}
	return v
}

// WaitForReady is used by the container entrypoint path to tolerate PostgreSQL
// starting a few seconds after Nelvi without hiding persistent connection errors.
func WaitForReady(ctx context.Context, dsn string, poolSize int, interval time.Duration) (*Backend, error) {
	if interval <= 0 {
		interval = time.Second
	}
	var last error
	for {
		b, err := Open(ctx, dsn, poolSize)
		if err == nil {
			return b, nil
		}
		last = err
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("postgres unavailable: %w (last error: %v)", ctx.Err(), last)
		case <-time.After(interval):
		}
	}
}
