package store

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"strings"
)

const DefaultOrganizationID = "org-default"

type Organization struct {
	ID                   string `json:"id"`
	ParentOrganizationID string `json:"parentOrganizationId,omitempty"`
	Slug                 string `json:"slug"`
	Name                 string `json:"name"`
	Enabled              bool   `json:"enabled"`
	System               bool   `json:"system,omitempty"`
	ArchivedAt           string `json:"archivedAt,omitempty"`
	CreatedAt            string `json:"createdAt"`
	UpdatedAt            string `json:"updatedAt"`
}

type OrganizationAssignment struct {
	OrganizationID string   `json:"organizationId"`
	UserID         string   `json:"userId"`
	Role           string   `json:"role"`
	Enabled        bool     `json:"enabled"`
	GroupIDs       []string `json:"groupIds,omitempty"`
	CreatedAt      string   `json:"createdAt"`
	UpdatedAt      string   `json:"updatedAt"`
}

type OrganizationBundle struct {
	OrganizationID string `json:"organizationId"`
	InstallationID string `json:"installationId"`
	BundleID       string `json:"bundleId"`
	Enabled        bool   `json:"enabled"`
	// Empty audience mode preserves the legacy behavior: all members may launch.
	AudienceMode    string   `json:"audienceMode,omitempty"`
	AllowedUserIDs  []string `json:"allowedUserIds,omitempty"`
	AllowedGroupIDs []string `json:"allowedGroupIds,omitempty"`
	CreatedAt       string   `json:"createdAt"`
	UpdatedAt       string   `json:"updatedAt"`
}

type OrganizationMigrationDecision struct {
	UserID                 string   `json:"userId"`
	KeptOrganizationID     string   `json:"keptOrganizationId"`
	RemovedOrganizationIDs []string `json:"removedOrganizationIds,omitempty"`
	Reason                 string   `json:"reason"`
}

type OrganizationMigrationReport struct {
	Applied                        bool                            `json:"applied"`
	LegacyStateRecords             int                             `json:"legacyStateRecords"`
	DuplicateAssignmentsCollapsed  int                             `json:"duplicateAssignmentsCollapsed"`
	InvalidAssignmentsRemoved      int                             `json:"invalidAssignmentsRemoved"`
	MissingAssignmentsCreated      int                             `json:"missingAssignmentsCreated"`
	DisabledAssignmentsReactivated int                             `json:"disabledAssignmentsReactivated"`
	SessionsRehomed                int                             `json:"sessionsRehomed"`
	Decisions                      []OrganizationMigrationDecision `json:"decisions,omitempty"`
}

func normalizeOrganizationRole(role string) string {
	if strings.EqualFold(strings.TrimSpace(role), "admin") {
		return "admin"
	}
	return "member"
}

func (s *Store) ListOrganizations(ctx context.Context) ([]Organization, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	out := append([]Organization(nil), s.data.Organizations...)
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

func (s *Store) OrganizationByID(ctx context.Context, id string) (Organization, bool, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return Organization{}, false, err
	}
	defer s.mu.RUnlock()
	for _, item := range s.data.Organizations {
		if item.ID == id {
			return item, true, nil
		}
	}
	return Organization{}, false, nil
}

// ListUserOrganizations walks a per-request adjacency index instead of repeatedly
// scanning every organization for each ancestor and in the sort comparator.
// This index exists only under the read lock and never caches authorization:
// organization moves, disables and reassignment are effective on the next call.
func (s *Store) ListUserOrganizations(ctx context.Context, userID string) ([]Organization, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	assignment, ok := s.organizationAssignmentLocked(userID)
	if !ok || !assignment.Enabled {
		return nil, nil
	}
	hierarchy := newOrganizationHierarchy(s.data.Organizations)
	reachable := hierarchy.descendants(assignment.OrganizationID)
	// Compute sort keys once. In the old comparator both case folding and
	// ancestry traversal were repeated on every comparison.
	type sortableOrganization struct {
		organization Organization
		depth        int
		lowerName    string
	}
	items := make([]sortableOrganization, 0, len(reachable))
	for _, org := range s.data.Organizations {
		if org.Enabled && reachable[org.ID] {
			items = append(items, sortableOrganization{org, hierarchy.depth(org.ID), strings.ToLower(org.Name)})
		}
	}
	if len(items) == 0 {
		return nil, nil
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].depth == items[j].depth {
			return items[i].lowerName < items[j].lowerName
		}
		return items[i].depth < items[j].depth
	})
	out := make([]Organization, len(items))
	for i, item := range items {
		out[i] = item.organization
	}
	return out, nil
}

func (s *Store) OrganizationAssignment(ctx context.Context, userID string) (OrganizationAssignment, bool, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return OrganizationAssignment{}, false, err
	}
	defer s.mu.RUnlock()
	assignment, ok := s.organizationAssignmentLocked(userID)
	return assignment, ok, nil
}

func (s *Store) CanAccessOrganization(ctx context.Context, userID, organizationID string) (OrganizationAssignment, bool, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return OrganizationAssignment{}, false, err
	}
	defer s.mu.RUnlock()
	assignment, ok := s.organizationAssignmentLocked(userID)
	if !ok || !assignment.Enabled || !s.organizationEnabledLocked(organizationID) {
		return OrganizationAssignment{}, false, nil
	}
	if !s.organizationInSubtreeLocked(organizationID, assignment.OrganizationID) {
		return OrganizationAssignment{}, false, nil
	}
	return assignment, true, nil
}

