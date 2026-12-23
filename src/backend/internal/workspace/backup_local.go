package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	localRestoreStagePrefix = ".workspace-sessions-restore-"
	localRestoreOldPrefix   = ".workspace-sessions-previous-"
)

var _ BackupStore = (*LocalStore)(nil)

func (s *LocalStore) ExportWorkspaceBackup(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil, err
	}
	doc := BackupDocument{Version: BackupVersion, Sessions: make([]BackupSession, 0, len(entries))}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !entry.IsDir() {
			continue
		}
		record, err := s.loadRecord(entry.Name())
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		item := BackupSession{Session: cloneSession(record.Session), LastLeaseGeneration: record.LastLeaseGeneration}
		if item.Session.Lease != nil && item.Session.Lease.Generation > item.LastLeaseGeneration {
			item.LastLeaseGeneration = item.Session.Lease.Generation
		}
		// A backup is never a bearer token for a live browser connection.
		item.Session.Lease = nil
		if item.Session.Status != StatusEnded {
			item.Session.Status = StatusSuspended
		}
		providerIDs := make([]string, 0, len(record.ProviderHeads))
		for providerID := range record.ProviderHeads {
			providerIDs = append(providerIDs, providerID)
		}
		sort.Strings(providerIDs)
		for _, providerID := range providerIDs {
			provider, err := s.loadProvider(record.Session.ID, providerID, record.ProviderHeads[providerID])
			if err != nil {
				return nil, err
			}
			item.Providers = append(item.Providers, provider)
		}
		doc.Sessions = append(doc.Sessions, item)
	}
	return EncodeBackupDocument(doc)
}

func (s *LocalStore) RestoreWorkspaceBackup(ctx context.Context, raw []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	doc, err := DecodeBackupDocument(raw)
	if err != nil {
		return err
	}
	parent := filepath.Dir(s.root)
	stage, err := os.MkdirTemp(parent, localRestoreStagePrefix)
	if err != nil {
		return err
	}
	cleanupStage := true
	defer func() {
		if cleanupStage {
			_ = os.RemoveAll(stage)
		}
	}()
	staged := &LocalStore{root: stage}
	now := time.Now().UTC()
	for _, original := range doc.Sessions {
		if err := ctx.Err(); err != nil {
			return err
		}
		item := NormalizeBackupSessionForRestore(original, now)
		record := localSessionRecord{
			Session:             cloneSession(item.Session),
			LastLeaseGeneration: item.LastLeaseGeneration,
			ProviderHeads:       map[string]uint64{},
			Mutations:           map[string]uint64{},
			MutationHashes:      map[string]string{},
		}
		for _, provider := range item.Providers {
			if err := staged.saveProvider(item.Session.ID, provider); err != nil {
				return err
			}
			record.ProviderHeads[provider.ProviderID] = provider.Revision
		}
		if err := staged.saveRecord(record); err != nil {
			return err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	old := filepath.Join(parent, localRestoreOldPrefix+time.Now().UTC().Format("20060102T150405.000000000"))
	hadCurrent := false
	if _, err := os.Stat(s.root); err == nil {
		if err := os.Rename(s.root, old); err != nil {
			return err
		}
		hadCurrent = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(stage, s.root); err != nil {
		if hadCurrent {
			_ = os.Rename(old, s.root)
		}
		return err
	}
	cleanupStage = false
	if hadCurrent {
		_ = os.RemoveAll(old)
	}
	if dir, err := os.Open(parent); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

func recoverInterruptedLocalRestore(dataDir, root string) error {
	entries, err := os.ReadDir(dataDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	currentExists := false
	if _, err := os.Stat(root); err == nil {
		currentExists = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	previous := make([]string, 0)
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(dataDir, name)
		if strings.HasPrefix(name, localRestoreStagePrefix) {
			_ = os.RemoveAll(path)
			continue
		}
		if entry.IsDir() && strings.HasPrefix(name, localRestoreOldPrefix) {
			previous = append(previous, path)
		}
	}
	sort.Strings(previous)
	if currentExists {
		for _, path := range previous {
			_ = os.RemoveAll(path)
		}
		return nil
	}
	if len(previous) == 0 {
		return nil
	}
	// The newest previous directory is the last known complete store if a crash
	// happened between moving the old root away and publishing the staged root.
	recoverPath := previous[len(previous)-1]
	if err := os.Rename(recoverPath, root); err != nil {
		return err
	}
	for _, path := range previous[:len(previous)-1] {
		_ = os.RemoveAll(path)
	}
	return nil
}
