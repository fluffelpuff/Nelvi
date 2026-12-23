package store

import (
	"context"
	"errors"
	"net"
	"sort"
	"strings"
)

// WorkspaceDomain is independent of Compose publication domains. Only a verified
// hostname is activated; unconfigured hosts keep legacy login behavior.
type WorkspaceDomain struct {
	ID                  string `json:"id"`
	Hostname            string `json:"hostname"`
	OwnerOrganizationID string `json:"ownerOrganizationId"`
	// Purpose separates Workspace sign-in authorities from centrally managed
	// Compose publication domains. Empty purpose is the pre-registry Workspace
	// value and remains compatible with existing installations.
	Purpose                string   `json:"purpose,omitempty"` // workspace | compose
	AccessMode             string   `json:"accessMode"`        // all | selected
	AllowedOrganizationIDs []string `json:"allowedOrganizationIds,omitempty"`
	IncludeDescendants     bool     `json:"includeDescendants,omitempty"`
	// ComposeAudienceMode applies only to purpose=compose. Organization access
	// and the selected user/group audience are both evaluated before a domain
	// can be assigned to a Compose site.
	ComposeAudienceMode      string   `json:"composeAudienceMode,omitempty"` // all | selected
	AllowedUserIDs           []string `json:"allowedUserIds,omitempty"`
	AllowedGroupIDs          []string `json:"allowedGroupIds,omitempty"`
	BrandingOrganizationID   string   `json:"brandingOrganizationId,omitempty"`
	ShowOrganizationSelector bool     `json:"showOrganizationSelector"`
	Status                   string   `json:"status"` // pending | verified
	VerificationToken        string   `json:"verificationToken,omitempty"`
	CreatedAt                string   `json:"createdAt"`
	UpdatedAt                string   `json:"updatedAt"`
}

type WorkspaceDomainDelegation struct {
	OrganizationID             string `json:"organizationId"`
	Manage                     bool   `json:"manage"`
	AllowExternalOrganizations bool   `json:"allowExternalOrganizations"`
}

var ErrWorkspaceDomainInvalid = errors.New("ungültige Workspace-Domain oder Organisationsfreigabe")
var ErrWorkspaceDomainConflict = errors.New("Workspace-Domain bereits vergeben")
var ErrWorkspaceDomainNotFound = errors.New("Workspace-Domain nicht gefunden")

func copyWorkspaceDomain(d WorkspaceDomain) WorkspaceDomain {
	d.Purpose = workspaceDomainPurpose(d)
	d.AllowedOrganizationIDs = append([]string(nil), d.AllowedOrganizationIDs...)
	d.AllowedUserIDs = append([]string(nil), d.AllowedUserIDs...)
	d.AllowedGroupIDs = append([]string(nil), d.AllowedGroupIDs...)
	return d
}

func workspaceDomainPurpose(d WorkspaceDomain) string {
	purpose := strings.ToLower(strings.TrimSpace(d.Purpose))
	if purpose == "" {
		return "workspace"
	}
	return purpose
}

func isWorkspaceLoginDomain(d WorkspaceDomain) bool {
	return workspaceDomainPurpose(d) == "workspace"
}

// WorkspaceDomainByHost performs an exact authority match. X-Forwarded-Host is
// deliberately ignored; deployments must preserve the public Host in the proxy.
func (s *Store) WorkspaceDomainByHost(ctx context.Context, authority string) (WorkspaceDomain, bool, error) {
	host, err := CanonicalComposeHost(authority)
	if err != nil {
		return WorkspaceDomain{}, false, nil
	}
	if err := s.mu.AcquireRead(ctx); err != nil {
		return WorkspaceDomain{}, false, err
	}
	defer s.mu.RUnlock()
	for _, d := range s.data.WorkspaceDomains {
		if isWorkspaceLoginDomain(d) && d.Hostname == host && d.Status == "verified" {
			return copyWorkspaceDomain(d), true, nil
		}
	}
	return WorkspaceDomain{}, false, nil
}

// ManagedDomainByHost looks up any centrally registered domain purpose. It is
// used by host routing to prevent a Compose-only domain from silently falling
// through to the legacy Workspace login listener.
func (s *Store) ManagedDomainByHost(ctx context.Context, authority string) (WorkspaceDomain, bool, error) {
	host, err := CanonicalComposeHost(authority)
	if err != nil {
		return WorkspaceDomain{}, false, nil
	}
	if err := s.mu.AcquireRead(ctx); err != nil {
		return WorkspaceDomain{}, false, err
	}
	defer s.mu.RUnlock()
	for _, d := range s.data.WorkspaceDomains {
		if d.Hostname == host {
			return copyWorkspaceDomain(d), true, nil
		}
	}
	return WorkspaceDomain{}, false, nil
}

