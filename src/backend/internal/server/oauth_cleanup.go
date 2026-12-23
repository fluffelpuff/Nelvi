package server

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"nelvi/internal/lockservice"
	"nelvi/internal/narstore"
	"nelvi/internal/statebackend"
	"nelvi/internal/store"
)

// App-scoped OAuth mutations and NAR lifecycle mutations share one guard.
// This avoids a nested PostgreSQL service-lock acquisition (minimum pool size
// permits only one), and prevents a late callback or refresh from recreating
// credentials after the generation has been cleaned. Platform-only connections
// retain their existing per-connection lock.
func oauthConnectionLockKey(appID, key string) string {
	if appID != "" {
		return "nar.component-store"
	}
	return "oauth.connection:" + key
}

func (s *Server) enqueueInstalledOAuthCleanup(ctx context.Context, inst narstore.Installation) error {
	job := store.OAuthCleanup{InstallationID: inst.ID, InstalledAt: inst.InstalledAt}
	for _, component := range inst.Components {
		if component.Kind == "app" {
			job.AppIDs = append(job.AppIDs, component.ID)
		}
	}
	if len(job.AppIDs) == 0 {
		return nil
	}
	return s.store.EnqueueOAuthCleanup(ctx, job)
}

// flushOAuthCleanup uses the same durable outbox and Core maintenance loop as
// public events, but never publishes a private job to the event bus. It does
// not hold the outbox-dispatch guard while acquiring the NAR lifecycle guard.
func (s *Server) flushOAuthCleanup() {
	if s.locks == nil || s.oauth == nil || s.narStore == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	items, err := s.store.PendingOutboxForDispatch(ctx, 0, true)
	if err != nil {
		s.logger.Error("oauth.cleanup.read_failed", map[string]any{"error": err.Error()})
		return
	}
	for _, item := range items {
		if ctx.Err() != nil {
			return
		}
		jobCtx, jobCancel := context.WithTimeout(ctx, 5*time.Second)
		err := s.dispatchOAuthCleanup(jobCtx, item)
		jobCancel()
		if err != nil {
			// No credential, provider response or decrypted payload in logs.
			s.logger.Error("oauth.integration.cleanup_failed", map[string]any{"outboxId": item.ID})
		}
	}
}

func (s *Server) dispatchOAuthCleanup(ctx context.Context, item store.OutboxEvent) error {
	var job store.OAuthCleanup
	if !item.Internal || item.Topic != store.OAuthCleanupTopic || json.Unmarshal(item.Data, &job) != nil || !job.Valid() {
		return errors.New("invalid internal OAuth cleanup event")
	}
	guard, err := s.locks.Acquire(ctx, "nar.component-store")
	if err != nil {
		return statebackend.LockUnavailable(err)
	}
	defer guard.Release()
	ctx = guard.Context()
	if err := s.removeInstalledOAuth(ctx, job); err != nil {
		return err
	}
	// Ack only after successful cleanup (or proof that removal never happened).
	return s.store.AcknowledgeOutbox(ctx, []string{item.ID})
}

// Caller holds the NAR lifecycle guard. Do not treat a failed NAR read as an
// absent generation. A restored or still-installed generation is protected.
func (s *Server) removeInstalledOAuth(ctx context.Context, job store.OAuthCleanup) error {
	if err := lockservice.Validate(ctx); err != nil {
		return err
	}
	installed, err := s.narStore.InstallationsAtGeneration(job.InstalledAt)
	if err != nil {
		return statebackend.Unavailable(err)
	}
	apps := map[string]bool{}
	for _, id := range job.AppIDs {
		apps[id] = true
	}
	for _, inst := range installed {
		if inst.ID == job.InstallationID {
			return nil
		}
		// A different installation with an ambiguous generation must never
		// lose credentials because of a delayed cleanup for an older app.
		for _, component := range inst.Components {
			if component.Kind == "app" {
				delete(apps, component.ID)
			}
		}
	}
	if len(apps) == 0 {
		return nil
	}
	return s.oauth.removeConnectionsForGeneration(ctx, apps, job.InstalledAt)
}