func (s *Store) ListOrganizationChildren(ctx context.Context, parentOrganizationID string) ([]Organization, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	out := []Organization{}
	for _, org := range s.data.Organizations {
		if org.ParentOrganizationID == parentOrganizationID {
			out = append(out, org)
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

func (s *Store) OrganizationPath(ctx context.Context, id string) ([]Organization, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	path := []Organization{}
	seen := map[string]bool{}
	current := strings.TrimSpace(id)
	for current != "" && !seen[current] {
		seen[current] = true
		found := false
		for _, org := range s.data.Organizations {
			if org.ID == current {
				path = append(path, org)
				current = org.ParentOrganizationID
				found = true
				break
			}
		}
		if !found {
			return nil, nil
		}
	}
	for i, j := 0, len(path)-1; i < j; i, j = i+1, j-1 {
		path[i], path[j] = path[j], path[i]
	}
	return path, nil
}

func (s *Store) OrganizationDescendantCount(ctx context.Context, id string) (int, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return 0, err
	}
	defer s.mu.RUnlock()
	reachable := newOrganizationHierarchy(s.data.Organizations).descendants(id)
	count := 0
	for _, org := range s.data.Organizations {
		if org.ID != id && reachable[org.ID] {
			count++
		}
	}
	return count, nil
}

func (s *Store) OrganizationInSubtree(ctx context.Context, targetID, ancestorID string) (bool, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return false, err
	}
	defer s.mu.RUnlock()
	return s.organizationInSubtreeLocked(strings.TrimSpace(targetID), strings.TrimSpace(ancestorID)), nil
}

func (s *Store) MoveOrganization(ctx context.Context, id, parentOrganizationID string) (Organization, error) {
	id = strings.TrimSpace(id)
	parentOrganizationID = strings.TrimSpace(parentOrganizationID)
	if id == "" || parentOrganizationID == "" {
		return Organization{}, errors.New("Organisation und übergeordnete Organisation sind erforderlich")
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return Organization{}, lockErr
	}
	defer s.mu.Unlock()
	orgIndex := -1
	parentIndex := -1
	for i := range s.data.Organizations {
		if s.data.Organizations[i].ID == id {
			orgIndex = i
		}
		if s.data.Organizations[i].ID == parentOrganizationID {
			parentIndex = i
		}
	}
	if orgIndex < 0 {
		return Organization{}, errors.New("Organisation wurde nicht gefunden")
	}
	if parentIndex < 0 || !s.data.Organizations[parentIndex].Enabled {
		return Organization{}, errors.New("Übergeordnete Organisation wurde nicht gefunden oder ist archiviert")
	}
	if s.data.Organizations[orgIndex].System || id == DefaultOrganizationID {
		return Organization{}, errors.New("Root-Organisation kann nicht verschoben werden")
	}
	if !s.data.Organizations[orgIndex].Enabled {
		return Organization{}, errors.New("Archivierte Organisationen müssen vor dem Verschieben wiederhergestellt werden")
	}
	if id == parentOrganizationID {
		return Organization{}, errors.New("Eine Organisation kann nicht ihr eigener Parent sein")
	}
	if s.organizationInSubtreeLocked(parentOrganizationID, id) {
		return Organization{}, errors.New("Ziel liegt innerhalb des zu verschiebenden Teilbaums")
	}
	if s.data.Organizations[orgIndex].ParentOrganizationID == parentOrganizationID {
		return s.data.Organizations[orgIndex], nil
	}
	before := cloneState(s.data)
	s.data.Organizations[orgIndex].ParentOrganizationID = parentOrganizationID
	s.data.Organizations[orgIndex].UpdatedAt = now()
	// Moving a subtree can revoke an ancestor user's access to an active descendant
	// session. Rehome only sessions that no longer lie below the user's home org.
	for i := range s.data.Sessions {
		assignment, ok := s.organizationAssignmentLocked(s.data.Sessions[i].UserID)
		if !ok || !assignment.Enabled {
			continue
		}
		if !s.organizationInSubtreeLocked(s.data.Sessions[i].OrganizationID, assignment.OrganizationID) {
			s.data.Sessions[i].OrganizationID = assignment.OrganizationID
		}
	}
	if err := s.persistMutationLocked(before); err != nil {
		return Organization{}, err
	}
	return s.data.Organizations[orgIndex], nil
}

func (s *Store) ArchiveOrganization(ctx context.Context, id string) (Organization, error) {
	id = strings.TrimSpace(id)
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return Organization{}, lockErr
	}
	defer s.mu.Unlock()
	index := -1
	for i := range s.data.Organizations {
		if s.data.Organizations[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return Organization{}, errors.New("Organisation wurde nicht gefunden")
	}
	org := s.data.Organizations[index]
	if org.System || org.ID == DefaultOrganizationID {
		return Organization{}, errors.New("Root-Organisation kann nicht archiviert werden")
	}
	if !org.Enabled {
		return org, nil
	}
	for _, child := range s.data.Organizations {
		if child.ParentOrganizationID == id {
			return Organization{}, errors.New("Organisation mit Unterorganisationen kann nicht archiviert werden; verschiebe oder archiviere die Kinder zuerst")
		}
	}
	for _, membership := range s.data.OrganizationAssignments {
		if membership.OrganizationID == id {
			return Organization{}, errors.New("Organisation mit direkt zugeordneten Identitäten kann nicht archiviert werden; verschiebe die Identitäten zuerst")
		}
	}
	before := cloneState(s.data)
	t := now()
	s.data.Organizations[index].Enabled = false
	s.data.Organizations[index].ArchivedAt = t
	s.data.Organizations[index].UpdatedAt = t
	for i := range s.data.Sessions {
		if s.data.Sessions[i].OrganizationID != id {
			continue
		}
		assignment, ok := s.organizationAssignmentLocked(s.data.Sessions[i].UserID)
		if ok && assignment.Enabled && assignment.OrganizationID != id && s.organizationEnabledLocked(assignment.OrganizationID) {
			s.data.Sessions[i].OrganizationID = assignment.OrganizationID
		}
	}
	if err := s.persistMutationLocked(before); err != nil {
		return Organization{}, err
	}
	return s.data.Organizations[index], nil
}

func (s *Store) RestoreOrganization(ctx context.Context, id string) (Organization, error) {
	id = strings.TrimSpace(id)
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return Organization{}, lockErr
	}
	defer s.mu.Unlock()
	index := -1
	for i := range s.data.Organizations {
		if s.data.Organizations[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return Organization{}, errors.New("Organisation wurde nicht gefunden")
	}
	org := s.data.Organizations[index]
	if org.Enabled {
		return org, nil
	}
	if org.System || org.ID == DefaultOrganizationID {
		return Organization{}, errors.New("Root-Organisation ist immer aktiv")
	}
	if !s.organizationEnabledLocked(org.ParentOrganizationID) {
		return Organization{}, errors.New("Übergeordnete Organisation muss vor der Wiederherstellung aktiv sein")
	}
	before := cloneState(s.data)
	s.data.Organizations[index].Enabled = true
	s.data.Organizations[index].ArchivedAt = ""
	s.data.Organizations[index].UpdatedAt = now()
	if err := s.persistMutationLocked(before); err != nil {
		return Organization{}, err
	}
	return s.data.Organizations[index], nil
}

func (s *Store) DeleteOrganization(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	index := -1
	var org Organization
	for i := range s.data.Organizations {
		if s.data.Organizations[i].ID == id {
			index = i
			org = s.data.Organizations[i]
			break
		}
	}
	if index < 0 {
		return errors.New("Organisation wurde nicht gefunden")
	}
	if org.System || org.ID == DefaultOrganizationID {
		return errors.New("Root-Organisation kann nicht gelöscht werden")
	}
	if org.Enabled {
		return errors.New("Organisation muss vor dem Löschen archiviert werden")
	}
	for _, child := range s.data.Organizations {
		if child.ParentOrganizationID == id {
			return errors.New("Organisation mit Unterorganisationen kann nicht gelöscht werden")
		}
	}
	for _, membership := range s.data.OrganizationAssignments {
		if membership.OrganizationID == id {
			return errors.New("Organisation mit direkt zugeordneten Identitäten kann nicht gelöscht werden")
		}
	}
	for _, group := range s.data.Groups {
		if group.OrganizationID == id {
			return errors.New("Organisation mit Organisationsgruppen kann nicht gelöscht werden")
		}
	}
	for _, bundle := range s.data.OrganizationBundles {
		if bundle.OrganizationID == id {
			return errors.New("Organisation mit App-Zuordnungen kann nicht gelöscht werden")
		}
	}
	for _, setting := range s.data.SettingValues {
		if setting.Scope == SettingScopeOrganization && setting.OwnerID == id {
			return errors.New("Organisation mit Organisationseinstellungen oder Branding kann nicht gelöscht werden")
		}
	}
	for _, file := range s.data.Files {
		if file.OrganizationID == id {
			return errors.New("Organisation mit Dateien kann nicht gelöscht werden")
		}
	}
	for _, secret := range s.data.Secrets {
		if secret.OrganizationID == id {
			return errors.New("Organisation mit Secrets kann nicht gelöscht werden")
		}
	}
	for _, byID := range s.data.Entities {
		for _, entity := range byID {
			if entity.OrganizationID == id {
				return errors.New("Organisation mit Entitäten kann nicht gelöscht werden")
			}
		}
	}
	for _, notification := range s.data.Notifications {
		if notification.OrganizationID == id {
			return errors.New("Organisation mit Benachrichtigungen kann nicht gelöscht werden")
		}
	}
	before := cloneState(s.data)
	s.data.Organizations = append(s.data.Organizations[:index], s.data.Organizations[index+1:]...)
	if err := s.persistMutationLocked(before); err != nil {
		return err
	}
	return nil
}

func (s *Store) CreateOrganization(ctx context.Context, name, slug string) (Organization, error) {
	return s.CreateOrganizationUnder(ctx, name, slug, DefaultOrganizationID)
}

func (s *Store) CreateOrganizationUnder(ctx context.Context, name, slug, parentOrganizationID string) (Organization, error) {
	name = strings.TrimSpace(name)
	slug = normalizeUsername(slug)
	parentOrganizationID = strings.TrimSpace(parentOrganizationID)
	if name == "" {
		return Organization{}, errors.New("Organisationsname ist erforderlich")
	}
	if slug == "" {
		slug = strings.ReplaceAll(strings.ToLower(name), " ", "-")
	}
	if parentOrganizationID == "" {
		parentOrganizationID = DefaultOrganizationID
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return Organization{}, lockErr
	}
	defer s.mu.Unlock()
	if effectiveEdition(s.data.Edition) == EditionBasic {
		return Organization{}, ErrBasicOrganizationLimit
	}
	if !s.organizationEnabledLocked(parentOrganizationID) {
		return Organization{}, errors.New("Übergeordnete Organisation wurde nicht gefunden oder ist deaktiviert")
	}
	for _, org := range s.data.Organizations {
		if strings.EqualFold(org.Slug, slug) {
			return Organization{}, errors.New("Organisations-Slug ist bereits vergeben")
		}
	}
	before := cloneState(s.data)
	t := now()
	org := Organization{ID: "org-" + randomID(), ParentOrganizationID: parentOrganizationID, Slug: slug, Name: name, Enabled: true, CreatedAt: t, UpdatedAt: t}
	s.data.Organizations = append(s.data.Organizations, org)
	if err := s.persistMutationLocked(before); err != nil {
		return Organization{}, err
	}
	return org, nil
}

func (s *Store) UpdateOrganization(ctx context.Context, id, name string, enabled bool) (Organization, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Organization{}, errors.New("Organisationsname ist erforderlich")
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return Organization{}, lockErr
	}
	defer s.mu.Unlock()
	for i := range s.data.Organizations {
		if s.data.Organizations[i].ID == id {
			if s.data.Organizations[i].System && !enabled {
				return Organization{}, errors.New("Standardorganisation kann nicht deaktiviert werden")
			}
			before := cloneState(s.data)
			s.data.Organizations[i].Name = name
			s.data.Organizations[i].Enabled = enabled
			s.data.Organizations[i].UpdatedAt = now()
			if err := s.persistMutationLocked(before); err != nil {
				return Organization{}, err
			}
			return s.data.Organizations[i], nil
		}
	}
	return Organization{}, errors.New("Organisation wurde nicht gefunden")
}

