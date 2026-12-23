package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"nelvi/internal/pgclient"
)

const (
	NodeCore        = "core"
	NodeCompose     = "compose"
	NodeFileService = "file-service"
	NodeWorker      = "worker"
	NodeAppRuntime  = "app-runtime"
	NodeSSHRuntime  = "ssh-runtime"
)

type Node struct {
	ID           string         `json:"id"`
	Kind         string         `json:"kind"`
	Version      string         `json:"version"`
	Address      string         `json:"address,omitempty"`
	StartedAt    time.Time      `json:"startedAt"`
	LastSeenAt   time.Time      `json:"lastSeenAt"`
	Capabilities []string       `json:"capabilities,omitempty"`
	Metadata     map[string]any `json:"metadata,omitempty"`
}

type Registry interface {
	Heartbeat(context.Context, Node) error
	List(context.Context, time.Time) ([]Node, error)
	Remove(context.Context, string) error
	Cleanup(context.Context, time.Time) (int, error)
	Health(context.Context) error
	Backend() string
	Close() error
}

type Local struct {
	mu    sync.Mutex
	nodes map[string]Node
}

func NewLocal() *Local                        { return &Local{nodes: map[string]Node{}} }
func (r *Local) Backend() string              { return "local" }
func (r *Local) Close() error                 { return nil }
func (r *Local) Health(context.Context) error { return nil }
func (r *Local) Heartbeat(_ context.Context, node Node) error {
	node = normalizeNode(node)
	if node.ID == "" {
		return errors.New("node id is required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if previous, ok := r.nodes[node.ID]; ok && node.StartedAt.IsZero() {
		node.StartedAt = previous.StartedAt
	}
	r.nodes[node.ID] = node
	return nil
}
func (r *Local) List(_ context.Context, activeAfter time.Time) ([]Node, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Node, 0, len(r.nodes))
	for _, node := range r.nodes {
		if activeAfter.IsZero() || node.LastSeenAt.After(activeAfter) || node.LastSeenAt.Equal(activeAfter) {
			out = append(out, cloneNode(node))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
func (r *Local) Remove(_ context.Context, id string) error {
	r.mu.Lock()
	delete(r.nodes, strings.TrimSpace(id))
	r.mu.Unlock()
	return nil
}
func (r *Local) Cleanup(_ context.Context, before time.Time) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for id, node := range r.nodes {
		if node.LastSeenAt.Before(before) {
			delete(r.nodes, id)
			n++
		}
	}
	return n, nil
}

type Postgres struct{ pool *pgclient.Pool }

func NewPostgres(ctx context.Context, dsn string, poolSize int) (*Postgres, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, errors.New("NELVI_POSTGRES_DSN is required for postgres cluster registry")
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
	return r.pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS nelvi_nodes (node_id text PRIMARY KEY, kind text NOT NULL, version text NOT NULL, address text NOT NULL DEFAULT '', started_at timestamptz NOT NULL, last_seen_at timestamptz NOT NULL, capabilities jsonb NOT NULL DEFAULT '[]'::jsonb, metadata jsonb NOT NULL DEFAULT '{}'::jsonb)`)
}
func (r *Postgres) Health(ctx context.Context) error {
	result, err := r.pool.Query(ctx, "SELECT 1")
	if err != nil {
		return err
	}
	if result.Rows() != 1 {
		return errors.New("postgres cluster registry health query returned no row")
	}
	return nil
}
func (r *Postgres) Heartbeat(ctx context.Context, node Node) error {
	node = normalizeNode(node)
	if node.ID == "" {
		return errors.New("node id is required")
	}
	caps, _ := json.Marshal(node.Capabilities)
	meta, _ := json.Marshal(node.Metadata)
	return r.pool.Exec(ctx, `INSERT INTO nelvi_nodes(node_id,kind,version,address,started_at,last_seen_at,capabilities,metadata) VALUES($1,$2,$3,$4,$5,$6,$7::jsonb,$8::jsonb) ON CONFLICT(node_id) DO UPDATE SET kind=EXCLUDED.kind,version=EXCLUDED.version,address=EXCLUDED.address,started_at=EXCLUDED.started_at,last_seen_at=EXCLUDED.last_seen_at,capabilities=EXCLUDED.capabilities,metadata=EXCLUDED.metadata`, node.ID, node.Kind, node.Version, node.Address, node.StartedAt.Format(time.RFC3339Nano), node.LastSeenAt.Format(time.RFC3339Nano), caps, meta)
}
func (r *Postgres) List(ctx context.Context, activeAfter time.Time) ([]Node, error) {
	query := `SELECT node_id,kind,version,address,started_at::text,last_seen_at::text,capabilities::text,metadata::text FROM nelvi_nodes`
	args := []any{}
	if !activeAfter.IsZero() {
		query += ` WHERE last_seen_at >= $1`
		args = append(args, activeAfter.Format(time.RFC3339Nano))
	}
	query += ` ORDER BY node_id ASC`
	result, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	out := make([]Node, 0, result.Rows())
	for i := 0; i < result.Rows(); i++ {
		node, err := scanNode(result, i)
		if err != nil {
			return nil, err
		}
		out = append(out, node)
	}
	return out, nil
}
func (r *Postgres) Remove(ctx context.Context, id string) error {
	return r.pool.Exec(ctx, `DELETE FROM nelvi_nodes WHERE node_id=$1`, strings.TrimSpace(id))
}
func (r *Postgres) Cleanup(ctx context.Context, before time.Time) (int, error) {
	result, err := r.pool.Query(ctx, `DELETE FROM nelvi_nodes WHERE last_seen_at < $1 RETURNING node_id`, before.Format(time.RFC3339Nano))
	if err != nil {
		return 0, err
	}
	return result.Rows(), nil
}
func scanNode(result pgclient.Result, row int) (Node, error) {
	get := func(col int) string { v, _ := result.String(row, col); return v }
	started, err := parsePostgresTime(get(4))
	if err != nil {
		return Node{}, err
	}
	seen, err := parsePostgresTime(get(5))
	if err != nil {
		return Node{}, err
	}
	n := Node{ID: get(0), Kind: get(1), Version: get(2), Address: get(3), StartedAt: started, LastSeenAt: seen}
	_ = json.Unmarshal([]byte(get(6)), &n.Capabilities)
	_ = json.Unmarshal([]byte(get(7)), &n.Metadata)
	return n, nil
}

func parsePostgresTime(value string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999-07:00", "2006-01-02 15:04:05-07:00", "2006-01-02 15:04:05.999999-07", "2006-01-02 15:04:05-07"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, errors.New("invalid postgres timestamp: " + value)
}
func normalizeNode(n Node) Node {
	n.ID = strings.TrimSpace(n.ID)
	n.Kind = strings.TrimSpace(n.Kind)
	if n.Kind == "" {
		n.Kind = NodeCore
	}
	n.Version = strings.TrimSpace(n.Version)
	n.Address = strings.TrimSpace(n.Address)
	if n.StartedAt.IsZero() {
		n.StartedAt = time.Now().UTC()
	}
	if n.LastSeenAt.IsZero() {
		n.LastSeenAt = time.Now().UTC()
	}
	n.StartedAt = n.StartedAt.UTC()
	n.LastSeenAt = n.LastSeenAt.UTC()
	n.Capabilities = append([]string(nil), n.Capabilities...)
	sort.Strings(n.Capabilities)
	if n.Metadata == nil {
		n.Metadata = map[string]any{}
	}
	return n
}
func cloneNode(n Node) Node {
	n.Capabilities = append([]string(nil), n.Capabilities...)
	if n.Metadata != nil {
		raw, _ := json.Marshal(n.Metadata)
		_ = json.Unmarshal(raw, &n.Metadata)
	}
	return n
}
