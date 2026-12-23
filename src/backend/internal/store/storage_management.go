package store

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Storage administration extends the canonical Store state and quota accounting.
// A group is a namespace of distinct sources, NOT a replicated or pooled disk.
const InternalStorageSourceID = "nelvi-internal"

var ErrStorageManagement = errors.New("invalid storage management operation")

type StorageSource struct {
	ID                 string `json:"id"`
	OrganizationID     string `json:"organizationId"`
	Name               string `json:"name"`
	Provider           string `json:"provider"`
	Endpoint           string `json:"endpoint,omitempty"`
	Root               string `json:"root,omitempty"`
	CredentialSecretID string `json:"credentialSecretId,omitempty"`
	ReadOnly           bool   `json:"readOnly"`
	Enabled            bool   `json:"enabled"`
	CreatedAt          string `json:"createdAt"`
	UpdatedAt          string `json:"updatedAt"`
}

type StorageGroup struct {
	ID             string   `json:"id"`
	OrganizationID string   `json:"organizationId"`
	Name           string   `json:"name"`
	SourceIDs      []string `json:"sourceIds"`
	CreatedAt      string   `json:"createdAt"`
	UpdatedAt      string   `json:"updatedAt"`
}

type StorageAssignment struct {
	ID             string `json:"id"`
	OrganizationID string `json:"organizationId"`
	PrincipalKind  string `json:"principalKind"` // user, group, organization
	PrincipalID    string `json:"principalId"`
	TargetKind     string `json:"targetKind"` // source, group
	TargetID       string `json:"targetId"`
	Mode           string `json:"mode"` // read, write
	CreatedAt      string `json:"createdAt"`
}

// Primary storage remains the existing Nelvi Files user root; its quota comes
// exclusively from StorageQuotas (and the existing global default). The record
// explicitly links an organization membership to the canonical root.
type PrimaryStorage struct {
	OrganizationID string `json:"organizationId"`
	UserID         string `json:"userId"`
	SourceID       string `json:"sourceId"`
}

func (s *Store) StorageSources(ctx context.Context, orgID string) ([]StorageSource, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	result := []StorageSource{{ID: InternalStorageSourceID, OrganizationID: orgID, Name: "Nelvi Home", Provider: "internal", Enabled: true}}
	for _, entry := range s.data.StorageSources {
		if entry.OrganizationID == orgID {
			result = append(result, entry)
		}
	}
	sort.Slice(result[1:], func(i, j int) bool { return strings.ToLower(result[i+1].Name) < strings.ToLower(result[j+1].Name) })
	return result, nil
}
func (s *Store) StorageGroups(ctx context.Context, orgID string) ([]StorageGroup, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	result := []StorageGroup{}
	for _, x := range s.data.StorageGroups {
		if x.OrganizationID == orgID {
			x.SourceIDs = append([]string(nil), x.SourceIDs...)
			result = append(result, x)
		}
	}
	return result, nil
}
func (s *Store) StorageAssignments(ctx context.Context, orgID string) ([]StorageAssignment, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	result := []StorageAssignment{}
	for _, x := range s.data.StorageAssignments {
		if x.OrganizationID == orgID {
			result = append(result, x)
		}
	}
	return result, nil
}
func (s *Store) StoragePrimary(ctx context.Context, orgID, userID string) (PrimaryStorage, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return PrimaryStorage{}, err
	}
	defer s.mu.RUnlock()
	for _, x := range s.data.PrimaryStorage {
		if x.OrganizationID == orgID && x.UserID == userID {
			return x, nil
		}
	}
	return PrimaryStorage{OrganizationID: orgID, UserID: userID, SourceID: InternalStorageSourceID}, nil
}
func (s *Store) storageSourceExistsLocked(orgID, id string) bool {
	if id == InternalStorageSourceID {
		return true
	}
	for _, x := range s.data.StorageSources {
		if x.OrganizationID == orgID && x.ID == id && x.Enabled {
			return true
		}
	}
	return false
}
func (s *Store) storagePrincipalExistsLocked(orgID, kind, id string) bool {
	switch kind {
	case "organization":
		for _, o := range s.data.Organizations {
			if o.ID == orgID && id == orgID && o.Enabled {
				return true
			}
		}
	case "user":
		for _, a := range s.data.OrganizationAssignments {
			if a.UserID == id && a.OrganizationID == orgID && a.Enabled {
				return true
			}
		}
	case "group":
		for _, g := range s.data.Groups {
			if g.ID == id && g.OrganizationID == orgID {
				return true
			}
		}
	}
	return false
}
func (s *Store) storageGroupExistsLocked(orgID, id string) bool {
	for _, g := range s.data.StorageGroups {
		if g.ID == id && g.OrganizationID == orgID {
			return true
		}
	}
	return false
}
func validStorageProvider(p string) bool {
	switch p {
	case "s3", "smb", "sftp", "ftp", "ftps", "webdav", "cephfs", "azure-blob", "azure-files", "gcs", "google-drive", "onedrive", "sharepoint", "dropbox":
		return true
	}
	return false
}

