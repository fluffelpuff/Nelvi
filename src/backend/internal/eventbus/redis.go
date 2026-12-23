package eventbus

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"nelvi/internal/protocol"
	"nelvi/internal/redisclient"
)

type RedisOptions struct {
	URL       string
	Prefix    string
	PoolSize  int
	Timeout   time.Duration
	ClaimIdle time.Duration
}

type Redis struct {
	pool      *redisclient.Pool
	stream    string
	ids       string
	cursor    string
	claimIdle time.Duration
}

func NewRedis(opts RedisOptions) (*Redis, error) {
	prefix := strings.Trim(strings.TrimSpace(opts.Prefix), ":")
	if prefix == "" {
		prefix = "nelvi"
	}
	if opts.ClaimIdle <= 0 {
		opts.ClaimIdle = 30 * time.Second
	}
	pool, err := redisclient.Open(redisclient.Options{URL: opts.URL, PoolSize: opts.PoolSize, Timeout: opts.Timeout})
	if err != nil {
		return nil, err
	}
	b := &Redis{pool: pool, stream: prefix + ":events", ids: prefix + ":event-ids", cursor: prefix + ":event-cursor", claimIdle: opts.ClaimIdle}
	if err := b.Health(context.Background()); err != nil {
		_ = pool.Close()
		return nil, err
	}
	if err := b.ensureCursor(context.Background()); err != nil {
		_ = pool.Close()
		return nil, err
	}
	return b, nil
}
func (b *Redis) ensureCursor(ctx context.Context) error {
	v, err := b.pool.Command(ctx, "XREVRANGE", b.stream, "+", "-", "COUNT", "1")
	if err != nil {
		return err
	}
	events, err := parseRedisStreamEntries(v)
	if err != nil {
		return err
	}
	if len(events) == 0 {
		return nil
	}
	script := `local current=tonumber(redis.call('GET',KEYS[1]) or '0'); local wanted=tonumber(ARGV[1]); if wanted>current then redis.call('SET',KEYS[1],ARGV[1]); return wanted end; return current`
	_, err = b.pool.Command(ctx, "EVAL", script, "1", b.cursor, strconv.FormatUint(events[0].Cursor, 10))
	return err
}