func (s *Store) WorkspaceDomainByID(ctx context.Context, id string) (WorkspaceDomain, bool, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return WorkspaceDomain{}, false, err
	}
	defer s.mu.RUnlock()
	for _, d := range s.data.WorkspaceDomains {
		if d.ID == id {
			return copyWorkspaceDomain(d), true, nil
		}
	}
	return WorkspaceDomain{}, false, nil
}

func (s *Store) ListWorkspaceDomains(ctx context.Context) ([]WorkspaceDomain, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	domains := make([]WorkspaceDomain, 0, len(s.data.WorkspaceDomains))
	for _, d := range s.data.WorkspaceDomains {
		domains = append(domains, copyWorkspaceDomain(d))
	}
	sort.Slice(domains, func(i, j int) bool { return domains[i].Hostname < domains[j].Hostname })
	return domains, nil
}

// ListWorkspaceLoginDomains returns only domains that may be used as a
// Workspace sign-in authority. Compose-only entries remain in the shared
// Admin Center inventory but never influence Workspace host recognition.
func (s *Store) ListWorkspaceLoginDomains(ctx context.Context) ([]WorkspaceDomain, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	domains := make([]WorkspaceDomain, 0, len(s.data.WorkspaceDomains))
	for _, d := range s.data.WorkspaceDomains {
		if isWorkspaceLoginDomain(d) {
			domains = append(domains, copyWorkspaceDomain(d))
		}
	}
	sort.Slice(domains, func(i, j int) bool { return domains[i].Hostname < domains[j].Hostname })
	return domains, nil
}

func (s *Store) ListWorkspaceDomainDelegations(ctx context.Context) ([]WorkspaceDomainDelegation, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	return append([]WorkspaceDomainDelegation(nil), s.data.WorkspaceDomainDelegations...), nil
}

// DomainDelegationEffective checks every ancestor except the platform root;
// revoking a parent grant immediately disables grants in the child subtree.
func (s *Store) DomainDelegationEffective(ctx context.Context, orgID string) (WorkspaceDomainDelegation, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return WorkspaceDomainDelegation{}, err
	}
	defer s.mu.RUnlock()
	return s.domainDelegationEffectiveLocked(orgID, newOrganizationHierarchy(s.data.Organizations)), nil
}

func (s *Store) domainDelegationEffectiveLocked(orgID string, path *organizationHierarchy) WorkspaceDomainDelegation {
	result := WorkspaceDomainDelegation{OrganizationID: orgID}
	if orgID == "" || !s.organizationEnabledLocked(orgID) {
		return result
	}
	rootTree := path.descendants(DefaultOrganizationID)
	// Use the existing organization hierarchy and fail closed on broken chains.
	seen := map[string]bool{}
	for id := orgID; id != "" && id != DefaultOrganizationID; {
		if seen[id] {
			return WorkspaceDomainDelegation{OrganizationID: orgID}
		}
		seen[id] = true
		var current Organization
		exists := false
		for _, org := range s.data.Organizations {
			if org.ID == id {
				current = org
				exists = true
				break
			}
		}
		if !exists || !current.Enabled || !rootTree[id] {
			return WorkspaceDomainDelegation{OrganizationID: orgID}
		}
		found := false
		for _, grant := range s.data.WorkspaceDomainDelegations {
			if grant.OrganizationID == id && grant.Manage {
				if id == orgID {
					result.Manage = true
					result.AllowExternalOrganizations = grant.AllowExternalOrganizations
				}
				if !grant.AllowExternalOrganizations {
					result.AllowExternalOrganizations = false
				}
				found = true
				break
			}
		}
		if !found {
			return WorkspaceDomainDelegation{OrganizationID: orgID}
		}
		id = current.ParentOrganizationID
	}
	return result
}