// UpsertStorageSource never persists passwords or access tokens. Only a reference
// to the canonical encrypted Nelvi secret may be supplied. External adapters are
// activated separately after their runtime/credentials are verified.
func (s *Store) UpsertStorageSource(ctx context.Context, input StorageSource) (StorageSource, error) {
	input.Name = strings.TrimSpace(input.Name)
	input.Provider = strings.TrimSpace(strings.ToLower(input.Provider))
	input.Endpoint = strings.TrimSpace(input.Endpoint)
	input.Root = strings.TrimSpace(input.Root)
	input.OrganizationID = strings.TrimSpace(input.OrganizationID)
	if input.OrganizationID == "" || len(input.Name) == 0 || len(input.Name) > 120 || !validStorageProvider(input.Provider) || len(input.Endpoint) > 2048 || len(input.Root) > 512 || strings.ContainsAny(input.Endpoint, "\r\n") || strings.ContainsAny(input.Root, "\r\n") || strings.ContainsAny(input.Endpoint, "@#?") {
		return StorageSource{}, ErrStorageManagement
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return StorageSource{}, lockErr
	}
	defer s.mu.Unlock()
	foundOrg := false
	for _, o := range s.data.Organizations {
		if o.ID == input.OrganizationID && o.Enabled {
			foundOrg = true
			break
		}
	}
	if !foundOrg {
		return StorageSource{}, ErrStorageManagement
	}
	// Never allow a secret belonging to another tenant or a plaintext credential.
	if input.CredentialSecretID != "" {
		matched := false
		for _, secret := range s.data.Secrets {
			if secret.ID == input.CredentialSecretID && secret.OrganizationID == input.OrganizationID && secret.Scope == SecretScopeOrganization {
				matched = true
				break
			}
		}
		if !matched {
			return StorageSource{}, ErrStorageManagement
		}
	}
	for _, v := range s.data.StorageSources {
		if v.OrganizationID == input.OrganizationID && v.ID != input.ID && strings.EqualFold(v.Name, input.Name) {
			return StorageSource{}, fmt.Errorf("%w: name already exists", ErrStorageManagement)
		}
	}
	before := cloneState(s.data)
	if input.ID != "" {
		for i, old := range s.data.StorageSources {
			if old.ID == input.ID && old.OrganizationID == input.OrganizationID {
				input.CreatedAt = old.CreatedAt
				input.UpdatedAt = now()
				s.data.StorageSources[i] = input
				return input, s.persistMutationLocked(before)
			}
		}
		return StorageSource{}, ErrStorageManagement
	}
	input.ID = "storage-source-" + randomID()
	input.CreatedAt = now()
	input.UpdatedAt = input.CreatedAt
	s.data.StorageSources = append(s.data.StorageSources, input)
	return input, s.persistMutationLocked(before)
}
func (s *Store) DeleteStorageSource(ctx context.Context, orgID, id string) error {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	if id == InternalStorageSourceID {
		return ErrStorageManagement
	}
	index := -1
	for i, x := range s.data.StorageSources {
		if x.ID == id && x.OrganizationID == orgID {
			index = i
			break
		}
	}
	if index < 0 {
		return ErrStorageManagement
	}
	for _, g := range s.data.StorageGroups {
		if g.OrganizationID == orgID {
			for _, s := range g.SourceIDs {
				if s == id {
					return fmt.Errorf("%w: source is in use", ErrStorageManagement)
				}
			}
		}
	}
	for _, a := range s.data.StorageAssignments {
		if a.OrganizationID == orgID && a.TargetKind == "source" && a.TargetID == id {
			return fmt.Errorf("%w: source is assigned", ErrStorageManagement)
		}
	}
	for _, p := range s.data.PrimaryStorage {
		if p.OrganizationID == orgID && p.SourceID == id {
			return fmt.Errorf("%w: source is primary", ErrStorageManagement)
		}
	}
	before := cloneState(s.data)
	s.data.StorageSources = append(s.data.StorageSources[:index], s.data.StorageSources[index+1:]...)
	return s.persistMutationLocked(before)
}
func (s *Store) UpsertStorageGroup(ctx context.Context, input StorageGroup) (StorageGroup, error) {
	input.Name = strings.TrimSpace(input.Name)
	if input.OrganizationID == "" || input.Name == "" || len(input.Name) > 120 || len(input.SourceIDs) > 64 {
		return StorageGroup{}, ErrStorageManagement
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return StorageGroup{}, lockErr
	}
	defer s.mu.Unlock()
	seen := map[string]bool{}
	for _, id := range input.SourceIDs {
		if id == InternalStorageSourceID || seen[id] || !s.storageSourceExistsLocked(input.OrganizationID, id) {
			return StorageGroup{}, ErrStorageManagement
		}
		seen[id] = true
	}
	for _, g := range s.data.StorageGroups {
		if g.OrganizationID == input.OrganizationID && g.ID != input.ID && strings.EqualFold(g.Name, input.Name) {
			return StorageGroup{}, ErrStorageManagement
		}
	}
	orgExists := false
	for _, o := range s.data.Organizations {
		if o.ID == input.OrganizationID && o.Enabled {
			orgExists = true
			break
		}
	}
	if !orgExists {
		return StorageGroup{}, ErrStorageManagement
	}
	before := cloneState(s.data)
	input.SourceIDs = append([]string(nil), input.SourceIDs...)
	if input.ID != "" {
		for i, g := range s.data.StorageGroups {
			if g.ID == input.ID && g.OrganizationID == input.OrganizationID {
				input.CreatedAt = g.CreatedAt
				input.UpdatedAt = now()
				s.data.StorageGroups[i] = input
				return input, s.persistMutationLocked(before)
			}
		}
		return StorageGroup{}, ErrStorageManagement
	}
	input.ID = "storage-group-" + randomID()
	input.CreatedAt = now()
	input.UpdatedAt = input.CreatedAt
	s.data.StorageGroups = append(s.data.StorageGroups, input)
	return input, s.persistMutationLocked(before)
}
func (s *Store) DeleteStorageGroup(ctx context.Context, orgID, id string) error {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	idx := -1
	for i, g := range s.data.StorageGroups {
		if g.ID == id && g.OrganizationID == orgID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return ErrStorageManagement
	}
	for _, a := range s.data.StorageAssignments {
		if a.OrganizationID == orgID && a.TargetKind == "group" && a.TargetID == id {
			return fmt.Errorf("%w: group is assigned", ErrStorageManagement)
		}
	}
	before := cloneState(s.data)
	s.data.StorageGroups = append(s.data.StorageGroups[:idx], s.data.StorageGroups[idx+1:]...)
	return s.persistMutationLocked(before)
}
func (s *Store) AssignStorage(ctx context.Context, input StorageAssignment) (StorageAssignment, error) {
	if input.OrganizationID == "" || (input.Mode != "read" && input.Mode != "write") || (input.TargetKind != "source" && input.TargetKind != "group") {
		return StorageAssignment{}, ErrStorageManagement
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return StorageAssignment{}, lockErr
	}
	defer s.mu.Unlock()
	if !s.storagePrincipalExistsLocked(input.OrganizationID, input.PrincipalKind, input.PrincipalID) {
		return StorageAssignment{}, ErrStorageManagement
	}
	if input.TargetKind == "source" && !s.storageSourceExistsLocked(input.OrganizationID, input.TargetID) {
		return StorageAssignment{}, ErrStorageManagement
	}
	if input.TargetKind == "group" && !s.storageGroupExistsLocked(input.OrganizationID, input.TargetID) {
		return StorageAssignment{}, ErrStorageManagement
	}
	if input.TargetKind == "source" && input.TargetID == InternalStorageSourceID {
		return StorageAssignment{}, ErrStorageManagement
	} // personal roots aren't shared via source grants
	for _, a := range s.data.StorageAssignments {
		if a.OrganizationID == input.OrganizationID && a.PrincipalKind == input.PrincipalKind && a.PrincipalID == input.PrincipalID && a.TargetKind == input.TargetKind && a.TargetID == input.TargetID {
			return StorageAssignment{}, fmt.Errorf("%w: duplicate assignment", ErrStorageManagement)
		}
	}
	before := cloneState(s.data)
	input.ID = "storage-assignment-" + randomID()
	input.CreatedAt = now()
	s.data.StorageAssignments = append(s.data.StorageAssignments, input)
	return input, s.persistMutationLocked(before)
}
func (s *Store) RevokeStorageAssignment(ctx context.Context, orgID, id string) error {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	for i, a := range s.data.StorageAssignments {
		if a.ID == id && a.OrganizationID == orgID {
			before := cloneState(s.data)
			s.data.StorageAssignments = append(s.data.StorageAssignments[:i], s.data.StorageAssignments[i+1:]...)
			return s.persistMutationLocked(before)
		}
	}
	return ErrStorageManagement
}
func (s *Store) SetPrimaryStorage(ctx context.Context, orgID, userID, sourceID string) error {
	// The existing data plane stores personal files in the canonical content-
	// addressed blob backend. Do not silently redirect them to unsupported
	// external sources: that would orphan existing files and versions.
	if sourceID != InternalStorageSourceID {
		return ErrStorageManagement
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	if !s.storagePrincipalExistsLocked(orgID, "user", userID) {
		return ErrStorageManagement
	}
	before := cloneState(s.data)
	for i, p := range s.data.PrimaryStorage {
		if p.OrganizationID == orgID && p.UserID == userID {
			s.data.PrimaryStorage[i].SourceID = sourceID
			return s.persistMutationLocked(before)
		}
	}
	s.data.PrimaryStorage = append(s.data.PrimaryStorage, PrimaryStorage{OrganizationID: orgID, UserID: userID, SourceID: sourceID})
	return s.persistMutationLocked(before)
}

// AccessibleStorage returns only grants for the authenticated organization.
// Client input is never trusted to select another tenant or user.
func (s *Store) AccessibleStorage(ctx context.Context, orgID, userID string, groupIDs []string) ([]StorageSource, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	groupSet := map[string]bool{}
	for _, id := range groupIDs {
		groupSet[id] = true
	}
	// Every matching grant is combined; read-only grants never suppress a
	// separate explicit write grant. Provider read-only is always final.
	allowed := map[string]bool{}
	writable := map[string]bool{}
	for _, a := range s.data.StorageAssignments {
		if a.OrganizationID != orgID {
			continue
		}
		if !(a.PrincipalKind == "organization" && a.PrincipalID == orgID ||
			a.PrincipalKind == "user" && a.PrincipalID == userID ||
			a.PrincipalKind == "group" && groupSet[a.PrincipalID]) {
			continue
		}
		sourceIDs := []string{}
		if a.TargetKind == "source" {
			sourceIDs = append(sourceIDs, a.TargetID)
		} else {
			for _, group := range s.data.StorageGroups {
				if group.OrganizationID == orgID && group.ID == a.TargetID {
					sourceIDs = append(sourceIDs, group.SourceIDs...)
				}
			}
		}
		for _, id := range sourceIDs {
			allowed[id] = true
			if a.Mode == "write" {
				writable[id] = true
			}
		}
	}
	out := []StorageSource{}
	for _, src := range s.data.StorageSources {
		if src.OrganizationID == orgID && src.Enabled && allowed[src.ID] {
			src.CredentialSecretID = ""
			src.ReadOnly = src.ReadOnly || !writable[src.ID]
			out = append(out, src)
		}
	}
	return out, nil
}

// StorageSelectionOption is displayed with a name; the opaque ID is used only
// by the API, never typed by a user.
type StorageSelectionOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

func (s *Store) StorageSelectionOptions(ctx context.Context, orgID string) ([]StorageSelectionOption, []StorageSelectionOption, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, nil, err
	}
	defer s.mu.RUnlock()
	principals := []StorageSelectionOption{}
	targets := []StorageSelectionOption{}
	for _, o := range s.data.Organizations {
		if o.ID == orgID && o.Enabled {
			principals = append(principals, StorageSelectionOption{ID: o.ID, Name: o.Name + " (Organisation)", Kind: "organization"})
		}
	}
	for _, a := range s.data.OrganizationAssignments {
		if a.OrganizationID == orgID && a.Enabled {
			for _, u := range s.data.Users {
				if u.ID == a.UserID && u.Enabled {
					principals = append(principals, StorageSelectionOption{ID: u.ID, Name: u.DisplayName + " (Benutzer)", Kind: "user"})
					break
				}
			}
		}
	}
	for _, g := range s.data.Groups {
		if g.OrganizationID == orgID {
			principals = append(principals, StorageSelectionOption{ID: g.ID, Name: g.Name + " (Gruppe)", Kind: "group"})
		}
	}
	for _, src := range s.data.StorageSources {
		if src.OrganizationID == orgID && src.Enabled {
			targets = append(targets, StorageSelectionOption{ID: src.ID, Name: src.Name + " (Quelle)", Kind: "source"})
		}
	}
	for _, g := range s.data.StorageGroups {
		if g.OrganizationID == orgID {
			targets = append(targets, StorageSelectionOption{ID: g.ID, Name: g.Name + " (Speichergruppe)", Kind: "group"})
		}
	}
	return principals, targets, nil
}
func (s *Store) ResolveStorageSelection(ctx context.Context, orgID, principalID, targetID string) (string, string, error) {
	principals, targets, err := s.StorageSelectionOptions(ctx, orgID)
	if err != nil {
		return "", "", err
	}
	pk, tk := "", ""
	for _, p := range principals {
		if p.ID == principalID {
			pk = p.Kind
			break
		}
	}
	for _, t := range targets {
		if t.ID == targetID {
			tk = t.Kind
			break
		}
	}
	if pk == "" || tk == "" {
		return "", "", ErrStorageManagement
	}
	return pk, tk, nil
}
func (s *Store) ChangeStorageGroupSource(ctx context.Context, orgID, groupID, sourceID string, attach bool) error {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	if sourceID == InternalStorageSourceID || !s.storageSourceExistsLocked(orgID, sourceID) {
		return ErrStorageManagement
	}
	for i, g := range s.data.StorageGroups {
		if g.OrganizationID != orgID || g.ID != groupID {
			continue
		}
		contains := false
		for _, x := range g.SourceIDs {
			if x == sourceID {
				contains = true
			}
		}
		if attach && contains || !attach && !contains {
			return ErrStorageManagement
		}
		if attach && len(g.SourceIDs) >= 64 {
			return ErrStorageManagement
		}
		before := cloneState(s.data)
		if attach {
			s.data.StorageGroups[i].SourceIDs = append(s.data.StorageGroups[i].SourceIDs, sourceID)
		} else {
			kept := []string{}
			for _, x := range g.SourceIDs {
				if x != sourceID {
					kept = append(kept, x)
				}
			}
			s.data.StorageGroups[i].SourceIDs = kept
		}
		s.data.StorageGroups[i].UpdatedAt = now()
		return s.persistMutationLocked(before)
	}
	return ErrStorageManagement
}

// StorageSourceByID returns the private source configuration for trusted
// server-side adapters. Caller must enforce AccessibleStorage before use.
