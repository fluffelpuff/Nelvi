package lockservice

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"nelvi/internal/redisclient"
	"nelvi/internal/statebackend"
)

type RedisOptions struct {
	URL           string
	Prefix        string
	PoolSize      int
	Timeout       time.Duration
	TTL           time.Duration
	RetryInterval time.Duration
}

type Redis struct {
	pool   *redisclient.Pool
	prefix string
	ttl    time.Duration
	retry  time.Duration
}

func NewRedis(opts RedisOptions) (*Redis, error) {
	prefix := strings.Trim(strings.TrimSpace(opts.Prefix), ":")
	if prefix == "" {
		prefix = "nelvi"
	}
	if opts.TTL < 3*time.Second {
		opts.TTL = 30 * time.Second
	}
	if opts.RetryInterval <= 0 {
		opts.RetryInterval = 100 * time.Millisecond
	}
	pool, err := redisclient.Open(redisclient.Options{URL: opts.URL, PoolSize: opts.PoolSize, Timeout: opts.Timeout})
	if err != nil {
		return nil, err
	}
	r := &Redis{pool: pool, prefix: prefix, ttl: opts.TTL, retry: opts.RetryInterval}
	if err := r.Health(context.Background()); err != nil {
		_ = pool.Close()
		return nil, err
	}
	return r, nil
}
func (r *Redis) Backend() string                  { return "redis" }
func (r *Redis) Health(ctx context.Context) error { return r.pool.Health(ctx) }
func (r *Redis) Close() error                     { return r.pool.Close() }
func (r *Redis) Acquire(parent context.Context, key string) (Guard, error) {
	ctx, cancel := context.WithTimeout(parent, AcquireTimeout)
	defer cancel()
	key = r.prefix + ":lock:" + strings.TrimSpace(key)
	token, err := randomLockToken()
	if err != nil {
		return nil, statebackend.LockUnavailable(err)
	}
	ttlMs := fmt.Sprint(r.ttl.Milliseconds())
	release := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = r.pool.Command(ctx, "EVAL", `if redis.call('GET',KEYS[1]) == ARGV[1] then return redis.call('DEL',KEYS[1]) else return 0 end`, "1", key, token)
	}
	for {
		started := time.Now()
		v, err := r.pool.Command(ctx, "SET", key, token, "NX", "PX", ttlMs)
		if err != nil {
			release()
			return nil, statebackend.LockUnavailable(fmt.Errorf("redis lock acquire: %w", err))
		}
		if text, ok := v.Text(); ok && strings.EqualFold(text, "OK") {
			if ctx.Err() != nil || time.Since(started) >= r.ttl/3 {
				release()
				return nil, statebackend.LockUnavailable(fmt.Errorf("redis lock acquisition exceeded safe lease window"))
			}
			break
		}
		timer := time.NewTimer(r.retry)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, statebackend.LockUnavailable(ContextError(ctx))
		case <-timer.C:
		}
	}
	return NewGuard(parent, release, r.ttl/3, func(ctx context.Context) error {
		v, err := r.pool.Command(ctx, "EVAL", `if redis.call('GET',KEYS[1]) == ARGV[1] then return redis.call('PEXPIRE',KEYS[1],ARGV[2]) else return 0 end`, "1", key, token, ttlMs)
		if err != nil {
			return err
		}
		if v.Integer != 1 {
			return fmt.Errorf("redis lock authority lost")
		}
		return nil
	}), nil
}

func randomLockToken() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}
