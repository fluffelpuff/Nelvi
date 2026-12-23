//go:build cgo

package runtimeprovider

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"nelvi/internal/pgclient"
)

// PostgreSQL persistence belongs to the CGO-enabled Core. Runtime clients
// and the Controller use the same contracts without linking libpq.
type Postgres struct {
	lifecycle sync.Mutex
	dsn       string
	pool      *pgclient.Pool
	quota     NativeQuotaPolicy
}

func NewPostgres(ctx context.Context, dsn string, size int) (*Postgres, error) {
	return NewPostgresWithQuota(ctx, dsn, size, NativeQuotaPolicy{})
}
func NewPostgresWithQuota(ctx context.Context, dsn string, size int, quota NativeQuotaPolicy) (*Postgres, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, errors.New("postgres dsn is required for runtime provider registry")
	}
	pool, err := pgclient.OpenPool(dsn, size)
	if err != nil {
		return nil, err
	}
	r := &Postgres{pool: pool, quota: quota.withoutCPURAM(), dsn: dsn}
	if err := r.migrate(ctx); err != nil {
		_ = pool.Close()
		return nil, err
	}
	return r, nil
}
func (r *Postgres) Backend() string { return "postgres" }
func (r *Postgres) Close() error    { return r.pool.Close() }
func (r *Postgres) Health(ctx context.Context) error {
	res, err := r.pool.Query(ctx, "SELECT 1")
	if err != nil {
		return err
	}
	if res.Rows() != 1 {
		return errors.New("runtime registry health query returned no row")
	}
	return nil
}
func (r *Postgres) migrate(ctx context.Context) error {
	if err := r.pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS nelvi_runtime_native_quotas (organization_id text NOT NULL,user_id text NOT NULL,policy jsonb NOT NULL,PRIMARY KEY(organization_id,user_id))`); err != nil {
		return err
	}
	if err := r.pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS nelvi_runtime_providers (provider_id text PRIMARY KEY,node_id text NOT NULL,kind text NOT NULL,version text NOT NULL,endpoint text NOT NULL,capabilities jsonb NOT NULL DEFAULT '[]'::jsonb,priority integer NOT NULL DEFAULT 0,max_sessions integer NOT NULL DEFAULT 0,state text NOT NULL,registered_at timestamptz NOT NULL,last_seen_at timestamptz NOT NULL,metadata jsonb NOT NULL DEFAULT '{}'::jsonb)`); err != nil {
		return err
	}
	if err := r.pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS nelvi_runtime_sessions (session_id text PRIMARY KEY,provider_id text NOT NULL,runtime_kind text NOT NULL,organization_id text NOT NULL,user_id text NOT NULL,app_id text NOT NULL DEFAULT '',state text NOT NULL,required_capabilities jsonb NOT NULL DEFAULT '[]'::jsonb,attachment jsonb NOT NULL DEFAULT '{}'::jsonb,last_error text NOT NULL DEFAULT '',created_at timestamptz NOT NULL,updated_at timestamptz NOT NULL)`); err != nil {
		return err
	}
	if err := r.pool.Exec(ctx, `ALTER TABLE nelvi_runtime_sessions ADD COLUMN IF NOT EXISTS access_scope text NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := r.pool.Exec(ctx, `ALTER TABLE nelvi_runtime_sessions ADD COLUMN IF NOT EXISTS native_binding jsonb NOT NULL DEFAULT 'null'::jsonb`); err != nil {
		return err
	}
	if err := r.pool.Exec(ctx, `ALTER TABLE nelvi_runtime_sessions ADD COLUMN IF NOT EXISTS native_lifecycle jsonb NOT NULL DEFAULT '{}'::jsonb`); err != nil {
		return err
	}
	if err := r.pool.Exec(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS nelvi_native_active_instance ON nelvi_runtime_sessions (organization_id,user_id,(native_binding->>'appInstanceId')) WHERE native_binding <> 'null'::jsonb AND state NOT IN ('terminated','failed')`); err != nil {
		return err
	}
	return r.pool.Exec(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS nelvi_native_active_window ON nelvi_runtime_sessions (organization_id,user_id,(native_binding->>'windowId')) WHERE native_binding <> 'null'::jsonb AND state NOT IN ('terminated','failed')`)
}
func (r *Postgres) RegisterProvider(ctx context.Context, p Provider) (Provider, error) {
	p, err := NormalizeProvider(p)
	if err != nil {
		return Provider{}, err
	}
	caps, _ := json.Marshal(p.Capabilities)
	meta, _ := json.Marshal(p.Metadata)
	err = r.pool.Exec(ctx, `INSERT INTO nelvi_runtime_providers(provider_id,node_id,kind,version,endpoint,capabilities,priority,max_sessions,state,registered_at,last_seen_at,metadata) VALUES($1,$2,$3,$4,$5,$6::jsonb,$7,$8,$9,$10,$11,$12::jsonb) ON CONFLICT(provider_id) DO UPDATE SET node_id=EXCLUDED.node_id,kind=EXCLUDED.kind,version=EXCLUDED.version,endpoint=EXCLUDED.endpoint,capabilities=EXCLUDED.capabilities,priority=EXCLUDED.priority,max_sessions=EXCLUDED.max_sessions,state=EXCLUDED.state,last_seen_at=EXCLUDED.last_seen_at,metadata=EXCLUDED.metadata`, p.ID, p.NodeID, p.Kind, p.Version, p.Endpoint, caps, p.Priority, p.MaxSessions, p.State, p.RegisteredAt.Format(time.RFC3339Nano), p.LastSeenAt.Format(time.RFC3339Nano), meta)
	if err != nil {
		return Provider{}, err
	}
	return r.GetProvider(ctx, p.ID)
}
func (r *Postgres) HeartbeatProvider(ctx context.Context, id, state string) (Provider, error) {
	id = strings.TrimSpace(id)
	if state == "" {
		state = ProviderOnline
	}
	state = strings.ToLower(strings.TrimSpace(state))
	if state != ProviderOnline && state != ProviderDraining {
		return Provider{}, errors.New("invalid provider state")
	}
	res, err := r.pool.Query(ctx, `UPDATE nelvi_runtime_providers SET state=$2,last_seen_at=$3 WHERE provider_id=$1 RETURNING provider_id`, id, state, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return Provider{}, err
	}
	if res.Rows() == 0 {
		return Provider{}, ErrNotFound
	}
	return r.GetProvider(ctx, id)
}
func (r *Postgres) GetProvider(ctx context.Context, id string) (Provider, error) {
	res, err := r.pool.Query(ctx, `SELECT provider_id,node_id,kind,version,endpoint,capabilities::text,priority,max_sessions,state,registered_at::text,last_seen_at::text,metadata::text FROM nelvi_runtime_providers WHERE provider_id=$1`, strings.TrimSpace(id))
	if err != nil {
		return Provider{}, err
	}
	if res.Rows() == 0 {
		return Provider{}, ErrNotFound
	}
	return scanProvider(res, 0)
}
func (r *Postgres) ListProviders(ctx context.Context, after time.Time) ([]Provider, error) {
	q := `SELECT provider_id,node_id,kind,version,endpoint,capabilities::text,priority,max_sessions,state,registered_at::text,last_seen_at::text,metadata::text FROM nelvi_runtime_providers`
	args := []any{}
	if !after.IsZero() {
		q += ` WHERE last_seen_at >= $1`
		args = append(args, after.Format(time.RFC3339Nano))
	}
	q += ` ORDER BY provider_id`
	res, err := r.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	out := make([]Provider, 0, res.Rows())
	for i := 0; i < res.Rows(); i++ {
		p, err := scanProvider(res, i)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}
func (r *Postgres) RemoveProvider(ctx context.Context, id string) error {
	return r.pool.Exec(ctx, `DELETE FROM nelvi_runtime_providers WHERE provider_id=$1`, strings.TrimSpace(id))
}
func (r *Postgres) CreateSession(ctx context.Context, s Session) (Session, error) {
	s, err := NormalizeSession(s)
	if err != nil {
		return Session{}, err
	}
	caps, _ := json.Marshal(s.RequiredCapabilities)
	att, _ := json.Marshal(s.Attachment)
	binding, _ := json.Marshal(s.Native)
	lifecycle, _ := json.Marshal(s.NativeLifecycle)
	const insert = `INSERT INTO nelvi_runtime_sessions(session_id,provider_id,runtime_kind,organization_id,user_id,app_id,state,required_capabilities,attachment,last_error,created_at,updated_at,native_binding,native_lifecycle,access_scope) VALUES($1,$2,$3,$4,$5,$6,$7,$8::jsonb,$9::jsonb,$10,$11,$12,$13::jsonb,$14::jsonb,$15)`
	args := []any{s.ID, s.ProviderID, s.RuntimeKind, s.OrganizationID, s.UserID, s.AppID, s.State, caps, att, s.LastError, s.CreatedAt.Format(time.RFC3339Nano), s.UpdatedAt.Format(time.RFC3339Nano), binding, lifecycle, s.AccessScope}
	if s.Native != nil && IsActiveSessionState(s.State) {
		// Serialize native admission against the canonical provider row. The
		// selection made by Core is advisory until this transaction commits.
		err = r.pool.Tx(ctx, func(c *pgclient.Conn) error {
			if e := c.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "nelvi-native-quota:"+s.OrganizationID); e != nil {
				return e
			}
			row, e := c.Query(ctx, `SELECT provider_id,node_id,kind,version,endpoint,capabilities::text,priority,max_sessions,state,registered_at::text,last_seen_at::text,metadata::text FROM nelvi_runtime_providers WHERE provider_id=$1 FOR UPDATE`, s.ProviderID)
			if e != nil {
				return e
			}
			if row.Rows() != 1 {
				return ErrNotFound
			}
			p, e := scanProvider(row, 0)
			if e != nil {
				return e
			}
			if p.State != ProviderOnline || p.Kind != s.RuntimeKind || !HasCapabilities(p, s.RequiredCapabilities) {
				return ErrNotFound
			}
			if p.MaxSessions > 0 {
				count, e := c.Query(ctx, `SELECT count(*)::text FROM nelvi_runtime_sessions WHERE provider_id=$1 AND (state NOT IN ('terminated','failed') OR (state='failed' AND native_binding <> 'null'::jsonb))`, s.ProviderID)
				if e != nil {
					return e
				}
				v, ok := count.String(0, 0)
				if !ok {
					return errors.New("runtime capacity count missing")
				}
				if atoi(v) >= p.MaxSessions {
					return ErrCapacity
				}
			}
			if s.Native != nil {
				rows, e := c.Query(ctx, `SELECT session_id,provider_id,runtime_kind,organization_id,user_id,app_id,state,required_capabilities::text,attachment::text,last_error,created_at::text,updated_at::text,native_binding::text,native_lifecycle::text,access_scope FROM nelvi_runtime_sessions WHERE organization_id=$1 AND native_binding <> 'null'::jsonb AND state <> 'terminated' AND (user_id=$2 OR app_id=$3)`, s.OrganizationID, s.UserID, s.AppID)
				if e != nil {
					return e
				}
				existing := make([]Session, 0, rows.Rows())
				for i := 0; i < rows.Rows(); i++ {
					item, e := scanSession(rows, i)
					if e != nil {
						return e
					}
					existing = append(existing, item)
				}
				policies := []NativeQuotaPolicy{r.quota}
				for _, user := range []string{"", s.UserID} {
					p, e := readScopedNativeQuota(ctx, c, s.OrganizationID, user)
					if e != nil {
						return e
					}
					policies = append(policies, p)
				}
				for _, p := range policies {
					if e := p.admit(s, existing); e != nil {
						return e
					}
				}
			}
			return c.Exec(ctx, insert, args...)
		})
	} else {
		err = r.pool.Exec(ctx, insert, args...)
	}
	if err != nil {
		return Session{}, err
	}
	return r.GetSession(ctx, s.ID)
}
func (r *Postgres) GetSession(ctx context.Context, id string) (Session, error) {
	res, err := r.pool.Query(ctx, `SELECT session_id,provider_id,runtime_kind,organization_id,user_id,app_id,state,required_capabilities::text,attachment::text,last_error,created_at::text,updated_at::text,native_binding::text,native_lifecycle::text,access_scope FROM nelvi_runtime_sessions WHERE session_id=$1`, strings.TrimSpace(id))
	if err != nil {
		return Session{}, err
	}
	if res.Rows() == 0 {
		return Session{}, ErrNotFound
	}
	return scanSession(res, 0)
}
func (r *Postgres) ListSessions(ctx context.Context, org, user string) ([]Session, error) {
	q := `SELECT session_id,provider_id,runtime_kind,organization_id,user_id,app_id,state,required_capabilities::text,attachment::text,last_error,created_at::text,updated_at::text,native_binding::text,native_lifecycle::text,access_scope FROM nelvi_runtime_sessions`
	args := []any{}
	conds := []string{}
	if strings.TrimSpace(org) != "" {
		args = append(args, strings.TrimSpace(org))
		conds = append(conds, "organization_id=$"+itoa(len(args)))
	}
	if strings.TrimSpace(user) != "" {
		args = append(args, strings.TrimSpace(user))
		conds = append(conds, "user_id=$"+itoa(len(args)))
	}
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY created_at"
	res, err := r.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	out := make([]Session, 0, res.Rows())
	for i := 0; i < res.Rows(); i++ {
		s, err := scanSession(res, i)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}
func (r *Postgres) UpdateSession(ctx context.Context, s Session) (Session, error) {
	old, err := r.GetSession(ctx, s.ID)
	if err != nil {
		return Session{}, err
	}
	if !validLifecycleTransition(old, s) {
		return Session{}, errors.New("invalid runtime session state transition")
	}
	if !sameSessionIdentity(old, s) {
		return Session{}, errors.New("runtime session identity is immutable")
	}
	if s.Native != nil && !s.UpdatedAt.Equal(old.UpdatedAt) {
		return Session{}, ErrLifecycleBusy
	}
	s.CreatedAt = old.CreatedAt
	s, err = NormalizeSession(s)
	if err != nil {
		return Session{}, err
	}
	s.UpdatedAt = time.Now().UTC().Truncate(time.Microsecond)
	if !s.UpdatedAt.After(old.UpdatedAt) {
		s.UpdatedAt = old.UpdatedAt.Add(time.Microsecond)
	}
	caps, _ := json.Marshal(s.RequiredCapabilities)
	lifecycle, _ := json.Marshal(s.NativeLifecycle)
	att, _ := json.Marshal(s.Attachment)
	row, err := r.pool.Query(ctx, `UPDATE nelvi_runtime_sessions SET provider_id=$2,runtime_kind=$3,organization_id=$4,user_id=$5,app_id=$6,state=$7,required_capabilities=$8::jsonb,attachment=$9::jsonb,last_error=$10,updated_at=$11,native_lifecycle=$12::jsonb WHERE session_id=$1 AND (native_binding = 'null'::jsonb OR updated_at=$13::timestamptz) RETURNING session_id`, s.ID, s.ProviderID, s.RuntimeKind, s.OrganizationID, s.UserID, s.AppID, s.State, caps, att, s.LastError, s.UpdatedAt.Format(time.RFC3339Nano), lifecycle, old.UpdatedAt.Format(time.RFC3339Nano))
	if err != nil {
		return Session{}, err
	}
	if row.Rows() != 1 {
		return Session{}, ErrLifecycleBusy
	}
	return r.GetSession(ctx, s.ID)
}
func scanProvider(res pgclient.Result, row int) (Provider, error) {
	g := func(c int) string { v, _ := res.String(row, c); return v }
	p := Provider{ID: g(0), NodeID: g(1), Kind: g(2), Version: g(3), Endpoint: g(4), Priority: atoi(g(6)), MaxSessions: atoi(g(7)), State: g(8)}
	_ = json.Unmarshal([]byte(g(5)), &p.Capabilities)
	p.RegisteredAt, _ = parseTime(g(9))
	p.LastSeenAt, _ = parseTime(g(10))
	_ = json.Unmarshal([]byte(g(11)), &p.Metadata)
	return p, nil
}
func scanSession(res pgclient.Result, row int) (Session, error) {
	g := func(c int) string { v, _ := res.String(row, c); return v }
	s := Session{ID: g(0), ProviderID: g(1), RuntimeKind: g(2), OrganizationID: g(3), UserID: g(4), AppID: g(5), State: g(6), LastError: g(9), AccessScope: g(14)}
	_ = json.Unmarshal([]byte(g(7)), &s.RequiredCapabilities)
	_ = json.Unmarshal([]byte(g(8)), &s.Attachment)
	s.CreatedAt, _ = parseTime(g(10))
	s.UpdatedAt, _ = parseTime(g(11))
	if err := json.Unmarshal([]byte(g(12)), &s.Native); err != nil {
		return Session{}, err
	}
	if err := json.Unmarshal([]byte(g(13)), &s.NativeLifecycle); err != nil {
		return Session{}, err
	}
	return s, nil
}
func parseTime(v string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999-07:00", "2006-01-02 15:04:05-07:00", "2006-01-02 15:04:05.999999-07", "2006-01-02 15:04:05-07"} {
		if t, err := time.Parse(layout, v); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, errors.New("invalid postgres timestamp: " + v)
}
func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	digits := ""
	for v > 0 {
		digits = string(rune('0'+v%10)) + digits
		v /= 10
	}
	return digits
}
func atoi(v string) int {
	n := 0
	sign := 1
	for i, c := range strings.TrimSpace(v) {
		if i == 0 && c == '-' {
			sign = -1
			continue
		}
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n * sign
}

// All Core instances using this Registry database contend on the same lock.
// A dedicated connection prevents deadlocks with registry reads or Core egress callbacks.
func (r *Postgres) LockNativeLifecycle(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !r.lifecycle.TryLock() {
		return nil, ErrLifecycleBusy
	}
	acquired := false
	defer func() {
		if !acquired {
			r.lifecycle.Unlock()
		}
	}()
	c, err := pgclient.OpenDedicatedContext(ctx, r.dsn)
	if err != nil {
		return nil, err
	}
	row, err := c.Query(ctx, `SELECT pg_try_advisory_lock(hashtextextended('nelvi-native-lifecycle', 0))::text`)
	if err != nil {
		c.Close()
		return nil, err
	}
	v, ok := row.String(0, 0)
	if !ok || v != "true" {
		c.Close()
		return nil, ErrLifecycleBusy
	}
	if err := ctx.Err(); err != nil {
		c.Close()
		return nil, err
	}
	acquired = true
	return func() { c.Close(); r.lifecycle.Unlock() }, nil
}

func readScopedNativeQuota(ctx context.Context, c interface {
	Query(context.Context, string, ...any) (pgclient.Result, error)
}, org, user string) (NativeQuotaPolicy, error) {
	rows, err := c.Query(ctx, `SELECT policy::text FROM nelvi_runtime_native_quotas WHERE organization_id=$1 AND user_id=$2`, org, user)
	if err != nil {
		return NativeQuotaPolicy{}, err
	}
	if rows.Rows() == 0 {
		return NativeQuotaPolicy{}, nil
	}
	raw, ok := rows.String(0, 0)
	if !ok {
		return NativeQuotaPolicy{}, errors.New("native quota missing")
	}
	return ParseNativeQuotaPolicy(raw)
}
func (r *Postgres) NativeQuota(ctx context.Context, org, user string) (NativeQuotaPolicy, error) {
	return readScopedNativeQuota(ctx, r.pool, org, user)
}
func (r *Postgres) SetNativeQuota(ctx context.Context, q NativeScopedQuota) error {
	q.Policy = q.Policy.withoutCPURAM()
	if err := q.validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(q.Policy)
	if err != nil {
		return err
	}
	return r.pool.Tx(ctx, func(c *pgclient.Conn) error {
		if err := c.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "nelvi-native-quota:"+q.OrganizationID); err != nil {
			return err
		}
		if !q.Policy.Enabled() {
			return c.Exec(ctx, `DELETE FROM nelvi_runtime_native_quotas WHERE organization_id=$1 AND user_id=$2`, q.OrganizationID, q.UserID)
		}
		return c.Exec(ctx, `INSERT INTO nelvi_runtime_native_quotas(organization_id,user_id,policy) VALUES($1,$2,$3::jsonb) ON CONFLICT(organization_id,user_id) DO UPDATE SET policy=EXCLUDED.policy`, q.OrganizationID, q.UserID, raw)
	})
}
