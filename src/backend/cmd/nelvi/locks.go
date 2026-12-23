package main

import (
	"fmt"
	"strings"

	"nelvi/internal/config"
	"nelvi/internal/lockservice"
)

func openConfiguredLocks(cfg config.Config, fallback lockservice.Service) (lockservice.Service, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.LockBackend)) {
	case "", "auto", "persistence":
		return fallback, nil
	case "local":
		return lockservice.NewLocal(), nil
	case "postgres", "postgresql":
		if strings.EqualFold(cfg.PersistenceBackend, "postgres") || strings.EqualFold(cfg.PersistenceBackend, "postgresql") {
			return fallback, nil
		}
		return nil, fmt.Errorf("NELVI_LOCK_BACKEND=postgres requires NELVI_PERSISTENCE_BACKEND=postgres")
	case "redis":
		locks, err := lockservice.NewRedis(lockservice.RedisOptions{URL: cfg.RedisURL, Prefix: cfg.RedisPrefix, PoolSize: cfg.RedisPoolSize, Timeout: cfg.RedisTimeout, TTL: cfg.RedisLockTTL, RetryInterval: cfg.RedisLockRetryInterval})
		if err == nil {
			return locks, nil
		}
		return nil, fmt.Errorf("redis lock service unavailable: %w", err)
	default:
		return nil, fmt.Errorf("unsupported NELVI_LOCK_BACKEND %q", cfg.LockBackend)
	}
}
