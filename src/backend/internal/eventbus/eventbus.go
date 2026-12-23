// Package eventbus contains Nelvi's event publication and consumption port.
//
// Delivery semantics are at-least-once for durable consumers: an event is
// acknowledged by advancing the consumer cursor only after its handler
// succeeds. Publishers may safely retry a durable event ID; implementations
// must return the already persisted event instead of duplicating it.
package eventbus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"nelvi/internal/pgclient"
	"nelvi/internal/protocol"
)

// ConsumerOptions controls a durable consumption loop. Group identifies the
// cursor/consumer group. Two consumers using the same group share one cursor;
// callers that need fan-out (for example independent Core nodes) use distinct
// group names.
type ConsumerOptions struct {
	Group        string
	AfterCursor  uint64
	BatchSize    int
	PollInterval time.Duration
}

type Handler func(protocol.Event) error

type Bus interface {
	Publish(context.Context, string, string, any) (protocol.Event, error)
	PublishScoped(context.Context, string, string, string, any) (protocol.Event, error)
	Replay(context.Context, uint64, int) ([]protocol.Event, error)
	Bounds(context.Context) (uint64, uint64, error)
	Consume(context.Context, ConsumerOptions, Handler) error
	Cleanup(context.Context, time.Time, int) (int, error)
	Health(context.Context) error
	Close() error
	Backend() string
}

type Local struct {
	mu       sync.RWMutex
	cursor   uint64
	capacity int
	events   []protocol.Event
	groups   map[string]uint64
	notify   chan struct{}
	closed   bool
}

func NewLocal(capacity int) *Local {
	if capacity <= 0 {
		capacity = 512
	}
	return &Local{capacity: capacity, events: make([]protocol.Event, 0, capacity), groups: map[string]uint64{}, notify: make(chan struct{}, 1)}
}

func (b *Local) Backend() string { return "local" }
func (b *Local) Health(context.Context) error {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return errors.New("local event bus is closed")
	}
	return nil
}
func (b *Local) Close() error {
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
	b.signal()
	return nil
}

func (b *Local) Publish(ctx context.Context, eventID, topic string, data any) (protocol.Event, error) {
	return b.PublishScoped(ctx, eventID, topic, "", data)
}
func (b *Local) PublishScoped(ctx context.Context, eventID, topic, organizationID string, data any) (protocol.Event, error) {
	if err := ctx.Err(); err != nil {
		return protocol.Event{}, err
	}
	topic = strings.TrimSpace(topic)
	if topic == "" {
		return protocol.Event{}, errors.New("event topic is required")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return protocol.Event{}, errors.New("local event bus is closed")
	}
	eventID = strings.TrimSpace(eventID)
	if eventID != "" {
		for _, existing := range b.events {
			if existing.ID == eventID {
				return existing, nil
			}
		}
	}
	b.cursor++
	if eventID == "" {
		eventID = "evt-" + strconv.FormatUint(b.cursor, 36)
	}
	event := protocol.Event{Protocol: protocol.Name, Type: "event", ID: eventID, Cursor: b.cursor, Topic: topic, OrganizationID: strings.TrimSpace(organizationID), Data: data, Time: time.Now().UTC()}
	b.events = append(b.events, event)
	if over := len(b.events) - b.capacity; over > 0 {
		b.events = append([]protocol.Event(nil), b.events[over:]...)
	}
	b.signalLocked()
	return event, nil
}

func (b *Local) Replay(ctx context.Context, after uint64, limit int) ([]protocol.Event, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if limit <= 0 {
		limit = b.capacity
	}
	result := make([]protocol.Event, 0, min(limit, len(b.events)))
	for _, event := range b.events {
		if event.Cursor <= after {
			continue
		}
		result = append(result, event)
		if len(result) >= limit {
			break
		}
	}
	return result, nil
}

func (b *Local) Bounds(ctx context.Context) (uint64, uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if len(b.events) == 0 {
		return 0, 0, nil
	}
	return b.events[0].Cursor, b.events[len(b.events)-1].Cursor, nil
}

func (b *Local) Consume(ctx context.Context, opts ConsumerOptions, handler Handler) error {
	if handler == nil {
		return errors.New("event handler is required")
	}
	opts = normalizeConsumerOptions(opts)
	group := strings.TrimSpace(opts.Group)
	cursor := opts.AfterCursor
	if group != "" {
		b.mu.Lock()
		if existing := b.groups[group]; existing > cursor {
			cursor = existing
		}
		b.mu.Unlock()
	}
	ticker := time.NewTicker(opts.PollInterval)
	defer ticker.Stop()
	for {
		events, err := b.Replay(ctx, cursor, opts.BatchSize)
		if err != nil {
			return err
		}
		if len(events) > 0 {
			for _, event := range events {
				if err := handler(event); err != nil {
					return err
				}
				cursor = event.Cursor
				if group != "" {
					b.mu.Lock()
					if cursor > b.groups[group] {
						b.groups[group] = cursor
					}
					b.mu.Unlock()
				}
			}
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-b.notify:
		case <-ticker.C:
		}
	}
}