func (s *Store) SetWorkspaceDomainDelegation(ctx context.Context, value WorkspaceDomainDelegation) (WorkspaceDomainDelegation, error) {
	value.OrganizationID = strings.TrimSpace(value.OrganizationID)
	if value.OrganizationID == DefaultOrganizationID || value.OrganizationID == "" || (!value.Manage && value.AllowExternalOrganizations) {
		return WorkspaceDomainDelegation{}, ErrWorkspaceDomainInvalid
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return WorkspaceDomainDelegation{}, lockErr
	}
	defer s.mu.Unlock()
	if !s.organizationEnabledLocked(value.OrganizationID) {
		return WorkspaceDomainDelegation{}, ErrWorkspaceDomainInvalid
	}
	before := cloneState(s.data)
	for i, existing := range s.data.WorkspaceDomainDelegations {
		if existing.OrganizationID == value.OrganizationID {
			s.data.WorkspaceDomainDelegations[i] = value
			if err := s.persistMutationLocked(before); err != nil {
				return WorkspaceDomainDelegation{}, err
			}
			return value, nil
		}
	}
	s.data.WorkspaceDomainDelegations = append(s.data.WorkspaceDomainDelegations, value)
	if err := s.persistMutationLocked(before); err != nil {
		return WorkspaceDomainDelegation{}, err
	}
	return value, nil
}

func (s *Store) validateWorkspaceDomainLocked(d WorkspaceDomain) error {
	purpose := workspaceDomainPurpose(d)
	if purpose != "workspace" && purpose != "compose" {
		return ErrWorkspaceDomainInvalid
	}
	if d.AccessMode != "all" && d.AccessMode != "selected" {
		return ErrWorkspaceDomainInvalid
	}
	if !s.organizationEnabledLocked(d.OwnerOrganizationID) {
		return ErrWorkspaceDomainInvalid
	}
	if d.AccessMode == "selected" && len(d.AllowedOrganizationIDs) == 0 {
		return ErrWorkspaceDomainInvalid
	}
	seen := map[string]bool{}
	for _, id := range d.AllowedOrganizationIDs {
		if id == "" || seen[id] || !s.organizationEnabledLocked(id) {
			return ErrWorkspaceDomainInvalid
		}
		seen[id] = true
	}
	if d.BrandingOrganizationID != "" && !s.organizationEnabledLocked(d.BrandingOrganizationID) {
		return ErrWorkspaceDomainInvalid
	}
	if purpose == "compose" {
		if d.ComposeAudienceMode != "all" && d.ComposeAudienceMode != "selected" {
			return ErrWorkspaceDomainInvalid
		}
		if d.ComposeAudienceMode == "selected" && len(d.AllowedUserIDs) == 0 && len(d.AllowedGroupIDs) == 0 {
			return ErrWorkspaceDomainInvalid
		}
		seenUsers := map[string]bool{}
		for _, id := range d.AllowedUserIDs {
			if id == "" || seenUsers[id] {
				return ErrWorkspaceDomainInvalid
			}
			seenUsers[id] = true
			membership, ok := s.organizationAssignmentLocked(id)
			if !ok || !membership.Enabled || !s.userExistsLocked(id) || !s.domainAllowsOrganizationLocked(d, membership.OrganizationID) {
				return ErrWorkspaceDomainInvalid
			}
		}
		seenGroups := map[string]bool{}
		for _, id := range d.AllowedGroupIDs {
			if id == "" || seenGroups[id] {
				return ErrWorkspaceDomainInvalid
			}
			seenGroups[id] = true
			found := false
			for _, group := range s.data.Groups {
				if group.ID == id && group.OrganizationID != "" && s.domainAllowsOrganizationLocked(d, group.OrganizationID) {
					found = true
					break
				}
			}
			if !found {
				return ErrWorkspaceDomainInvalid
			}
		}
	}
	return nil
}

func (s *Store) domainAllowsOrganizationLocked(d WorkspaceDomain, orgID string) bool {
	if orgID == "" || !s.organizationEnabledLocked(orgID) {
		return false
	}
	if d.AccessMode == "all" {
		return true
	}
	for _, allowed := range d.AllowedOrganizationIDs {
		if allowed == orgID || (d.IncludeDescendants && s.organizationInSubtreeLocked(orgID, allowed)) {
			return true
		}
	}
	return false
}

