package server

import (
	"context"
	"errors"
	"fmt"
	"nelvi/internal/authz"
	"sort"
	"time"

	"nelvi/internal/narstore"
	"nelvi/internal/repository"
	"nelvi/internal/store"
)

// repositoryUpdate is a read-only recommendation; the background task never
// downloads or installs artifacts. Install decisions remain admin-initiated.
type repositoryUpdate struct {
	ID               string `json:"id"`
	Kind             string `json:"kind"`
	Name             string `json:"name"`
	InstalledVersion string `json:"installedVersion"`
	AvailableVersion string `json:"availableVersion"`
	RepositoryID     string `json:"repositoryId"`
}

func repositoryUpdates(catalog []repository.Entry, installed []narstore.Installation) []repositoryUpdate {
	current := make(map[string]narstore.Installation, len(installed))
	for _, item := range installed {
		current[item.ID+"|"+item.ArtifactKind] = item
	}
	latest := map[string]repositoryUpdate{}
	for _, e := range catalog {
		inst, exists := current[e.ID+"|"+e.Kind]
		if !exists || !inst.Replaceable {
			continue
		}
		cmp, err := repository.CompareVersions(e.Version, inst.Version)
		if err != nil || cmp <= 0 {
			continue
		}
		candidate := repositoryUpdate{ID: e.ID, Kind: e.Kind, Name: e.Name, InstalledVersion: inst.Version, AvailableVersion: e.Version, RepositoryID: e.RepositoryID}
		key := e.ID + "|" + e.Kind
		if old, found := latest[key]; found {
			cmp, err := repository.CompareVersions(candidate.AvailableVersion, old.AvailableVersion)
			if err != nil || cmp <= 0 {
				continue
			}
		}
		latest[key] = candidate
	}
	out := make([]repositoryUpdate, 0, len(latest))
	for _, item := range latest {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID+"|"+out[i].Kind < out[j].ID+"|"+out[j].Kind })
	return out
}

func (s *Server) repositoryUpdates() ([]repositoryUpdate, error) {
	if s.repositories == nil || s.narStore == nil {
		return []repositoryUpdate{}, nil
	}
	installed, err := s.narStore.List()
	if err != nil {
		return nil, err
	}
	return repositoryUpdates(s.repositories.Catalog(), installed), nil
}

func (s *Server) runRepositorySync(ctx context.Context) {
	interval := s.cfg.RepositorySyncInterval
	if interval <= 0 || s.repositories == nil {
		return
	}
	// An initial check shortly after start makes new repositories visible
	// without forcing administrators to wait for the first full interval.
	initial := time.NewTimer(3 * time.Second)
	defer initial.Stop()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-initial.C:
			s.synchronizeRepositories(ctx)
		case <-ticker.C:
			s.synchronizeRepositories(ctx)
		}
	}
}

func (s *Server) synchronizeRepositories(ctx context.Context) {
	if ctx.Err() != nil || s.repositories == nil {
		return
	}
	before, err := s.repositoryUpdates()
	if err != nil {
		s.logger.Error("repository sync: installed packages unavailable", map[string]any{"error": err.Error()})
		return
	}
	sources := s.repositories.Sources()
	for _, src := range sources {
		if ctx.Err() != nil {
			return
		}
		if src.Builtin || !src.Enabled {
			continue
		}
		if _, err := s.repositories.RefreshContext(ctx, src.ID); err != nil && ctx.Err() == nil {
			s.logger.Warn("repository sync failed", map[string]any{"repositoryId": src.ID, "error": err.Error()})
		}
	}
	if ctx.Err() != nil {
		return
	}
	after, err := s.repositoryUpdates()
	if err != nil {
		s.logger.Error("repository sync: update calculation failed", map[string]any{"error": err.Error()})
		return
	}
	s.repositorySyncMu.Lock()
	s.repositorySyncLast = time.Now().UTC()
	s.repositorySyncMu.Unlock()
	// Keep the existing indexed catalog on HTTP or validation errors. A failed
	// refresh must never erase installable versions or trigger installations.
	existing := map[string]string{}
	for _, item := range before {
		existing[item.ID+"|"+item.Kind] = item.AvailableVersion
	}
	var fresh []repositoryUpdate
	for _, item := range after {
		old, seen := existing[item.ID+"|"+item.Kind]
		if !seen {
			fresh = append(fresh, item)
			continue
		}
		if cmp, err := repository.CompareVersions(item.AvailableVersion, old); err == nil && cmp > 0 {
			fresh = append(fresh, item)
		}
	}
	if len(fresh) > 0 {
		s.notifyRepositoryUpdates(ctx, fresh)
	}
	// Open Apps windows subscribe to the same event and refresh their cached
	// catalog without a full page reload.
	if _, err := s.publishEvent(fmt.Sprintf("repo-sync-%d", time.Now().UnixNano()), "nelvi.repositories.updated", "", map[string]any{"updateCount": len(after), "newUpdates": len(fresh)}); err != nil {
		s.logger.Warn("repository sync event failed", map[string]any{"error": err.Error()})
	}
}

func (s *Server) notifyRepositoryUpdates(ctx context.Context, updates []repositoryUpdate) {
	users, err := s.store.ListUsers(ctx)
	if err != nil {
		s.observeDependency("persistence", err)
		return
	}
	for _, user := range users {
		authority, authorityErr := s.store.AuthorizationSnapshot(ctx, user.ID, user.OrganizationID, "")
		if authorityErr != nil {
			s.observeDependency("persistence", authorityErr)
			return
		}
		user = authority.User
		if !user.Enabled || user.Kind == "service" || !technicalAdmin(user) || !authz.DecideSnapshot(authority, "nelvi.repositories.manage").Allowed {
			continue
		}
		title := "Nelvi App-Updates verfügbar"
		body := fmt.Sprintf("%d neue App-/Komponenten-Updates im Store entdeckt. Installation nur durch Administratoren.", len(updates))
		item, err := s.store.CreateNotification(ctx, store.CreateNotificationInput{OrganizationID: user.OrganizationID, UserID: user.ID, Title: title, Body: body, Tone: "info"})
		if errors.Is(err, store.ErrNotificationDisabled) {
			continue
		}
		if err != nil {
			s.logger.Warn("repository update notification failed", map[string]any{"error": err.Error()})
			continue
		}
		if _, err := s.publishEventContext(ctx, "repository-update-notification-"+item.ID, "nelvi.notification.created", user.OrganizationID, notificationView(item)); err != nil {
			s.logger.Warn("repository update notification event failed", map[string]any{"error": err.Error()})
		}
	}
}