func (s *Store) ListOrganizationAssignments(ctx context.Context, organizationID string) ([]OrganizationAssignment, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	out := []OrganizationAssignment{}
	for _, m := range s.data.OrganizationAssignments {
		if m.OrganizationID == organizationID {
			m.GroupIDs = append([]string(nil), m.GroupIDs...)
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UserID < out[j].UserID })
	return out, nil
}

// SetOrganizationAssignment is the canonical organization-assignment operation. A user has
// exactly one direct organization assignment. Reassigning atomically moves that
// assignment and rehomes sessions that would otherwise point outside the new subtree.
func (s *Store) SetOrganizationAssignment(ctx context.Context, organizationID, userID, role string, groupIDs []string) (OrganizationAssignment, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return OrganizationAssignment{}, lockErr
	}
	defer s.mu.Unlock()
	if !s.organizationEnabledLocked(organizationID) {
		return OrganizationAssignment{}, errors.New("Organisation wurde nicht gefunden oder ist deaktiviert")
	}
	if !s.userExistsLocked(userID) {
		return OrganizationAssignment{}, errors.New("Benutzer wurde nicht gefunden")
	}
	role = normalizeOrganizationRole(role)
	before := cloneState(s.data)
	t := now()
	var previous *OrganizationAssignment
	for i := range s.data.OrganizationAssignments {
		if s.data.OrganizationAssignments[i].UserID == userID {
			copy := s.data.OrganizationAssignments[i]
			previous = &copy
			break
		}
	}
	if previous != nil && (previous.OrganizationID != organizationID || role != "admin") && previous.Role == "admin" && previous.Enabled && s.organizationAdminCountLocked(previous.OrganizationID) <= 1 {
		return OrganizationAssignment{}, errors.New("Der letzte aktive Organisationsadministrator kann nicht in eine andere Organisation verschoben werden")
	}
	filtered := s.data.OrganizationAssignments[:0]
	for _, membership := range s.data.OrganizationAssignments {
		if membership.UserID != userID {
			filtered = append(filtered, membership)
		}
	}
	s.data.OrganizationAssignments = filtered
	createdAt := t
	if previous != nil && previous.OrganizationID == organizationID && previous.CreatedAt != "" {
		createdAt = previous.CreatedAt
	}
	m := OrganizationAssignment{OrganizationID: organizationID, UserID: userID, Role: role, Enabled: true, GroupIDs: s.normalizeOrganizationGroupIDsLocked(organizationID, groupIDs), CreatedAt: createdAt, UpdatedAt: t}
	s.data.OrganizationAssignments = append(s.data.OrganizationAssignments, m)
	for i := range s.data.Sessions {
		if s.data.Sessions[i].UserID != userID {
			continue
		}
		if !s.organizationInSubtreeLocked(s.data.Sessions[i].OrganizationID, organizationID) {
			s.data.Sessions[i].OrganizationID = organizationID
		}
	}
	if err := s.persistMutationLocked(before); err != nil {
		return OrganizationAssignment{}, err
	}
	return m, nil
}