func (s *Store) composeDomainAudienceAllowsUserLocked(d WorkspaceDomain, userID, orgID string) bool {
	if !s.userExistsLocked(userID) {
		return false
	}
	if d.ComposeAudienceMode == "all" {
		return true
	}
	for _, allowed := range d.AllowedUserIDs {
		if allowed == userID {
			return true
		}
	}
	groups := map[string]bool{}
	if membership, ok := s.organizationAssignmentLocked(userID); ok && membership.Enabled {
		for _, id := range EffectiveGroupIDs(s.data.Groups, membership.GroupIDs, membership.OrganizationID, false) {
			groups[id] = true
		}
	} else {
		return false
	}
	for _, user := range s.data.Users {
		if user.ID == userID && user.Enabled {
			for _, id := range s.effectivePublicUserLocked(user).GlobalGroupIDs {
				groups[id] = true
			}
			break
		}
	}
	for _, allowed := range d.AllowedGroupIDs {
		if groups[allowed] {
			return true
		}
	}
	_ = orgID // organization membership is checked by the caller.
	return false
}

// ListComposeAvailableDomains returns only verified Compose domains granted
// to the active organization and to the user or one of their current groups.
// Membership and group grants are re-read from the coordinated store.
func (s *Store) ListComposeAvailableDomains(ctx context.Context, userID, orgID string) ([]WorkspaceDomain, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	membership, ok := s.organizationAssignmentLocked(userID)
	if !ok || !membership.Enabled || !s.organizationInSubtreeLocked(orgID, membership.OrganizationID) {
		return []WorkspaceDomain{}, nil
	}
	out := make([]WorkspaceDomain, 0)
	for _, d := range s.data.WorkspaceDomains {
		if workspaceDomainPurpose(d) != "compose" || d.Status != "verified" || !s.domainAllowsOrganizationLocked(d, orgID) {
			continue
		}
		if s.composeDomainAudienceAllowsUserLocked(d, userID, orgID) {
			out = append(out, copyWorkspaceDomain(d))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Hostname < out[j].Hostname })
	return out, nil
}

// ManagedDomainAvailableToOrganization reports the organization-level grant
// for any centrally registered domain purpose. It is intentionally broader
// than WorkspaceDomainAllowsOrganization, which only authorizes Workspace
// sign-in hosts.
func (s *Store) ManagedDomainAvailableToOrganization(ctx context.Context, id, orgID string) (bool, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return false, err
	}
	defer s.mu.RUnlock()
	for _, d := range s.data.WorkspaceDomains {
		if d.ID == id {
			return s.domainAllowsOrganizationLocked(d, orgID), nil
		}
	}
	return false, nil
}

func (s *Store) composeDomainAllowedForUserLocked(d WorkspaceDomain, userID, orgID string) bool {
	if workspaceDomainPurpose(d) != "compose" || d.Status != "verified" || !s.domainAllowsOrganizationLocked(d, orgID) {
		return false
	}
	membership, ok := s.organizationAssignmentLocked(userID)
	if !ok || !membership.Enabled || !s.organizationInSubtreeLocked(orgID, membership.OrganizationID) {
		return false
	}
	return s.composeDomainAudienceAllowsUserLocked(d, userID, orgID)
}

// rootWebAccessAfterLocked tests the post-mutation state under the store lock,
// ensuring simultaneous administrative requests cannot remove the last root path.
func (s *Store) rootWebAccessAfterLocked(changingID string, replacement *WorkspaceDomain) bool {
	if effectiveEdition(s.data.Edition) == EditionBasic || s.domainIndependentAdmin {
		return true
	}
	rootAllowed := func(d WorkspaceDomain) bool {
		if !isWorkspaceLoginDomain(d) || d.Status != "verified" {
			return false
		}
		if d.AccessMode == "all" {
			return true
		}
		for _, id := range d.AllowedOrganizationIDs {
			if id == DefaultOrganizationID {
				return true
			}
		}
		return false
	}
	for _, d := range s.data.WorkspaceDomains {
		if d.ID == changingID {
			if replacement == nil {
				continue
			}
			d.AccessMode = replacement.AccessMode
			d.AllowedOrganizationIDs = replacement.AllowedOrganizationIDs
		}
		if rootAllowed(d) {
			return true
		}
	}
	return false
}

