package main

import (
	"context"
	"fmt"
	"log"
	"strings"

	"nelvi/internal/config"
	"nelvi/internal/eventbus"
)

func openConfiguredEventBus(cfg config.Config) (eventbus.Bus, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.EventBusBackend)) {
	case "", "local":
		return eventbus.NewLocal(cfg.EventReplayCapacity), nil
	case "postgres", "postgresql", "db":
		bus, err := eventbus.NewPostgres(context.Background(), cfg.PostgresDSN, cfg.PostgresPoolSize)
		if err != nil {
			return nil, fmt.Errorf("postgres event bus: %w", err)
		}
		return bus, nil
	case "redis", "redis-streams":
		bus, err := eventbus.NewRedis(eventbus.RedisOptions{URL: cfg.RedisURL, Prefix: cfg.RedisPrefix, PoolSize: cfg.RedisPoolSize, Timeout: cfg.RedisTimeout, ClaimIdle: cfg.RedisConsumerClaimIdle})
		if err == nil {
			return bus, nil
		}
		// Redis is an acceleration/distribution layer in RC6.2, not a reason to
		// take the control plane down. Fall back to a durable PostgreSQL bus when
		// possible, otherwise to the local bus for single-node development.
		log.Printf("Nelvi event bus: redis unavailable (%v); falling back", err)
		if strings.EqualFold(cfg.PersistenceBackend, "postgres") || strings.EqualFold(cfg.PersistenceBackend, "postgresql") {
			fallback, fallbackErr := eventbus.NewPostgres(context.Background(), cfg.PostgresDSN, cfg.PostgresPoolSize)
			if fallbackErr != nil {
				return nil, fmt.Errorf("redis event bus unavailable and postgres fallback failed: %w", fallbackErr)
			}
			return fallback, nil
		}
		return eventbus.NewLocal(cfg.EventReplayCapacity), nil
	default:
		return nil, fmt.Errorf("unsupported NELVI_EVENT_BUS_BACKEND %q", cfg.EventBusBackend)
	}
}