func (s *Store) ContextualUser(ctx context.Context, userID, organizationID string) (PublicUser, bool, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return PublicUser{}, false, err
	}
	defer s.mu.RUnlock()
	for _, base := range s.data.Users {
		if base.ID == userID && base.Enabled {
			contextual, ok := s.contextualUserLocked(base, organizationID)
			return contextual, ok, nil
		}
	}
	return PublicUser{}, false, nil
}

func (s *Store) SetSessionOrganization(ctx context.Context, sessionID, userID, organizationID string) (PublicSession, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return PublicSession{}, lockErr
	}
	defer s.mu.Unlock()
	assignment, ok := s.organizationAssignmentLocked(userID)
	if !ok || !assignment.Enabled || !s.organizationEnabledLocked(organizationID) || !s.organizationInSubtreeLocked(organizationID, assignment.OrganizationID) {
		return PublicSession{}, errors.New("Organisation liegt außerhalb des dem Benutzer zugeordneten Organisationsbaums")
	}
	for i := range s.data.Sessions {
		if s.data.Sessions[i].ID == sessionID && s.data.Sessions[i].UserID == userID {
			before := cloneState(s.data)
			s.data.Sessions[i].OrganizationID = organizationID
			if err := s.persistMutationLocked(before); err != nil {
				return PublicSession{}, err
			}
			return publicSession(s.data.Sessions[i]), nil
		}
	}
	return PublicSession{}, errors.New("Sitzung wurde nicht gefunden")
}

func (s *Store) ListOrganizationGroups(ctx context.Context, organizationID string) ([]Group, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	out := []Group{}
	for _, g := range s.data.Groups {
		if g.OrganizationID == organizationID {
			c := cloneGroup(g)
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}
func (s *Store) CreateOrganizationGroup(ctx context.Context, organizationID, name, description string, permissions []string, memberGroupIDs ...[]string) (Group, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return Group{}, lockErr
	}
	defer s.mu.Unlock()
	name = strings.TrimSpace(name)
	if name == "" {
		return Group{}, errors.New("Gruppenname ist erforderlich")
	}
	for _, g := range s.data.Groups {
		if g.OrganizationID == organizationID && strings.EqualFold(g.Name, name) {
			return Group{}, errors.New("Gruppenname ist bereits vergeben")
		}
	}
	before := cloneState(s.data)
	t := now()
	g := Group{ID: "grp-" + randomID(), OrganizationID: organizationID, Name: name, Description: strings.TrimSpace(description), Permissions: normalizePermissions(permissions), CreatedAt: t, UpdatedAt: t}
	if len(memberGroupIDs) > 0 {
		members, err := s.memberGroupsLocked(g, memberGroupIDs[0])
		if err != nil {
			return Group{}, err
		}
		g.MemberGroupIDs = members
	}
	s.data.Groups = append(s.data.Groups, g)
	if err := s.persistMutationLocked(before); err != nil {
		return Group{}, err
	}
	return cloneGroup(g), nil
}
func (s *Store) UpdateOrganizationGroup(ctx context.Context, organizationID, id, name, description string, permissions []string, memberGroupIDs ...[]string) (Group, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return Group{}, lockErr
	}
	defer s.mu.Unlock()
	name = strings.TrimSpace(name)
	if name == "" {
		return Group{}, errors.New("Gruppenname ist erforderlich")
	}
	for i := range s.data.Groups {
		g := &s.data.Groups[i]
		if g.ID == id && g.OrganizationID == organizationID {
			if g.System {
				return Group{}, errors.New("Systemgruppe kann nicht geändert werden")
			}
			var members []string
			if len(memberGroupIDs) > 0 && memberGroupIDs[0] != nil {
				var err error
				members, err = s.memberGroupsLocked(*g, memberGroupIDs[0])
				if err != nil {
					return Group{}, err
				}
			}
			before := cloneState(s.data)
			if members != nil {
				g.MemberGroupIDs = members
			}
			g.Name = name
			g.Description = strings.TrimSpace(description)
			g.Permissions = normalizePermissions(permissions)
			g.UpdatedAt = now()
			if err := s.persistMutationLocked(before); err != nil {
				return Group{}, err
			}
			return cloneGroup(*g), nil
		}
	}
	return Group{}, errors.New("Gruppe wurde nicht gefunden")
}
func (s *Store) DeleteOrganizationGroup(ctx context.Context, organizationID, id string) error {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	for i, g := range s.data.Groups {
		if g.ID == id && g.OrganizationID == organizationID {
			if g.System {
				return errors.New("Systemgruppe kann nicht gelöscht werden")
			}
			before := cloneState(s.data)
			s.data.Groups = append(s.data.Groups[:i], s.data.Groups[i+1:]...)
			s.removeGroupReferencesLocked(id)
			return s.persistMutationLocked(before)
		}
	}
	return errors.New("Gruppe wurde nicht gefunden")
}