func (s *Store) SaveWorkspaceDomain(ctx context.Context, d WorkspaceDomain) (WorkspaceDomain, error) {
	host, err := CanonicalComposeHost(d.Hostname)
	if err != nil {
		return WorkspaceDomain{}, ErrWorkspaceDomainInvalid
	}
	// Explicit DNS verification for public names, auto verification for local loopback.
	d.Hostname = host
	d.Purpose = workspaceDomainPurpose(d)
	d.ComposeAudienceMode = strings.ToLower(strings.TrimSpace(d.ComposeAudienceMode))
	d.AllowedUserIDs = uniqueDomainIDs(d.AllowedUserIDs)
	d.AllowedGroupIDs = uniqueDomainIDs(d.AllowedGroupIDs)
	if d.Purpose == "workspace" {
		d.ComposeAudienceMode = ""
		d.AllowedUserIDs = nil
		d.AllowedGroupIDs = nil
	} else {
		d.BrandingOrganizationID = ""
		d.ShowOrganizationSelector = false
		if d.ComposeAudienceMode == "all" {
			d.AllowedUserIDs = nil
			d.AllowedGroupIDs = nil
		}
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return WorkspaceDomain{}, lockErr
	}
	defer s.mu.Unlock()
	if err := s.validateWorkspaceDomainLocked(d); err != nil {
		return WorkspaceDomain{}, err
	}
	idx := -1
	for i, existing := range s.data.WorkspaceDomains {
		if existing.Hostname == host && existing.ID != d.ID {
			return WorkspaceDomain{}, ErrWorkspaceDomainConflict
		}
		if existing.ID == d.ID {
			idx = i
		}
	}
	if idx >= 0 && isWorkspaceLoginDomain(d) && !s.rootWebAccessAfterLocked(d.ID, &d) {
		// Only reject disabling a verified last root domain. A pending, non-root
		// registration is allowed to be updated while another admin path exists.
		if s.rootWebAccessAfterLocked(d.ID, nil) == false {
			old := s.data.WorkspaceDomains[idx]
			rootBefore := old.Status == "verified" && (old.AccessMode == "all")
			for _, id := range old.AllowedOrganizationIDs {
				if id == DefaultOrganizationID {
					rootBefore = old.Status == "verified"
				}
			}
			if rootBefore {
				return WorkspaceDomain{}, ErrWorkspaceDomainInvalid
			}
		}
	}
	// Prevent ambiguous dispatch between Workspace sign-in authorities and
	// Compose publication bindings. A Compose binding may point back to its
	// own central registry record, but no other collision is accepted.
	for _, other := range s.data.ComposeDomains {
		if other.Hostname == host && (d.Purpose != "compose" || d.ID == "" || other.RegisteredDomainID != d.ID) {
			return WorkspaceDomain{}, ErrWorkspaceDomainConflict
		}
	}
	before := cloneState(s.data)
	timestamp := now()
	if idx == -1 {
		if d.ID != "" {
			return WorkspaceDomain{}, ErrWorkspaceDomainNotFound
		}
		d.ID = "workspace-domain-" + randomID()
		d.CreatedAt = timestamp
		d.Status = "pending"
		prefix := "nelvi-workspace-verification="
		if d.Purpose == "compose" {
			prefix = "nelvi-compose-verification="
		}
		d.VerificationToken = prefix + randomID()
		if isComposeLoopback(host) {
			d.Status = "verified"
			d.VerificationToken = ""
		}
		d.UpdatedAt = timestamp
		s.data.WorkspaceDomains = append(s.data.WorkspaceDomains, copyWorkspaceDomain(d))
	} else {
		old := s.data.WorkspaceDomains[idx]
		// Owner, hostname, and purpose are immutable: changing any of them
		// would change the DNS challenge or the listener that owns this host.
		if old.OwnerOrganizationID != d.OwnerOrganizationID || old.Hostname != host || workspaceDomainPurpose(old) != d.Purpose {
			return WorkspaceDomain{}, ErrWorkspaceDomainInvalid
		}
		d.Status, d.VerificationToken, d.CreatedAt = old.Status, old.VerificationToken, old.CreatedAt
		d.UpdatedAt = timestamp
		s.data.WorkspaceDomains[idx] = copyWorkspaceDomain(d)
	}
	if err := s.persistMutationLocked(before); err != nil {
		return WorkspaceDomain{}, err
	}
	return copyWorkspaceDomain(d), nil
}