func (b *Local) Cleanup(ctx context.Context, before time.Time, max int) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if max <= 0 {
		max = 1000
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	removed := 0
	kept := b.events[:0]
	for _, event := range b.events {
		if removed < max && !event.Time.IsZero() && event.Time.Before(before) {
			removed++
			continue
		}
		kept = append(kept, event)
	}
	b.events = append([]protocol.Event(nil), kept...)
	return removed, nil
}

func (b *Local) signal() { b.mu.Lock(); defer b.mu.Unlock(); b.signalLocked() }
func (b *Local) signalLocked() {
	select {
	case b.notify <- struct{}{}:
	default:
	}
}

type Postgres struct {
	pool      *pgclient.Pool
	closeOnce sync.Once
	closeErr  error
}

func NewPostgres(ctx context.Context, dsn string, poolSize int) (*Postgres, error) {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return nil, errors.New("NELVI_POSTGRES_DSN is required for postgres event bus")
	}
	pool, err := pgclient.OpenPool(dsn, poolSize)
	if err != nil {
		return nil, err
	}
	bus := &Postgres{pool: pool}
	if err := bus.migrate(ctx); err != nil {
		_ = pool.Close()
		return nil, err
	}
	return bus, nil
}

func (b *Postgres) Backend() string { return "postgres" }
func (b *Postgres) Close() error {
	b.closeOnce.Do(func() {
		if b.pool != nil {
			b.closeErr = b.pool.Close()
		}
	})
	return b.closeErr
}
func (b *Postgres) Health(ctx context.Context) error {
	result, err := b.pool.Query(ctx, "SELECT 1")
	if err != nil {
		return err
	}
	if result.Rows() != 1 {
		return errors.New("postgres event bus health query returned no row")
	}
	return nil
}
func (b *Postgres) migrate(ctx context.Context) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS nelvi_events (cursor bigserial PRIMARY KEY, event_id text NOT NULL UNIQUE, topic text NOT NULL, data jsonb NOT NULL, created_at timestamptz NOT NULL DEFAULT now())`,
		`CREATE INDEX IF NOT EXISTS nelvi_events_created_idx ON nelvi_events(created_at)`,
		`ALTER TABLE nelvi_events ADD COLUMN IF NOT EXISTS organization_id text NOT NULL DEFAULT ''`,
		`CREATE INDEX IF NOT EXISTS nelvi_events_org_cursor_idx ON nelvi_events(organization_id,cursor)`,
		`CREATE TABLE IF NOT EXISTS nelvi_event_consumers (group_name text PRIMARY KEY, cursor bigint NOT NULL DEFAULT 0, updated_at timestamptz NOT NULL DEFAULT now())`,
	}
	for _, statement := range statements {
		if err := b.pool.Exec(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

func (b *Postgres) Publish(ctx context.Context, eventID, topic string, data any) (protocol.Event, error) {
	return b.PublishScoped(ctx, eventID, topic, "", data)
}
func (b *Postgres) PublishScoped(ctx context.Context, eventID, topic, organizationID string, data any) (protocol.Event, error) {
	topic = strings.TrimSpace(topic)
	if topic == "" {
		return protocol.Event{}, errors.New("event topic is required")
	}
	eventID = strings.TrimSpace(eventID)
	if eventID == "" {
		eventID = fmt.Sprintf("evt-%d", time.Now().UTC().UnixNano())
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return protocol.Event{}, err
	}
	result, err := b.pool.Query(ctx, `INSERT INTO nelvi_events(event_id,topic,organization_id,data) VALUES($1,$2,$3,$4::jsonb) ON CONFLICT(event_id) DO UPDATE SET event_id=EXCLUDED.event_id RETURNING cursor::text,event_id,topic,organization_id,data::text,extract(epoch from created_at)::text`, eventID, topic, strings.TrimSpace(organizationID), raw)
	if err != nil {
		return protocol.Event{}, err
	}
	return scanPostgresEvent(result, 0)
}

func (b *Postgres) Replay(ctx context.Context, after uint64, limit int) ([]protocol.Event, error) {
	if limit <= 0 {
		limit = 512
	}
	if limit > 10000 {
		limit = 10000
	}
	result, err := b.pool.Query(ctx, `SELECT cursor::text,event_id,topic,organization_id,data::text,extract(epoch from created_at)::text FROM nelvi_events WHERE cursor>$1 ORDER BY cursor ASC LIMIT $2`, after, limit)
	if err != nil {
		return nil, err
	}
	events := make([]protocol.Event, 0, result.Rows())
	for i := 0; i < result.Rows(); i++ {
		event, err := scanPostgresEvent(result, i)
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, nil
}

func (b *Postgres) Bounds(ctx context.Context) (uint64, uint64, error) {
	result, err := b.pool.Query(ctx, `SELECT COALESCE(MIN(cursor),0)::text,COALESCE(MAX(cursor),0)::text FROM nelvi_events`)
	if err != nil {
		return 0, 0, err
	}
	firstS, _ := result.String(0, 0)
	lastS, _ := result.String(0, 1)
	first, _ := strconv.ParseUint(firstS, 10, 64)
	last, _ := strconv.ParseUint(lastS, 10, 64)
	return first, last, nil
}

func (b *Postgres) Consume(ctx context.Context, opts ConsumerOptions, handler Handler) error {
	if handler == nil {
		return errors.New("event handler is required")
	}
	opts = normalizeConsumerOptions(opts)
	group := strings.TrimSpace(opts.Group)
	if group == "" {
		return errors.New("postgres event consumers require a group")
	}
	if err := b.pool.Exec(ctx, `INSERT INTO nelvi_event_consumers(group_name,cursor) VALUES($1,$2) ON CONFLICT(group_name) DO NOTHING`, group, opts.AfterCursor); err != nil {
		return err
	}
	ticker := time.NewTicker(opts.PollInterval)
	defer ticker.Stop()
	for {
		processed, err := b.consumeBatch(ctx, group, opts.BatchSize, handler)
		if err != nil {
			return err
		}
		if processed > 0 {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (b *Postgres) consumeBatch(ctx context.Context, group string, batch int, handler Handler) (int, error) {
	conn, err := b.pool.Acquire(ctx)
	if err != nil {
		return 0, err
	}
	defer b.pool.Release(conn)
	// A transaction-scoped advisory lock makes same-name consumers a true
	// competing consumer group while different groups still receive fan-out.
	if err := conn.Exec(ctx, "BEGIN"); err != nil {
		return 0, err
	}
	rollback := true
	defer func() {
		if rollback {
			conn.Rollback()
		}
	}()
	if _, err := conn.Query(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "nelvi-event-consumer:"+group); err != nil {
		return 0, err
	}
	state, err := conn.Query(ctx, `SELECT cursor::text FROM nelvi_event_consumers WHERE group_name=$1 FOR UPDATE`, group)
	if err != nil {
		return 0, err
	}
	cursor := uint64(0)
	if state.Rows() > 0 {
		raw, _ := state.String(0, 0)
		cursor, _ = strconv.ParseUint(raw, 10, 64)
	}
	rows, err := conn.Query(ctx, `SELECT cursor::text,event_id,topic,organization_id,data::text,extract(epoch from created_at)::text FROM nelvi_events WHERE cursor>$1 ORDER BY cursor ASC LIMIT $2`, cursor, batch)
	if err != nil {
		return 0, err
	}
	processed := 0
	for i := 0; i < rows.Rows(); i++ {
		event, err := scanPostgresEvent(rows, i)
		if err != nil {
			return processed, err
		}
		if err := handler(event); err != nil {
			return processed, err
		}
		cursor = event.Cursor
		processed++
	}
	if processed > 0 {
		if err := conn.Exec(ctx, `UPDATE nelvi_event_consumers SET cursor=$2,updated_at=now() WHERE group_name=$1`, group, cursor); err != nil {
			return processed, err
		}
	}
	if err := conn.Exec(ctx, "COMMIT"); err != nil {
		return processed, err
	}
	rollback = false
	return processed, nil
}

func (b *Postgres) Cleanup(ctx context.Context, before time.Time, max int) (int, error) {
	if max <= 0 {
		max = 1000
	}
	if err := b.pool.Exec(ctx, `DELETE FROM nelvi_event_consumers WHERE updated_at<$1`, before.UTC().Format(time.RFC3339Nano)); err != nil {
		return 0, err
	}
	result, err := b.pool.Query(ctx, `WITH doomed AS (SELECT cursor FROM nelvi_events WHERE created_at<$1 ORDER BY cursor ASC LIMIT $2) DELETE FROM nelvi_events e USING doomed d WHERE e.cursor=d.cursor RETURNING e.cursor::text`, before.UTC().Format(time.RFC3339Nano), max)
	if err != nil {
		return 0, err
	}
	return result.Rows(), nil
}

func scanPostgresEvent(result pgclient.Result, row int) (protocol.Event, error) {
	cursorS, _ := result.String(row, 0)
	cursor, err := strconv.ParseUint(cursorS, 10, 64)
	if err != nil {
		return protocol.Event{}, err
	}
	id, _ := result.String(row, 1)
	topic, _ := result.String(row, 2)
	organizationID, _ := result.String(row, 3)
	dataS, _ := result.String(row, 4)
	timeS, _ := result.String(row, 5)
	var data any
	if err := json.Unmarshal([]byte(dataS), &data); err != nil {
		return protocol.Event{}, err
	}
	epoch, err := strconv.ParseFloat(timeS, 64)
	if err != nil {
		return protocol.Event{}, err
	}
	seconds := int64(epoch)
	nanos := int64((epoch - float64(seconds)) * float64(time.Second))
	created := time.Unix(seconds, nanos).UTC()
	return protocol.Event{Protocol: protocol.Name, Type: "event", ID: id, Cursor: cursor, Topic: topic, OrganizationID: organizationID, Data: data, Time: created}, nil
}

func normalizeConsumerOptions(opts ConsumerOptions) ConsumerOptions {
	if opts.BatchSize <= 0 {
		opts.BatchSize = 128
	}
	if opts.BatchSize > 1000 {
		opts.BatchSize = 1000
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = 250 * time.Millisecond
	}
	return opts
}