func (b *Redis) Backend() string                  { return "redis" }
func (b *Redis) Close() error                     { return b.pool.Close() }
func (b *Redis) Health(ctx context.Context) error { return b.pool.Health(ctx) }
func (b *Redis) Publish(ctx context.Context, eventID, topic string, data any) (protocol.Event, error) {
	return b.PublishScoped(ctx, eventID, topic, "", data)
}
func (b *Redis) PublishScoped(ctx context.Context, eventID, topic, organizationID string, data any) (protocol.Event, error) {
	topic = strings.TrimSpace(topic)
	if topic == "" {
		return protocol.Event{}, errors.New("event topic is required")
	}
	eventID = strings.TrimSpace(eventID)
	if eventID == "" {
		var raw [8]byte
		_, _ = rand.Read(raw[:])
		eventID = fmt.Sprintf("evt-%d-%s", time.Now().UTC().UnixNano(), hex.EncodeToString(raw[:]))
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return protocol.Event{}, err
	}
	created := time.Now().UTC()
	script := `local existing=redis.call('HGET',KEYS[2],ARGV[1]); if existing then return existing end; local c=redis.call('INCR',KEYS[3]); local id=tostring(c)..'-0'; redis.call('XADD',KEYS[1],id,'eventId',ARGV[1],'topic',ARGV[2],'organizationId',ARGV[3],'data',ARGV[4],'time',ARGV[5]); redis.call('HSET',KEYS[2],ARGV[1],id); return id`
	v, err := b.pool.Command(ctx, "EVAL", script, "3", b.stream, b.ids, b.cursor, eventID, topic, strings.TrimSpace(organizationID), string(payload), created.Format(time.RFC3339Nano))
	if err != nil {
		return protocol.Event{}, err
	}
	id, ok := v.Text()
	if !ok || id == "" {
		return protocol.Event{}, errors.New("redis event publish returned no stream id")
	}
	rows, err := b.pool.Command(ctx, "XRANGE", b.stream, id, id, "COUNT", "1")
	if err != nil {
		return protocol.Event{}, err
	}
	events, err := parseRedisStreamEntries(rows)
	if err != nil {
		return protocol.Event{}, err
	}
	if len(events) != 1 {
		return protocol.Event{}, errors.New("redis event publish could not read persisted event")
	}
	return events[0], nil
}
func (b *Redis) Replay(ctx context.Context, after uint64, limit int) ([]protocol.Event, error) {
	if limit <= 0 {
		limit = 512
	}
	if limit > 10000 {
		limit = 10000
	}
	start := "-"
	if after > 0 {
		start = "(" + strconv.FormatUint(after, 10) + "-0"
	}
	v, err := b.pool.Command(ctx, "XRANGE", b.stream, start, "+", "COUNT", strconv.Itoa(limit))
	if err != nil {
		return nil, err
	}
	return parseRedisStreamEntries(v)
}
func (b *Redis) Bounds(ctx context.Context) (uint64, uint64, error) {
	firstV, err := b.pool.Command(ctx, "XRANGE", b.stream, "-", "+", "COUNT", "1")
	if err != nil {
		return 0, 0, err
	}
	lastV, err := b.pool.Command(ctx, "XREVRANGE", b.stream, "+", "-", "COUNT", "1")
	if err != nil {
		return 0, 0, err
	}
	first, err := parseRedisStreamEntries(firstV)
	if err != nil {
		return 0, 0, err
	}
	last, err := parseRedisStreamEntries(lastV)
	if err != nil {
		return 0, 0, err
	}
	if len(first) == 0 || len(last) == 0 {
		return 0, 0, nil
	}
	return first[0].Cursor, last[0].Cursor, nil
}
func (b *Redis) Consume(ctx context.Context, opts ConsumerOptions, handler Handler) error {
	if handler == nil {
		return errors.New("event handler is required")
	}
	opts = normalizeConsumerOptions(opts)
	group := strings.TrimSpace(opts.Group)
	if group == "" {
		return errors.New("redis event consumers require a group")
	}
	start := "0-0"
	if opts.AfterCursor > 0 {
		start = strconv.FormatUint(opts.AfterCursor, 10) + "-0"
	}
	if _, err := b.pool.Command(ctx, "XGROUP", "CREATE", b.stream, group, start, "MKSTREAM"); err != nil && !strings.Contains(err.Error(), "BUSYGROUP") {
		return err
	}
	consumer := redisConsumerName(group)
	claimInterval := redisAutoClaimInterval(b.claimIdle)
	nextClaimAt := time.Time{}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		// Recovery is maintenance, not part of the hot read path. XAUTOCLAIM used
		// to run before every XREADGROUP and caused a Redis busy loop while idle.
		now := time.Now()
		if nextClaimAt.IsZero() || !now.Before(nextClaimAt) {
			claimed, err := b.autoClaim(ctx, group, consumer, opts.BatchSize)
			if err != nil {
				return err
			}
			nextClaimAt = now.Add(claimInterval)
			if len(claimed) > 0 {
				if err := b.handleAndAck(ctx, group, handler, claimed); err != nil {
					return err
				}
				continue
			}
		}

		// Redis Streams can sleep until data arrives. A lower bound avoids
		// turning a legacy sub-second poll interval into needless round-trips;
		// an arriving event still wakes XREADGROUP immediately.
		block := redisConsumerBlock(opts.PollInterval)
		v, err := b.pool.Command(ctx, "XREADGROUP", "GROUP", group, consumer, "COUNT", strconv.Itoa(opts.BatchSize), "BLOCK", strconv.FormatInt(block.Milliseconds(), 10), "STREAMS", b.stream, ">")
		if err != nil {
			return err
		}
		entries, err := parseXRead(v)
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			continue
		}
		if err := b.handleAndAck(ctx, group, handler, entries); err != nil {
			return err
		}
	}
}

func redisConsumerBlock(requested time.Duration) time.Duration {
	// Keep the block below the default Redis socket timeout (5 s). The value is
	// only an idle wake-up bound; stream messages are delivered immediately.
	if requested < 2*time.Second {
		return 2 * time.Second
	}
	if requested > 4*time.Second {
		return 4 * time.Second
	}
	return requested
}

func redisAutoClaimInterval(claimIdle time.Duration) time.Duration {
	if claimIdle <= 0 {
		claimIdle = 30 * time.Second
	}
	if claimIdle < 5*time.Second {
		return 5 * time.Second
	}
	if claimIdle > 30*time.Second {
		return 30 * time.Second
	}
	return claimIdle
}