func (s *Store) DeleteWorkspaceDomain(ctx context.Context, id string) error {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	for i, d := range s.data.WorkspaceDomains {
		if d.ID != id {
			continue
		}
		if isWorkspaceLoginDomain(d) && !s.rootWebAccessAfterLocked(id, nil) {
			rootBefore := d.Status == "verified" && d.AccessMode == "all"
			for _, org := range d.AllowedOrganizationIDs {
				if org == DefaultOrganizationID && d.Status == "verified" {
					rootBefore = true
				}
			}
			if rootBefore {
				return ErrWorkspaceDomainInvalid
			}
		}
		before := cloneState(s.data)
		s.data.WorkspaceDomains = append(s.data.WorkspaceDomains[:i], s.data.WorkspaceDomains[i+1:]...)
		if workspaceDomainPurpose(d) == "compose" {
			kept := s.data.ComposeDomains[:0]
			for _, binding := range s.data.ComposeDomains {
				if binding.RegisteredDomainID != id {
					kept = append(kept, binding)
				}
			}
			s.data.ComposeDomains = kept
		}
		return s.persistMutationLocked(before)
	}
	return ErrWorkspaceDomainNotFound
}

// VerifyWorkspaceDomain uses DNS TXT, with a non-network callback for tests.
// The challenge is checked twice to defeat concurrent updates/deletion.
func (s *Store) VerifyWorkspaceDomain(ctx context.Context, id string, lookup func(context.Context, string) ([]string, error)) (WorkspaceDomain, error) {
	if lookup == nil {
		return WorkspaceDomain{}, ErrWorkspaceDomainInvalid
	}
	current, ok, readErr := s.WorkspaceDomainByID(ctx, id)
	if readErr != nil {
		return WorkspaceDomain{}, readErr
	}
	if !ok {
		return WorkspaceDomain{}, ErrWorkspaceDomainNotFound
	}
	if current.Status == "verified" {
		return current, nil
	}
	dnsHost := composeDNSTarget(current.Hostname)
	if net.ParseIP(dnsHost) != nil || dnsHost == "localhost" {
		return WorkspaceDomain{}, ErrWorkspaceDomainInvalid
	}
	dnsPrefix := "_nelvi-workspace."
	if workspaceDomainPurpose(current) == "compose" {
		dnsPrefix = "_nelvi-compose."
	}
	texts, err := lookup(ctx, dnsPrefix+dnsHost)
	if err != nil {
		return WorkspaceDomain{}, ErrWorkspaceDomainInvalid
	}
	match := false
	for _, txt := range texts {
		if txt == current.VerificationToken {
			match = true
		}
	}
	if !match {
		return WorkspaceDomain{}, ErrWorkspaceDomainInvalid
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return WorkspaceDomain{}, lockErr
	}
	defer s.mu.Unlock()
	for i, d := range s.data.WorkspaceDomains {
		if d.ID == id && d.VerificationToken == current.VerificationToken && d.Status == "pending" {
			before := cloneState(s.data)
			d.Status, d.VerificationToken, d.UpdatedAt = "verified", "", now()
			s.data.WorkspaceDomains[i] = d
			if workspaceDomainPurpose(d) == "compose" {
				for j := range s.data.ComposeDomains {
					if s.data.ComposeDomains[j].RegisteredDomainID == id {
						s.data.ComposeDomains[j].Status = "verified"
						s.data.ComposeDomains[j].VerificationToken = ""
					}
				}
			}
			if err := s.persistMutationLocked(before); err != nil {
				return WorkspaceDomain{}, err
			}
			return copyWorkspaceDomain(d), nil
		}
	}
	return WorkspaceDomain{}, ErrWorkspaceDomainConflict
}

// WorkspaceDomainAllowsOrganization evaluates access against canonical IDs,
// never usernames/email suffixes. Optional descendant scope is explicit.
func (s *Store) WorkspaceDomainAllowsOrganization(ctx context.Context, d WorkspaceDomain, orgID string) (bool, error) {
	if !isWorkspaceLoginDomain(d) || orgID == "" {
		return false, nil
	}
	if err := s.mu.AcquireRead(ctx); err != nil {
		return false, err
	}
	defer s.mu.RUnlock()
	for _, current := range s.data.WorkspaceDomains {
		if current.ID == d.ID && current.Hostname == d.Hostname && isWorkspaceLoginDomain(current) && current.Status == "verified" {
			return s.domainAllowsOrganizationLocked(current, orgID), nil
		}
	}
	return false, nil
}