func (s *Store) AssignOrganizationBundle(ctx context.Context, organizationID, installationID, bundleID string, enabled bool) (OrganizationBundle, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return OrganizationBundle{}, lockErr
	}
	defer s.mu.Unlock()
	if !s.organizationExistsLocked(organizationID) {
		return OrganizationBundle{}, errors.New("Organisation wurde nicht gefunden")
	}
	before := cloneState(s.data)
	t := now()
	for i := range s.data.OrganizationBundles {
		b := &s.data.OrganizationBundles[i]
		if b.OrganizationID == organizationID && b.InstallationID == installationID {
			b.BundleID = bundleID
			b.Enabled = enabled
			b.UpdatedAt = t
			if err := s.persistMutationLocked(before); err != nil {
				return OrganizationBundle{}, err
			}
			return *b, nil
		}
	}
	b := OrganizationBundle{OrganizationID: organizationID, InstallationID: installationID, BundleID: bundleID, Enabled: enabled, CreatedAt: t, UpdatedAt: t}
	s.data.OrganizationBundles = append(s.data.OrganizationBundles, b)
	if err := s.persistMutationLocked(before); err != nil {
		return OrganizationBundle{}, err
	}
	return b, nil
}
func (s *Store) UnassignOrganizationBundle(ctx context.Context, organizationID, installationID string) error {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	for i, b := range s.data.OrganizationBundles {
		if b.OrganizationID == organizationID && b.InstallationID == installationID {
			before := cloneState(s.data)
			s.data.OrganizationBundles = append(s.data.OrganizationBundles[:i], s.data.OrganizationBundles[i+1:]...)
			return s.persistMutationLocked(before)
		}
	}
	return nil
}

// UnassignAllOrganizationBundlesByInstallation revokes an installation across
// every organization in one persisted mutation. In particular this prevents
// a later reinstall of the same ID from reviving old audience grants.
func (s *Store) UnassignAllOrganizationBundlesByInstallation(ctx context.Context, installationID string) (int, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return 0, lockErr
	}
	defer s.mu.Unlock()
	installationID = strings.TrimSpace(installationID)
	if installationID == "" {
		return 0, errors.New("Installations-ID fehlt")
	}
	before := cloneState(s.data)
	kept := make([]OrganizationBundle, 0, len(s.data.OrganizationBundles))
	removed := 0
	for _, assigned := range s.data.OrganizationBundles {
		if assigned.InstallationID == installationID {
			removed++
			continue
		}
		kept = append(kept, assigned)
	}
	if removed == 0 {
		return 0, nil
	}
	s.data.OrganizationBundles = kept
	if err := s.persistMutationLocked(before); err != nil {
		return 0, err
	}
	return removed, nil
}

func (s *Store) ListOrganizationBundles(ctx context.Context, organizationID string) ([]OrganizationBundle, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	out := []OrganizationBundle{}
	for _, b := range s.data.OrganizationBundles {
		if b.OrganizationID == organizationID {
			b.AllowedUserIDs = append([]string(nil), b.AllowedUserIDs...)
			b.AllowedGroupIDs = append([]string(nil), b.AllowedGroupIDs...)
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].InstallationID < out[j].InstallationID })
	return out, nil
}
func (s *Store) OrganizationBundleAllowed(ctx context.Context, organizationID, bundleID string) (bool, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return false, err
	}
	defer s.mu.RUnlock()
	for _, b := range s.data.OrganizationBundles {
		if b.OrganizationID == organizationID && b.BundleID == bundleID && b.Enabled {
			return true, nil
		}
	}
	return false, nil
}

// SetOrganizationBundleAudience restricts an assigned installation to explicitly
// selected principals. Older installations default to "all" without migration.
// Validation and persistence happen under one store lock for safe concurrent use.
func (s *Store) SetOrganizationBundleAudience(ctx context.Context, orgID, installationID, mode string, userIDs, groupIDs []string) (OrganizationBundle, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return OrganizationBundle{}, lockErr
	}
	defer s.mu.Unlock()
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "all" && mode != "selected" {
		return OrganizationBundle{}, errors.New("Ungültiger App-Freigabemodus")
	}
	if !s.organizationExistsLocked(orgID) {
		return OrganizationBundle{}, errors.New("Organisation ist nicht verfügbar")
	}
	idx := -1
	for i, item := range s.data.OrganizationBundles {
		if item.OrganizationID == orgID && item.InstallationID == installationID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return OrganizationBundle{}, errors.New("Installation ist dieser Organisation nicht zugeordnet")
	}
	unique := func(ids []string) []string {
		out := []string{}
		seen := map[string]bool{}
		for _, value := range ids {
			id := strings.TrimSpace(value)
			if id != "" && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
		sort.Strings(out)
		return out
	}
	users, groups := unique(userIDs), unique(groupIDs)
	if mode == "all" {
		users, groups = nil, nil
	}
	for _, id := range users {
		a, ok := s.organizationAssignmentLocked(id)
		if !ok || !a.Enabled || !s.userExistsLocked(id) || !s.organizationInSubtreeLocked(orgID, a.OrganizationID) {
			return OrganizationBundle{}, errors.New("Benutzer ist kein berechtigtes Mitglied dieses Organisationszweiges: " + id)
		}
	}
	for _, id := range groups {
		found := false
		for _, g := range s.data.Groups {
			if g.ID == id && g.OrganizationID != "" && s.organizationInSubtreeLocked(orgID, g.OrganizationID) {
				found = true
				break
			}
		}
		if !found {
			return OrganizationBundle{}, errors.New("Gruppe gehört nicht zu diesem Organisationszweig: " + id)
		}
	}
	before := cloneState(s.data)
	item := &s.data.OrganizationBundles[idx]
	item.AudienceMode = mode
	item.AllowedUserIDs = users
	item.AllowedGroupIDs = groups
	item.UpdatedAt = now()
	if err := s.persistMutationLocked(before); err != nil {
		return OrganizationBundle{}, err
	}
	result := *item
	result.AllowedUserIDs = append([]string(nil), item.AllowedUserIDs...)
	result.AllowedGroupIDs = append([]string(nil), item.AllowedGroupIDs...)
	return result, nil
}

// OrganizationAppAllowedForUser enforces an app audience in the actual active
// organization; global technical admin bypass is handled by the server only.
func (s *Store) OrganizationAppAllowedForUser(ctx context.Context, user PublicUser, bundleID string) (bool, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return false, err
	}
	defer s.mu.RUnlock()
	return s.organizationAppAllowedLocked(user, bundleID, false), nil
}

