package main

import (
	"fmt"
	"log"
	"strings"

	"nelvi/internal/config"
	"nelvi/internal/jobqueue"
	"nelvi/internal/persistence"
)

func openConfiguredJobQueue(cfg config.Config, dataStore persistence.JobStore, nodeID string) (jobqueue.Queue, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.JobQueueBackend)) {
	case "", "persistence", "repository", "local", "postgres":
		return jobqueue.NewRepository(dataStore, cfg.PersistenceBackend), nil
	case "redis", "redis-streams":
		q, err := jobqueue.NewRedis(dataStore, jobqueue.RedisOptions{
			URL: cfg.RedisURL, Prefix: cfg.RedisPrefix, PoolSize: cfg.RedisPoolSize, Timeout: cfg.RedisTimeout,
			Consumer: nodeID, ClaimIdle: cfg.RedisConsumerClaimIdle, MaxPending: cfg.RedisJobMaxPending,
		})
		if err == nil {
			return q, nil
		}
		log.Printf("Nelvi job queue: redis unavailable (%v); falling back to persistence queue", err)
		return jobqueue.NewRepository(dataStore, cfg.PersistenceBackend), nil
	default:
		return nil, fmt.Errorf("unsupported NELVI_JOB_QUEUE_BACKEND %q", cfg.JobQueueBackend)
	}
}