// EnsureInstallationWorkspaceDomain reserves a deployment-configured public
// authority for the platform root, without silently allowing all tenants.
// The operator controls this authority via Docker configuration, NOT a request Host.
// It is only created when no workspace domains exist; existing registrations
// are never rewritten on upgrade or on container restart.
func (s *Store) EnsureInstallationWorkspaceDomain(ctx context.Context, authority string) (WorkspaceDomain, error) {
	host, err := CanonicalComposeHost(authority)
	if err != nil {
		return WorkspaceDomain{}, ErrWorkspaceDomainInvalid
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return WorkspaceDomain{}, lockErr
	}
	defer s.mu.Unlock()
	for _, d := range s.data.WorkspaceDomains {
		if d.Hostname == host {
			if !isWorkspaceLoginDomain(d) || d.Status != "verified" {
				return WorkspaceDomain{}, ErrWorkspaceDomainInvalid
			}
			return copyWorkspaceDomain(d), nil
		}
	}
	for _, d := range s.data.WorkspaceDomains {
		if isWorkspaceLoginDomain(d) {
			return WorkspaceDomain{}, ErrWorkspaceDomainInvalid
		}
	}
	for _, d := range s.data.ComposeDomains {
		if d.Hostname == host {
			return WorkspaceDomain{}, ErrWorkspaceDomainConflict
		}
	}
	before := cloneState(s.data)
	t := now()
	d := WorkspaceDomain{ID: "workspace-domain-" + randomID(), Hostname: host, OwnerOrganizationID: DefaultOrganizationID, AccessMode: "selected", AllowedOrganizationIDs: []string{DefaultOrganizationID}, Status: "verified", CreatedAt: t, UpdatedAt: t}
	s.data.WorkspaceDomains = append(s.data.WorkspaceDomains, d)
	if err := s.persistMutationLocked(before); err != nil {
		return WorkspaceDomain{}, err
	}
	return copyWorkspaceDomain(d), nil
}

