package store

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

const OAuthCleanupTopic = "nelvi.internal.oauth.installation.cleanup"

// OAuthCleanup identifies only the removed installation generation and its
// apps. Credentials, tenant identities and provider secrets never enter the
// outbox. The Internal flag is set exclusively by the trusted Store method.
type OAuthCleanup struct {
	InstallationID string    `json:"installationId"`
	InstalledAt    time.Time `json:"installedAt"`
	AppIDs         []string  `json:"appIds"`
}

func (job OAuthCleanup) Valid() bool {
	if strings.TrimSpace(job.InstallationID) == "" || job.InstalledAt.IsZero() || len(job.AppIDs) == 0 {
		return false
	}
	for _, id := range job.AppIDs {
		if strings.TrimSpace(id) == "" || strings.Contains(id, "|") {
			return false
		}
	}
	return true
}

// EnqueueOAuthCleanup is called before the NAR state can be removed, under the
// NAR lifecycle guard. A dispatcher must verify that the generation is absent
// before deleting anything. This also covers a crash before uninstall commit.
func (s *Store) EnqueueOAuthCleanup(ctx context.Context, job OAuthCleanup) error {
	if !job.Valid() {
		return errors.New("invalid OAuth cleanup generation")
	}
	job.AppIDs = slices.Clone(job.AppIDs)
	slices.Sort(job.AppIDs)
	job.AppIDs = slices.Compact(job.AppIDs)
	job.InstalledAt = job.InstalledAt.UTC()
	raw, err := json.Marshal(job)
	if err != nil {
		return err
	}
	if err := s.mu.AcquireWrite(ctx); err != nil {
		return err
	}
	defer s.mu.Unlock()
	for _, event := range s.data.Outbox {
		if event.Internal && event.Topic == OAuthCleanupTopic && string(event.Data) == string(raw) {
			return nil
		}
	}
	before := cloneState(s.data)
	s.data.Outbox = append(s.data.Outbox, OutboxEvent{ID: "out-" + randomID(), Internal: true, Topic: OAuthCleanupTopic, Data: raw, CreatedAt: time.Now().UTC()})
	return s.persistMutationLocked(before)
}
