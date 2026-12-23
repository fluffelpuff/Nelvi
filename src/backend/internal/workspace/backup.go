package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const BackupVersion = 1

// BackupStore is the existing workspace persistence port's portable backup
// surface. Implementations must export backend-neutral data and restore it with
// every lease suspended so a backup can never resurrect a stale client owner.
type BackupStore interface {
	ExportWorkspaceBackup(context.Context) ([]byte, error)
	RestoreWorkspaceBackup(context.Context, []byte) error
}

type BackupDocument struct {
	Version  int             `json:"version"`
	Sessions []BackupSession `json:"sessions"`
}

type BackupSession struct {
	Session             Session                 `json:"session"`
	LastLeaseGeneration uint64                  `json:"lastLeaseGeneration"`
	Providers           []RecoveryProviderState `json:"providers,omitempty"`
}

func EncodeBackupDocument(doc BackupDocument) ([]byte, error) {
	if doc.Version == 0 {
		doc.Version = BackupVersion
	}
	if err := ValidateBackupDocument(doc); err != nil {
		return nil, err
	}
	sort.Slice(doc.Sessions, func(i, j int) bool { return doc.Sessions[i].Session.ID < doc.Sessions[j].Session.ID })
	for index := range doc.Sessions {
		sort.Slice(doc.Sessions[index].Providers, func(i, j int) bool {
			return doc.Sessions[index].Providers[i].ProviderID < doc.Sessions[index].Providers[j].ProviderID
		})
	}
	return json.Marshal(doc)
}

func DecodeBackupDocument(raw []byte) (BackupDocument, error) {
	if len(raw) == 0 {
		return BackupDocument{}, errors.New("workspace backup is empty")
	}
	var doc BackupDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return BackupDocument{}, fmt.Errorf("workspace backup decode: %w", err)
	}
	if err := ValidateBackupDocument(doc); err != nil {
		return BackupDocument{}, err
	}
	return doc, nil
}

func EmptyBackupDocument() BackupDocument {
	return BackupDocument{Version: BackupVersion, Sessions: []BackupSession{}}
}

func ValidateBackupDocument(doc BackupDocument) error {
	if doc.Version != BackupVersion {
		return fmt.Errorf("unsupported workspace backup version %d", doc.Version)
	}
	seenSessions := make(map[string]struct{}, len(doc.Sessions))
	for _, item := range doc.Sessions {
		session := item.Session
		if !validBackupID(session.ID) || strings.TrimSpace(session.UserID) == "" {
			return fmt.Errorf("workspace backup has invalid session identity %q", session.ID)
		}
		if _, exists := seenSessions[session.ID]; exists {
			return fmt.Errorf("workspace backup contains duplicate session %q", session.ID)
		}
		seenSessions[session.ID] = struct{}{}
		if session.Revision > MaxRevision || session.CheckpointRevision > session.Revision {
			return fmt.Errorf("workspace backup session %s has invalid revisions", session.ID)
		}
		if item.LastLeaseGeneration > MaxLeaseGeneration {
			return fmt.Errorf("workspace backup session %s has invalid lease generation", session.ID)
		}
		if session.Lease != nil && session.Lease.Generation > item.LastLeaseGeneration {
			return fmt.Errorf("workspace backup session %s lease generation exceeds history", session.ID)
		}
		if session.CreatedAt.IsZero() || session.UpdatedAt.IsZero() {
			return fmt.Errorf("workspace backup session %s has invalid timestamps", session.ID)
		}
		if session.Status != StatusActive && session.Status != StatusSuspended && session.Status != StatusEnded {
			return fmt.Errorf("workspace backup session %s has invalid status %q", session.ID, session.Status)
		}
		seenProviders := make(map[string]struct{}, len(item.Providers))
		for _, provider := range item.Providers {
			if strings.TrimSpace(provider.ProviderID) == "" || strings.TrimSpace(provider.ProviderKind) == "" || provider.SchemaVersion == 0 || provider.Revision == 0 || provider.Revision > session.Revision || !json.Valid(provider.Payload) {
				return fmt.Errorf("workspace backup session %s has invalid provider %q", session.ID, provider.ProviderID)
			}
			if provider.UpdatedAt.IsZero() {
				return fmt.Errorf("workspace backup provider %s has invalid timestamp", provider.ProviderID)
			}
			if _, exists := seenProviders[provider.ProviderID]; exists {
				return fmt.Errorf("workspace backup session %s contains duplicate provider %q", session.ID, provider.ProviderID)
			}
			seenProviders[provider.ProviderID] = struct{}{}
		}
	}
	return nil
}

// NormalizeBackupSessionForRestore removes all active connection ownership.
// lastGeneration is preserved so post-restore ownership always advances the
// fencing token and stale pre-restore clients can never become valid again.
func NormalizeBackupSessionForRestore(item BackupSession, now time.Time) BackupSession {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	item.Session.Lease = nil
	if item.Session.Status != StatusEnded {
		item.Session.Status = StatusSuspended
		if item.Session.UpdatedAt.After(now) {
			item.Session.UpdatedAt = now
		}
	}
	return item
}

func validBackupID(id string) bool {
	id = strings.TrimSpace(id)
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, `/\\`)
}