func (s *Store) organizationAppAllowedLocked(user PublicUser, bundleID string, admin bool) bool {
	if user.OrganizationID == "" || !s.organizationExistsLocked(user.OrganizationID) || !s.userExistsLocked(user.ID) {
		return false
	}
	membership, ok := s.organizationAssignmentLocked(user.ID)
	if !ok || !membership.Enabled || !s.organizationInSubtreeLocked(user.OrganizationID, membership.OrganizationID) {
		return false
	}
	membership.GroupIDs = EffectiveGroupIDs(s.data.Groups, membership.GroupIDs, membership.OrganizationID, false)
	for _, item := range s.data.OrganizationBundles {
		if item.BundleID == bundleID && s.organizationBundleAudienceAllowsLocked(item, user, membership, admin) {
			return true
		}
	}
	return false
}

func (s *Store) organizationBundleAudienceAllowsLocked(item OrganizationBundle, user PublicUser, membership OrganizationAssignment, admin bool) bool {
	if item.OrganizationID != user.OrganizationID || !item.Enabled {
		return false
	}
	if admin || item.AudienceMode != "selected" {
		return true
	}
	for _, id := range item.AllowedUserIDs {
		if id == user.ID {
			return true
		}
	}
	for _, permitted := range item.AllowedGroupIDs {
		for _, id := range membership.GroupIDs {
			if id == permitted {
				return true
			}
		}
	}
	return false
}

func (s *Store) organizationExistsLocked(id string) bool {
	for _, o := range s.data.Organizations {
		if o.ID == id && o.Enabled {
			return true
		}
	}
	return false
}
func (s *Store) userExistsLocked(id string) bool {
	for _, u := range s.data.Users {
		if u.ID == id && u.Enabled {
			return true
		}
	}
	return false
}
func (s *Store) organizationAdminCountLocked(orgID string) int {
	n := 0
	for _, m := range s.data.OrganizationAssignments {
		if m.OrganizationID == orgID && m.Enabled && m.Role == "admin" {
			n++
		}
	}
	return n
}
func (s *Store) normalizeOrganizationGroupIDsLocked(orgID string, ids []string) []string {
	known := map[string]bool{}
	for _, g := range s.data.Groups {
		// These groups are platform identities, not organization grants,
		// even when the organization is the default root tenant.
		if g.OrganizationID == orgID && g.ID != "nelvi-administrators" && g.ID != "nelvi-users" {
			known[g.ID] = true
		}
	}
	seen := map[string]bool{}
	out := []string{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if known[id] && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}
func removeString(values []string, needle string) []string {
	out := values[:0]
	for _, v := range values {
		if v != needle {
			out = append(out, v)
		}
	}
	return out
}

func (s *Store) ensureOrganizationFoundationLocked() bool {
	changed := false
	t := now()
	found := false
	for i := range s.data.Organizations {
		org := &s.data.Organizations[i]
		if org.ID == DefaultOrganizationID {
			found = true
			if !org.Enabled {
				org.Enabled = true
				changed = true
			}
			if !org.System {
				org.System = true
				changed = true
			}
			if org.ParentOrganizationID != "" {
				org.ParentOrganizationID = ""
				changed = true
			}
			if strings.TrimSpace(org.Slug) == "" {
				org.Slug = "default"
				changed = true
			}
			if strings.TrimSpace(org.Name) == "" {
				org.Name = "Default"
				changed = true
			}
		}
	}
	if !found {
		s.data.Organizations = append(s.data.Organizations, Organization{ID: DefaultOrganizationID, Slug: "default", Name: "Default", Enabled: true, System: true, CreatedAt: t, UpdatedAt: t})
		changed = true
	}
	for i := range s.data.Organizations {
		if s.data.Organizations[i].ID != DefaultOrganizationID && strings.TrimSpace(s.data.Organizations[i].ParentOrganizationID) == "" {
			s.data.Organizations[i].ParentOrganizationID = DefaultOrganizationID
			changed = true
		}
	}
	for i := range s.data.Groups {
		if s.data.Groups[i].OrganizationID == "" {
			s.data.Groups[i].OrganizationID = DefaultOrganizationID
			changed = true
		}
	}
	assignmentChanged, report := s.ensureSingleOrganizationAssignmentsLocked()
	report.LegacyStateRecords = s.legacyOrganizationAssignmentRecords
	if report.LegacyStateRecords > 0 {
		assignmentChanged = true // rewrite legacy organizationMemberships as canonical organizationAssignments
	}
	report.Applied = assignmentChanged
	s.organizationMigrationReport = report
	if assignmentChanged {
		changed = true
	}
	return changed
}

func (s *Store) OrganizationMigrationReport(ctx context.Context) (OrganizationMigrationReport, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return OrganizationMigrationReport{}, err
	}
	defer s.mu.RUnlock()
	report := s.organizationMigrationReport
	report.Decisions = append([]OrganizationMigrationDecision(nil), report.Decisions...)
	for i := range report.Decisions {
		report.Decisions[i].RemovedOrganizationIDs = append([]string(nil), report.Decisions[i].RemovedOrganizationIDs...)
	}
	return report, nil
}

func assignmentMigrationBetter(user User, candidate, current OrganizationAssignment) bool {
	if user.Role == "admin" {
		if candidate.OrganizationID == DefaultOrganizationID && current.OrganizationID != DefaultOrganizationID {
			return true
		}
		if current.OrganizationID == DefaultOrganizationID && candidate.OrganizationID != DefaultOrganizationID {
			return false
		}
	} else {
		if candidate.OrganizationID != DefaultOrganizationID && current.OrganizationID == DefaultOrganizationID {
			return true
		}
		if current.OrganizationID != DefaultOrganizationID && candidate.OrganizationID == DefaultOrganizationID {
			return false
		}
	}
	if candidate.UpdatedAt != current.UpdatedAt {
		return candidate.UpdatedAt > current.UpdatedAt
	}
	if candidate.CreatedAt != current.CreatedAt {
		return candidate.CreatedAt > current.CreatedAt
	}
	return candidate.OrganizationID < current.OrganizationID
}