func redisConsumerName(group string) string {
	var raw [6]byte
	_, _ = rand.Read(raw[:])
	return strings.ReplaceAll(group, " ", "-") + "-" + hex.EncodeToString(raw[:])
}
func (b *Redis) autoClaim(ctx context.Context, group, consumer string, batch int) ([]protocol.Event, error) {
	idle := b.claimIdle
	if idle <= 0 {
		idle = 30 * time.Second
	}
	v, err := b.pool.Command(ctx, "XAUTOCLAIM", b.stream, group, consumer, strconv.FormatInt(idle.Milliseconds(), 10), "0-0", "COUNT", strconv.Itoa(batch))
	if err != nil {
		return nil, err
	}
	if v.Type == redisclient.ReplyNil {
		return nil, nil
	}
	if v.Type != redisclient.ReplyArray || len(v.Array) < 2 {
		return nil, nil
	}
	return parseRedisStreamEntries(v.Array[1])
}
func (b *Redis) handleAndAck(ctx context.Context, group string, handler Handler, events []protocol.Event) error {
	for _, event := range events {
		if err := handler(event); err != nil {
			return err
		}
		if _, err := b.pool.Command(ctx, "XACK", b.stream, group, strconv.FormatUint(event.Cursor, 10)+"-0"); err != nil {
			return err
		}
	}
	return nil
}
func (b *Redis) Cleanup(ctx context.Context, before time.Time, max int) (int, error) {
	if max <= 0 {
		max = 1000
	}
	v, err := b.pool.Command(ctx, "XRANGE", b.stream, "-", "+", "COUNT", strconv.Itoa(max))
	if err != nil {
		return 0, err
	}
	events, err := parseRedisStreamEntries(v)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, event := range events {
		if event.Time.IsZero() || !event.Time.Before(before) {
			break
		}
		id := strconv.FormatUint(event.Cursor, 10) + "-0"
		if _, err := b.pool.Command(ctx, "XDEL", b.stream, id); err != nil {
			return removed, err
		}
		if event.ID != "" {
			_, _ = b.pool.Command(ctx, "HDEL", b.ids, event.ID)
		}
		removed++
	}
	return removed, nil
}
func parseXRead(v redisclient.Value) ([]protocol.Event, error) {
	if v.Type == redisclient.ReplyNil {
		return nil, nil
	}
	if v.Type != redisclient.ReplyArray {
		return nil, errors.New("redis XREADGROUP returned non-array")
	}
	out := []protocol.Event{}
	for _, stream := range v.Array {
		if stream.Type != redisclient.ReplyArray || len(stream.Array) < 2 {
			continue
		}
		events, err := parseRedisStreamEntries(stream.Array[1])
		if err != nil {
			return nil, err
		}
		out = append(out, events...)
	}
	return out, nil
}
func parseRedisStreamEntries(v redisclient.Value) ([]protocol.Event, error) {
	if v.Type == redisclient.ReplyNil {
		return nil, nil
	}
	if v.Type != redisclient.ReplyArray {
		return nil, errors.New("redis stream reply is not an array")
	}
	result := make([]protocol.Event, 0, len(v.Array))
	for _, entry := range v.Array {
		if entry.Type != redisclient.ReplyArray || len(entry.Array) < 2 {
			continue
		}
		id, _ := entry.Array[0].Text()
		fields := entry.Array[1]
		if fields.Type != redisclient.ReplyArray {
			continue
		}
		values := map[string]string{}
		for i := 0; i+1 < len(fields.Array); i += 2 {
			k, _ := fields.Array[i].Text()
			val, _ := fields.Array[i+1].Text()
			values[k] = val
		}
		cursor, err := parseRedisStreamCursor(id)
		if err != nil {
			return nil, err
		}
		var data any
		if raw := values["data"]; raw != "" {
			if err := json.Unmarshal([]byte(raw), &data); err != nil {
				return nil, err
			}
		}
		created, _ := time.Parse(time.RFC3339Nano, values["time"])
		result = append(result, protocol.Event{Protocol: protocol.Name, Type: "event", ID: values["eventId"], Cursor: cursor, Topic: values["topic"], OrganizationID: values["organizationId"], Data: data, Time: created.UTC()})
	}
	return result, nil
}
func parseRedisStreamCursor(id string) (uint64, error) {
	part := id
	if i := strings.IndexByte(id, '-'); i >= 0 {
		part = id[:i]
	}
	n, err := strconv.ParseUint(part, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("redis stream id %q: %w", id, err)
	}
	return n, nil
}