// EnsurePrimaryInstallationOrganization persists the operator-selected primary
// organization during installation, before the first administrator is created.
// It is idempotent for Core restarts and never renames an existing tenant.
func (s *Store) EnsurePrimaryInstallationOrganization(ctx context.Context, authority, organizationName string) error {
	host, err := CanonicalComposeHost(authority)
	organizationName = strings.TrimSpace(organizationName)
	if err != nil || organizationName == "" || len(organizationName) > 120 {
		return ErrWorkspaceDomainInvalid
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	if len(s.data.Users) != 0 {
		return nil
	} // never change an installed tenant
	if effectiveEdition(s.data.Edition) == EditionBasic {
		// The system/root organization is also the only Basic organization.
		if len(s.data.Organizations) != 1 || s.data.Organizations[0].Name != organizationName {
			return ErrWorkspaceDomainInvalid
		}
		return nil
	}
	for i := range s.data.WorkspaceDomains {
		d := &s.data.WorkspaceDomains[i]
		if d.Hostname != host || !isWorkspaceLoginDomain(*d) || d.Status != "verified" || d.OwnerOrganizationID != DefaultOrganizationID {
			continue
		}
		if d.BrandingOrganizationID != "" {
			for _, org := range s.data.Organizations {
				if org.ID == d.BrandingOrganizationID && org.Name == organizationName {
					return nil
				}
			}
			return ErrWorkspaceDomainInvalid
		}
		if len(d.AllowedOrganizationIDs) != 1 || d.AllowedOrganizationIDs[0] != DefaultOrganizationID || d.AccessMode != "selected" {
			return ErrWorkspaceDomainInvalid
		}
		before := cloneState(s.data)
		t := now()
		org := Organization{ID: "org-" + randomID(), ParentOrganizationID: DefaultOrganizationID, Slug: "initial-" + randomID(), Name: organizationName, Enabled: true, CreatedAt: t, UpdatedAt: t}
		s.data.Organizations = append(s.data.Organizations, org)
		d.AllowedOrganizationIDs = []string{DefaultOrganizationID, org.ID}
		d.BrandingOrganizationID = org.ID
		d.UpdatedAt = t
		return s.persistMutationLocked(before)
	}
	return ErrWorkspaceDomainInvalid
}

// CompleteInitialSetupForDomain creates the first administrator using the
// existing operator-selected primary tenant, or creates it atomically for
// older installations which did not preconfigure a tenant.
// The root organization remains permitted for emergency web administration.
func (s *Store) CompleteInitialSetupForDomain(ctx context.Context, username, displayName, password, organizationName, host string) (PublicUser, error) {
	username = normalizeUsername(username)
	organizationName = strings.TrimSpace(organizationName)
	host, err := CanonicalComposeHost(host)
	if err != nil || username == "" || organizationName == "" || len(password) < 10 || len(organizationName) > 120 {
		return PublicUser{}, ErrWorkspaceDomainInvalid
	}
	user, err := newUser(username, displayName, "admin", password)
	if err != nil {
		return PublicUser{}, err
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return PublicUser{}, lockErr
	}
	defer s.mu.Unlock()
	if len(s.data.Users) != 0 {
		return PublicUser{}, errors.New("Die Einrichtung wurde bereits abgeschlossen")
	}
	index := -1
	for i, d := range s.data.WorkspaceDomains {
		if isWorkspaceLoginDomain(d) && d.Hostname == host && d.Status == "verified" && d.OwnerOrganizationID == DefaultOrganizationID && d.AccessMode == "selected" && len(d.AllowedOrganizationIDs) >= 1 && d.AllowedOrganizationIDs[0] == DefaultOrganizationID {
			index = i
			break
		}
	}
	if index < 0 {
		return PublicUser{}, ErrWorkspaceDomainInvalid
	}
	before := cloneState(s.data)
	t := now()
	org := Organization{}
	d := &s.data.WorkspaceDomains[index]
	if effectiveEdition(s.data.Edition) == EditionBasic {
		if len(s.data.Organizations) != 1 || s.data.Organizations[0].ID != DefaultOrganizationID || s.data.Organizations[0].Name != organizationName {
			return PublicUser{}, ErrWorkspaceDomainInvalid
		}
		// Do not create a child tenant or duplicate the root domain assignment.
	} else if d.BrandingOrganizationID != "" {
		for _, existing := range s.data.Organizations {
			if existing.ID == d.BrandingOrganizationID && existing.Name == organizationName {
				org = existing
				break
			}
		}
		if org.ID == "" || len(d.AllowedOrganizationIDs) != 2 || d.AllowedOrganizationIDs[1] != org.ID {
			return PublicUser{}, ErrWorkspaceDomainInvalid
		}
	} else {
		if len(d.AllowedOrganizationIDs) != 1 {
			return PublicUser{}, ErrWorkspaceDomainInvalid
		}
		org = Organization{ID: "org-" + randomID(), ParentOrganizationID: DefaultOrganizationID, Slug: "initial-" + randomID(), Name: organizationName, Enabled: true, CreatedAt: t, UpdatedAt: t}
		s.data.Organizations = append(s.data.Organizations, org)
		d.AllowedOrganizationIDs = []string{DefaultOrganizationID, org.ID}
		d.BrandingOrganizationID = org.ID
	}
	user.GroupIDs = []string{"nelvi-administrators", "nelvi-users"}
	s.data.Users = append(s.data.Users, user)
	s.ensureDefaultOrganizationAssignmentForUserLocked(user)
	d.UpdatedAt = t
	if err := s.persistMutationLocked(before); err != nil {
		return PublicUser{}, err
	}
	return public(user), nil
}

// CanDisableLastRootDomain blocks administrative changes which would remove
// the only verified web entry point for the platform root administrator.
func (s *Store) CanDisableLastRootDomain(ctx context.Context, id string, replacement *WorkspaceDomain) (bool, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return false, err
	}
	defer s.mu.RUnlock()
	if effectiveEdition(s.data.Edition) == EditionBasic || s.domainIndependentAdmin {
		return true, nil
	}
	for _, d := range s.data.WorkspaceDomains {
		if d.ID == id && !isWorkspaceLoginDomain(d) {
			return true, nil
		}
	}
	hasRoot := func(d WorkspaceDomain) bool {
		if !isWorkspaceLoginDomain(d) || d.Status != "verified" {
			return false
		}
		if d.AccessMode == "all" {
			return true
		}
		for _, org := range d.AllowedOrganizationIDs {
			if org == DefaultOrganizationID {
				return true
			}
		}
		return false
	}
	for _, d := range s.data.WorkspaceDomains {
		if !isWorkspaceLoginDomain(d) {
			if d.ID == id {
				return true, nil
			}
			continue
		}
		if d.ID == id && !hasRoot(d) {
			return true, nil
		}
		if d.ID == id {
			if replacement != nil {
				d.AccessMode = replacement.AccessMode
				d.AllowedOrganizationIDs = replacement.AllowedOrganizationIDs
			}
			if replacement != nil && hasRoot(d) {
				return true, nil
			}
		} else if hasRoot(d) {
			return true, nil
		}
	}
	return false, nil
}

func uniqueDomainIDs(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, raw := range values {
		id := strings.TrimSpace(raw)
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}