func assignmentMigrationReason(user User, chosen OrganizationAssignment, candidates []OrganizationAssignment) string {
	if len(candidates) <= 1 {
		return "single-valid-assignment"
	}
	if user.Role == "admin" && chosen.OrganizationID == DefaultOrganizationID {
		return "global-admin-root-preferred"
	}
	if user.Role != "admin" && chosen.OrganizationID != DefaultOrganizationID {
		return "non-root-preferred"
	}
	return "latest-deterministic-assignment"
}

func (s *Store) ensureSingleOrganizationAssignmentsLocked() (bool, OrganizationMigrationReport) {
	report := OrganizationMigrationReport{}
	users := map[string]User{}
	for _, user := range s.data.Users {
		users[user.ID] = user
	}
	enabledOrganizations := map[string]bool{}
	for _, org := range s.data.Organizations {
		if org.Enabled {
			enabledOrganizations[org.ID] = true
		}
	}
	candidates := map[string][]OrganizationAssignment{}
	for _, assignment := range s.data.OrganizationAssignments {
		if _, exists := users[assignment.UserID]; !exists || !enabledOrganizations[assignment.OrganizationID] {
			report.InvalidAssignmentsRemoved++
			continue
		}
		candidates[assignment.UserID] = append(candidates[assignment.UserID], assignment)
	}
	next := make([]OrganizationAssignment, 0, len(s.data.Users))
	chosenByUser := make(map[string]OrganizationAssignment, len(s.data.Users))
	for _, user := range s.data.Users {
		items := append([]OrganizationAssignment(nil), candidates[user.ID]...)
		if len(items) == 0 {
			role := "member"
			if user.Role == "admin" {
				role = "admin"
			}
			t := now()
			chosen := OrganizationAssignment{OrganizationID: DefaultOrganizationID, UserID: user.ID, Role: role, Enabled: true, GroupIDs: s.normalizeOrganizationGroupIDsLocked(DefaultOrganizationID, user.GroupIDs), CreatedAt: t, UpdatedAt: t}
			next = append(next, chosen)
			chosenByUser[user.ID] = chosen
			report.MissingAssignmentsCreated++
			report.Decisions = append(report.Decisions, OrganizationMigrationDecision{UserID: user.ID, KeptOrganizationID: chosen.OrganizationID, Reason: "missing-assignment-defaulted"})
			continue
		}
		chosen := items[0]
		for _, candidate := range items[1:] {
			if assignmentMigrationBetter(user, candidate, chosen) {
				chosen = candidate
			}
		}
		removed := make([]string, 0, len(items)-1)
		chosenSkipped := false
		for _, candidate := range items {
			if !chosenSkipped && reflect.DeepEqual(candidate, chosen) {
				chosenSkipped = true
				continue
			}
			removed = append(removed, candidate.OrganizationID)
		}
		sort.Strings(removed)
		if len(items) > 1 {
			report.DuplicateAssignmentsCollapsed += len(items) - 1
			report.Decisions = append(report.Decisions, OrganizationMigrationDecision{UserID: user.ID, KeptOrganizationID: chosen.OrganizationID, RemovedOrganizationIDs: removed, Reason: assignmentMigrationReason(user, chosen, items)})
		}
		if !chosen.Enabled {
			chosen.Enabled = true
			chosen.UpdatedAt = now()
			report.DisabledAssignmentsReactivated++
		}
		chosen.Role = normalizeOrganizationRole(chosen.Role)
		chosen.GroupIDs = s.normalizeOrganizationGroupIDsLocked(chosen.OrganizationID, chosen.GroupIDs)
		next = append(next, chosen)
		chosenByUser[user.ID] = chosen
	}
	for i := range s.data.Sessions {
		assignment, ok := chosenByUser[s.data.Sessions[i].UserID]
		if !ok {
			continue
		}
		if s.data.Sessions[i].OrganizationID == "" || !s.organizationInSubtreeLocked(s.data.Sessions[i].OrganizationID, assignment.OrganizationID) {
			s.data.Sessions[i].OrganizationID = assignment.OrganizationID
			report.SessionsRehomed++
		}
	}
	sort.Slice(report.Decisions, func(i, j int) bool { return report.Decisions[i].UserID < report.Decisions[j].UserID })
	assignmentsChanged := !reflect.DeepEqual(s.data.OrganizationAssignments, next)
	changed := assignmentsChanged || report.SessionsRehomed > 0 || report.InvalidAssignmentsRemoved > 0 || report.MissingAssignmentsCreated > 0 || report.DisabledAssignmentsReactivated > 0 || report.DuplicateAssignmentsCollapsed > 0
	if assignmentsChanged {
		s.data.OrganizationAssignments = next
	}
	return changed, report
}

func (s *Store) ensureDefaultOrganizationAssignmentForUserLocked(user User) bool {
	if _, ok := s.organizationAssignmentLocked(user.ID); ok {
		return false
	}
	role := "member"
	if user.Role == "admin" {
		role = "admin"
	}
	t := now()
	s.data.OrganizationAssignments = append(s.data.OrganizationAssignments, OrganizationAssignment{OrganizationID: DefaultOrganizationID, UserID: user.ID, Role: role, Enabled: true, GroupIDs: s.normalizeOrganizationGroupIDsLocked(DefaultOrganizationID, user.GroupIDs), CreatedAt: t, UpdatedAt: t})
	return true
}

func (s *Store) contextualUserLocked(base User, organizationID string) (PublicUser, bool) {
	out := s.effectivePublicUserLocked(base)
	assignment, ok := s.organizationAssignmentLocked(base.ID)
	if !ok || !assignment.Enabled {
		return PublicUser{}, false
	}
	out.HomeOrganizationID = assignment.OrganizationID
	if organizationID == "" {
		organizationID = assignment.OrganizationID
	}
	if !s.organizationEnabledLocked(organizationID) || !s.organizationInSubtreeLocked(organizationID, assignment.OrganizationID) {
		return PublicUser{}, false
	}
	out.OrganizationID = organizationID
	out.OrganizationRole = assignment.Role
	// Preserve both permission domains. GroupIDs remains the legacy combined view
	// for existing clients; authorization uses the explicit scoped fields.
	out.OrganizationGroupIDs = EffectiveGroupIDs(s.data.Groups, assignment.GroupIDs, assignment.OrganizationID, false)
	out.GroupIDs = append([]string(nil), out.GlobalGroupIDs...)
	seen := make(map[string]bool, len(out.GroupIDs))
	for _, id := range out.GroupIDs {
		seen[id] = true
	}
	for _, id := range out.OrganizationGroupIDs {
		if !seen[id] {
			out.GroupIDs = append(out.GroupIDs, id)
			seen[id] = true
		}
	}
	return out, true
}

