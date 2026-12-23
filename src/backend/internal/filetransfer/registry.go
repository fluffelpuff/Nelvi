package filetransfer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"nelvi/internal/pgclient"
)

// WorkspaceAuthority is copied from an authenticated Core connection or an
// authorized system surface. It is persisted with the existing opaque ticket.
type WorkspaceAuthority struct {
	Kind                 string   `json:"kind"`
	Host                 string   `json:"host"`
	SessionID            string   `json:"sessionId"`
	UserID               string   `json:"userId"`
	OrganizationID       string   `json:"organizationId"`
	DelegatedPermissions []string `json:"delegatedPermissions,omitempty"`
	DelegatedAccessScope string   `json:"delegatedAccessScope,omitempty"`
}

type Ticket struct {
	Workspace        *WorkspaceAuthority `json:"workspace,omitempty"`
	ServiceOnly      bool                `json:"serviceOnly,omitempty"`
	ExternalSourceID string              `json:"externalSourceId,omitempty"`
	ExternalPath     string              `json:"externalPath,omitempty"`
	Kind             string              `json:"kind"`
	UserID           string              `json:"userId"`
	OrganizationID   string              `json:"organizationId,omitempty"`
	OwnerUsername    string              `json:"ownerUsername,omitempty"`
	ExpiresAt        time.Time           `json:"expiresAt"`
	Scope            string              `json:"scope,omitempty"`
	Path             string              `json:"path,omitempty"`
	ParentPath       string              `json:"parentPath,omitempty"`
	Name             string              `json:"name,omitempty"`
	BundleID         string              `json:"bundleId,omitempty"`
	AddonID          string              `json:"addonId,omitempty"`
	Temporary        bool                `json:"temporary,omitempty"`
	ExpectedSize     int64               `json:"expectedSize,omitempty"`
	ExpectedSHA256   string              `json:"expectedSha256,omitempty"`
	Overwrite        bool                `json:"overwrite,omitempty"`
	ReplaceFileID    string              `json:"replaceFileId,omitempty"`
	ReservationID    string              `json:"reservationId,omitempty"`
	DelegationID     string              `json:"delegationId,omitempty"`
	ExpectedVersion  int                 `json:"expectedVersion,omitempty"`
	ShareWriterID    string              `json:"shareWriterId,omitempty"`
	FileID           string              `json:"fileId,omitempty"`
	Version          int                 `json:"version,omitempty"`
	BlobKey          string              `json:"blobKey,omitempty"`
	MIME             string              `json:"mime,omitempty"`
	Size             int64               `json:"size,omitempty"`
}

type Registry interface {
	Put(context.Context, Ticket) (string, error)
	TakeUpload(context.Context, string) (Ticket, bool, error)
	GetDownload(context.Context, string) (Ticket, bool, error)
	Cleanup(context.Context, time.Time) (int, error)
	Health(context.Context) error
	Backend() string
	Close() error
}

type Local struct {
	mu      sync.Mutex
	tickets map[string]Ticket
}

func NewLocal() *Local                        { return &Local{tickets: map[string]Ticket{}} }
func (r *Local) Backend() string              { return "local" }
func (r *Local) Close() error                 { return nil }
func (r *Local) Health(context.Context) error { return nil }
func (r *Local) Put(_ context.Context, t Ticket) (string, error) {
	token, err := newToken()
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	r.tickets[token] = t
	r.mu.Unlock()
	return token, nil
}
func (r *Local) TakeUpload(_ context.Context, token string) (Ticket, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, ok := r.tickets[token]
	if !ok || t.Kind != "upload" || !t.ExpiresAt.After(time.Now().UTC()) {
		delete(r.tickets, token)
		return Ticket{}, false, nil
	}
	delete(r.tickets, token)
	return t, true, nil
}
func (r *Local) GetDownload(_ context.Context, token string) (Ticket, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, ok := r.tickets[token]
	if !ok || t.Kind != "download" || !t.ExpiresAt.After(time.Now().UTC()) {
		delete(r.tickets, token)
		return Ticket{}, false, nil
	}
	return t, true, nil
}
func (r *Local) Cleanup(_ context.Context, before time.Time) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for k, t := range r.tickets {
		if t.ExpiresAt.Before(before) || t.ExpiresAt.Equal(before) {
			delete(r.tickets, k)
			n++
		}
	}
	return n, nil
}

type Postgres struct{ pool *pgclient.Pool }

func NewPostgres(ctx context.Context, dsn string, poolSize int) (*Postgres, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, errors.New("NELVI_POSTGRES_DSN is required for postgres file transfers")
	}
	pool, err := pgclient.OpenPool(dsn, poolSize)
	if err != nil {
		return nil, err
	}
	r := &Postgres{pool: pool}
	if err := r.migrate(ctx); err != nil {
		_ = pool.Close()
		return nil, err
	}
	return r, nil
}
func (r *Postgres) Backend() string { return "postgres" }
func (r *Postgres) Close() error    { return r.pool.Close() }
func (r *Postgres) migrate(ctx context.Context) error {
	return r.pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS nelvi_file_transfers (token_hash text PRIMARY KEY, kind text NOT NULL, expires_at timestamptz NOT NULL, payload jsonb NOT NULL, created_at timestamptz NOT NULL DEFAULT now())`)
}
func (r *Postgres) Health(ctx context.Context) error {
	v, err := r.pool.Query(ctx, "SELECT 1")
	if err != nil {
		return err
	}
	if v.Rows() != 1 {
		return errors.New("postgres file transfer health query returned no row")
	}
	return nil
}
func (r *Postgres) Put(ctx context.Context, t Ticket) (string, error) {
	token, err := newToken()
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(t)
	if err != nil {
		return "", err
	}
	if err := r.pool.Exec(ctx, `INSERT INTO nelvi_file_transfers(token_hash,kind,expires_at,payload) VALUES($1,$2,$3,$4::jsonb)`, hashToken(token), t.Kind, t.ExpiresAt.UTC().Format(time.RFC3339Nano), raw); err != nil {
		return "", err
	}
	return token, nil
}
func (r *Postgres) TakeUpload(ctx context.Context, token string) (Ticket, bool, error) {
	result, err := r.pool.Query(ctx, `DELETE FROM nelvi_file_transfers WHERE token_hash=$1 AND kind='upload' AND expires_at>now() RETURNING payload::text`, hashToken(token))
	return scan(result, err)
}
func (r *Postgres) GetDownload(ctx context.Context, token string) (Ticket, bool, error) {
	result, err := r.pool.Query(ctx, `SELECT payload::text FROM nelvi_file_transfers WHERE token_hash=$1 AND kind='download' AND expires_at>now()`, hashToken(token))
	return scan(result, err)
}
func (r *Postgres) Cleanup(ctx context.Context, before time.Time) (int, error) {
	result, err := r.pool.Query(ctx, `DELETE FROM nelvi_file_transfers WHERE expires_at <= $1 RETURNING token_hash`, before.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return 0, err
	}
	return result.Rows(), nil
}
func scan(result pgclient.Result, err error) (Ticket, bool, error) {
	if err != nil {
		return Ticket{}, false, err
	}
	if result.Rows() == 0 {
		return Ticket{}, false, nil
	}
	raw, ok := result.Bytes(0, 0)
	if !ok {
		return Ticket{}, false, errors.New("file transfer payload is null")
	}
	var t Ticket
	if err := json.Unmarshal(raw, &t); err != nil {
		return Ticket{}, false, err
	}
	return t, true, nil
}
func newToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return "nft1." + hex.EncodeToString(raw), nil
}
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return hex.EncodeToString(sum[:])
}