func (s *Store) organizationAssignmentLocked(userID string) (OrganizationAssignment, bool) {
	for _, m := range s.data.OrganizationAssignments {
		if m.UserID == userID {
			m.GroupIDs = append([]string(nil), m.GroupIDs...)
			return m, true
		}
	}
	return OrganizationAssignment{}, false
}

func (s *Store) organizationEnabledLocked(id string) bool {
	for _, org := range s.data.Organizations {
		if org.ID == id {
			return org.Enabled
		}
	}
	return false
}

func (s *Store) organizationInSubtreeLocked(targetID, ancestorID string) bool {
	if targetID == "" || ancestorID == "" {
		return false
	}
	seen := map[string]bool{}
	current := targetID
	for current != "" && !seen[current] {
		if current == ancestorID {
			return true
		}
		seen[current] = true
		parent := ""
		for _, org := range s.data.Organizations {
			if org.ID == current {
				parent = org.ParentOrganizationID
				break
			}
		}
		current = parent
	}
	return false
}

func organizationDepthLocked(organizations []Organization, id string) int {
	depth := 0
	current := id
	seen := map[string]bool{}
	for current != "" && !seen[current] {
		seen[current] = true
		parent := ""
		for _, org := range organizations {
			if org.ID == current {
				parent = org.ParentOrganizationID
				break
			}
		}
		if parent == "" {
			break
		}
		depth++
		current = parent
	}
	return depth
}

// organizationHierarchy is a request-local view of the current state. The first
// ID wins, matching organizationInSubtreeLocked on malformed legacy duplicates.
// Traversal includes disabled intermediate nodes, as the historical semantics
// do; only the final list filters disabled organizations.
type organizationHierarchy struct {
	parent   map[string]string
	children map[string][]string
	depths   map[string]int
}

func newOrganizationHierarchy(organizations []Organization) *organizationHierarchy {
	h := &organizationHierarchy{
		parent:   make(map[string]string, len(organizations)),
		children: make(map[string][]string, len(organizations)),
		depths:   make(map[string]int, len(organizations)),
	}
	for _, org := range organizations {
		if _, exists := h.parent[org.ID]; exists {
			continue
		}
		h.parent[org.ID] = org.ParentOrganizationID
		h.children[org.ParentOrganizationID] = append(h.children[org.ParentOrganizationID], org.ID)
	}
	return h
}

// descendants includes root even when missing from the organization table:
// legacy assignments pointing at a missing parent behaved this way as well.
func (h *organizationHierarchy) descendants(root string) map[string]bool {
	result := make(map[string]bool)
	if root == "" {
		return result
	}
	result[root] = true
	queue := []string{root}
	for head := 0; head < len(queue); head++ {
		for _, child := range h.children[queue[head]] {
			if !result[child] {
				result[child] = true
				queue = append(queue, child)
			}
		}
	}
	return result
}

// depth exactly mirrors organizationDepthLocked, including missing ancestors
// and cyclic legacy data, but memoizes paths so sorting performs map lookups.
func (h *organizationHierarchy) depth(id string) int {
	if value, ok := h.depths[id]; ok {
		return value
	}
	path := make([]string, 0, 8)
	positions := make(map[string]int)
	current := id
	for current != "" {
		if value, ok := h.depths[current]; ok {
			for i := len(path) - 1; i >= 0; i-- {
				value++
				h.depths[path[i]] = value
			}
			return h.depths[id]
		}
		if start, found := positions[current]; found {
			cycleLength := len(path) - start
			for _, name := range path[start:] {
				h.depths[name] = cycleLength
			}
			value := cycleLength
			for i := start - 1; i >= 0; i-- {
				value++
				h.depths[path[i]] = value
			}
			return h.depths[id]
		}
		positions[current] = len(path)
		path = append(path, current)
		parent := h.parent[current]
		if parent == "" {
			value := 0
			h.depths[current] = value
			for i := len(path) - 2; i >= 0; i-- {
				value++
				h.depths[path[i]] = value
			}
			return h.depths[id]
		}
		current = parent
	}
	return 0
}

type OrganizationBundleSeed struct {
	InstallationID string
	BundleID       string
}

func (s *Store) InitializeOrganizationBundles(ctx context.Context, seeds []OrganizationBundleSeed) error {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	if s.data.OrganizationBundlesInitialized {
		return nil
	}
	before := cloneState(s.data)
	t := now()
	for _, seed := range seeds {
		if strings.TrimSpace(seed.InstallationID) == "" || strings.TrimSpace(seed.BundleID) == "" {
			continue
		}
		s.data.OrganizationBundles = append(s.data.OrganizationBundles, OrganizationBundle{OrganizationID: DefaultOrganizationID, InstallationID: seed.InstallationID, BundleID: seed.BundleID, Enabled: true, CreatedAt: t, UpdatedAt: t})
	}
	s.data.OrganizationBundlesInitialized = true
	return s.persistMutationLocked(before)
}
func (s *Store) ListAllOrganizationBundles(ctx context.Context) ([]OrganizationBundle, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	out := append([]OrganizationBundle(nil), s.data.OrganizationBundles...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].InstallationID == out[j].InstallationID {
			return out[i].OrganizationID < out[j].OrganizationID
		}
		return out[i].InstallationID < out[j].InstallationID
	})
	return out, nil
}

// PrincipalScopeAllowed resolves the target assignment and actor's subtree
// in the same revision, rather than composing two separately synchronized reads.
func (s *Store) PrincipalScopeAllowed(ctx context.Context, actorID, principalID string) (bool, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return false, err
	}
	defer s.mu.RUnlock()
	target, ok := s.organizationAssignmentLocked(principalID)
	if !ok || !target.Enabled {
		return false, nil
	}
	actor, ok := s.organizationAssignmentLocked(actorID)
	if !ok || !actor.Enabled || !s.organizationEnabledLocked(target.OrganizationID) {
		return false, nil
	}
	return s.organizationInSubtreeLocked(target.OrganizationID, actor.OrganizationID), nil
}
func (s *Store) HierarchyOrganizations(ctx context.Context, actorID string) ([]Organization, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	actor, ok := s.organizationAssignmentLocked(actorID)
	if !ok || !actor.Enabled {
		return nil, nil
	}
	out := []Organization{}
	for _, org := range s.data.Organizations {
		if s.organizationInSubtreeLocked(org.ID, actor.OrganizationID) {
			out = append(out, org)
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}
