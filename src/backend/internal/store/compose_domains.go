package store

import (
	"context"
	"net"
	"strconv"
	"strings"
)

// migrateLegacyComposeDomainsToRegistryLocked moves pre-registry Compose
// host records into the shared Admin Center domain inventory. Existing site
// bindings keep their IDs and verification state; the registry gets a stable
// reference and an organization-wide audience to preserve prior access until
// an administrator chooses a narrower user/group grant.
func (s *Store) migrateLegacyComposeDomainsToRegistryLocked() bool {
	changed := false
	for i := range s.data.ComposeDomains {
		binding := &s.data.ComposeDomains[i]
		if binding.RegisteredDomainID != "" {
			continue
		}
		var existing *WorkspaceDomain
		for j := range s.data.WorkspaceDomains {
			if s.data.WorkspaceDomains[j].Hostname == binding.Hostname {
				existing = &s.data.WorkspaceDomains[j]
				break
			}
		}
		if existing != nil {
			if workspaceDomainPurpose(*existing) == "compose" && existing.OwnerOrganizationID == binding.OrganizationID {
				binding.RegisteredDomainID = existing.ID
				changed = true
			}
			continue
		}
		if binding.OrganizationID == "" || binding.Hostname == "" {
			continue
		}
		id := "workspace-domain-legacy-" + binding.ID
		registered := WorkspaceDomain{
			ID:                     id,
			Hostname:               binding.Hostname,
			OwnerOrganizationID:    binding.OrganizationID,
			Purpose:                "compose",
			AccessMode:             "selected",
			AllowedOrganizationIDs: []string{binding.OrganizationID},
			ComposeAudienceMode:    "all",
			Status:                 binding.Status,
			VerificationToken:      binding.VerificationToken,
			CreatedAt:              binding.CreatedAt,
			UpdatedAt:              binding.CreatedAt,
		}
		s.data.WorkspaceDomains = append(s.data.WorkspaceDomains, registered)
		binding.RegisteredDomainID = id
		changed = true
	}
	return changed
}

// CanonicalComposeHost returns a strict host[:port] binding. It intentionally
// ignores forwarded headers: only the trusted listener's request Host is used.
// Ports 80 and 443 are equivalent to the default authority for the same host.
func CanonicalComposeHost(authority string) (string, error) {
	authority = strings.TrimSpace(strings.ToLower(authority))
	if authority == "" || len(authority) > 253 || strings.ContainsAny(authority, "/\\@?#% \t\r\n") {
		return "", ErrComposeInvalid
	}
	host, port := authority, ""
	if strings.HasPrefix(authority, "[") {
		if strings.HasSuffix(authority, "]") {
			host = strings.TrimSuffix(strings.TrimPrefix(authority, "["), "]")
		} else {
			h, p, err := net.SplitHostPort(authority)
			if err != nil {
				return "", ErrComposeInvalid
			}
			host, port = h, p
		}
	} else if strings.Count(authority, ":") == 1 {
		a, b, _ := strings.Cut(authority, ":")
		host, port = a, b
	} else if strings.Contains(authority, ":") {
		return "", ErrComposeInvalid
	}
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", ErrComposeInvalid
		}
		if n == 80 || n == 443 {
			port = ""
		} else {
			port = strconv.Itoa(n)
		}
	}
	host = strings.TrimSuffix(host, ".")
	if host == "" {
		return "", ErrComposeInvalid
	}
	ip := net.ParseIP(host)
	if ip != nil {
		if ip.IsUnspecified() || ip.IsMulticast() {
			return "", ErrComposeInvalid
		}
		host = ip.String()
	} else {
		if len(host) > 253 {
			return "", ErrComposeInvalid
		}
		if host != "localhost" && !strings.Contains(host, ".") {
			return "", ErrComposeInvalid
		}
		for _, part := range strings.Split(host, ".") {
			if len(part) == 0 || len(part) > 63 || part[0] == '-' || part[len(part)-1] == '-' {
				return "", ErrComposeInvalid
			}
			for _, c := range part {
				if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
					return "", ErrComposeInvalid
				}
			}
		}
		if host != "localhost" && (strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local")) {
			return "", ErrComposeInvalid
		}
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		return host + ":" + port, nil
	}
	return host, nil
}

func composeDNSTarget(host string) string {
	if strings.HasPrefix(host, "[") {
		if strings.HasSuffix(host, "]") {
			return strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
		}
		h, _, _ := net.SplitHostPort(host)
		return h
	}
	h, _, ok := strings.Cut(host, ":")
	if ok {
		return h
	}
	return host
}
func isComposeLoopback(host string) bool {
	h := composeDNSTarget(host)
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// ListComposeDomains is Workspace/Core-only metadata; the Compose public
// listener only receives a site identity from ResolveComposeHost.
func (s *Store) ListComposeDomains(ctx context.Context, org, siteID string) ([]ComposeDomain, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	out := make([]ComposeDomain, 0)
	if !s.composeSiteActiveLocked(org, siteID) {
		return out, nil
	}
	for _, d := range s.data.ComposeDomains {
		if d.SiteID == siteID && d.OrganizationID == org {
			out = append(out, d)
		}
	}
	return out, nil
}

func (s *Store) BindComposeDomain(ctx context.Context, org, siteID, authority string) (ComposeDomain, error) {
	host, err := CanonicalComposeHost(authority)
	if err != nil {
		return ComposeDomain{}, err
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return ComposeDomain{}, lockErr
	}
	defer s.mu.Unlock()
	if !s.composeSiteActiveLocked(org, siteID) {
		return ComposeDomain{}, ErrComposeNotFound
	}
	for _, d := range s.data.ComposeDomains {
		if d.Hostname == host {
			return ComposeDomain{}, ErrComposeConflict
		}
	}
	// Workspace access domains and Compose publication domains must never
	// claim the same HTTP Host, regardless of verification state.
	for _, d := range s.data.WorkspaceDomains {
		if d.Hostname == host {
			return ComposeDomain{}, ErrComposeConflict
		}
	}
	before := cloneState(s.data)
	d := ComposeDomain{ID: "domain-" + randomID(), SiteID: siteID, OrganizationID: org, Hostname: host, Status: "pending", VerificationToken: "nelvi-compose-verification=" + randomID(), CreatedAt: now()}
	if isComposeLoopback(host) {
		d.Status = "verified"
		d.VerificationToken = ""
	}
	s.data.ComposeDomains = append(s.data.ComposeDomains, d)
	if err := s.persistMutationLocked(before); err != nil {
		return ComposeDomain{}, err
	}
	return d, nil
}

// BindRegisteredComposeDomain attaches a centrally registered, verified
// Compose domain to a site. The user must have both organization access and an
// explicit user/group audience grant (unless the domain's audience is set to
// all members of the allowed organization). Arbitrary hostnames are never
// accepted through the Compose API.
func (s *Store) BindRegisteredComposeDomain(ctx context.Context, userID, org, siteID, domainID string) (ComposeDomain, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return ComposeDomain{}, lockErr
	}
	defer s.mu.Unlock()
	if !s.composeSiteActiveLocked(org, siteID) {
		return ComposeDomain{}, ErrComposeNotFound
	}
	var domain WorkspaceDomain
	found := false
	for _, item := range s.data.WorkspaceDomains {
		if item.ID == domainID {
			domain = copyWorkspaceDomain(item)
			found = true
			break
		}
	}
	if !found || !s.composeDomainAllowedForUserLocked(domain, userID, org) {
		return ComposeDomain{}, ErrComposeNotFound
	}
	for _, existing := range s.data.ComposeDomains {
		if existing.Hostname == domain.Hostname {
			return ComposeDomain{}, ErrComposeConflict
		}
	}
	before := cloneState(s.data)
	binding := ComposeDomain{
		ID:                 "domain-" + randomID(),
		SiteID:             siteID,
		OrganizationID:     org,
		RegisteredDomainID: domain.ID,
		Hostname:           domain.Hostname,
		Status:             "verified",
		CreatedAt:          now(),
	}
	s.data.ComposeDomains = append(s.data.ComposeDomains, binding)
	if err := s.persistMutationLocked(before); err != nil {
		return ComposeDomain{}, err
	}
	return binding, nil
}

// VerifyComposeDomain checks a DNS TXT challenge for a domain name. Network
// retrieval is intentionally supplied by the caller for deterministic tests.
// A DNS failure NEVER activates the binding; no general-purpose HTTP probes or
// proxy-header trust are involved (avoids internal-network SSRF).
func (s *Store) VerifyComposeDomain(ctx context.Context, org, siteID, domainID string, lookup func(context.Context, string) ([]string, error)) (ComposeDomain, error) {
	if lookup == nil {
		return ComposeDomain{}, ErrComposeInvalid
	}
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return ComposeDomain{}, lockErr
	}
	var target ComposeDomain
	for _, d := range s.data.ComposeDomains {
		if d.ID == domainID && d.SiteID == siteID && d.OrganizationID == org {
			if d.RegisteredDomainID != "" {
				s.mu.RUnlock()
				return ComposeDomain{}, ErrComposeInvalid
			}
			target = d
			break
		}
	}
	active := s.composeSiteActiveLocked(org, siteID)
	s.mu.RUnlock()
	if !active || target.ID == "" {
		return ComposeDomain{}, ErrComposeNotFound
	}
	if target.Status == "verified" {
		return target, nil
	}
	dnsHost := composeDNSTarget(target.Hostname)
	if net.ParseIP(dnsHost) != nil || dnsHost == "localhost" {
		return ComposeDomain{}, ErrComposeInvalid
	}
	records, err := lookup(ctx, "_nelvi-compose."+dnsHost)
	if err != nil {
		return ComposeDomain{}, ErrComposeInvalid
	}
	matched := false
	for _, txt := range records {
		if txt == target.VerificationToken {
			matched = true
		}
	}
	if !matched {
		return ComposeDomain{}, ErrComposeInvalid
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return ComposeDomain{}, lockErr
	}
	defer s.mu.Unlock()
	if !s.composeSiteActiveLocked(org, siteID) {
		return ComposeDomain{}, ErrComposeNotFound
	}
	for i, d := range s.data.ComposeDomains {
		if d.ID == domainID && d.SiteID == siteID && d.OrganizationID == org {
			// Reject stale challenge results from a concurrent replacement.
			if d.VerificationToken != target.VerificationToken || d.Status != "pending" {
				return ComposeDomain{}, ErrComposeConflict
			}
			before := cloneState(s.data)
			s.data.ComposeDomains[i].Status = "verified"
			s.data.ComposeDomains[i].VerificationToken = ""
			if err := s.persistMutationLocked(before); err != nil {
				return ComposeDomain{}, err
			}
			return s.data.ComposeDomains[i], nil
		}
	}
	return ComposeDomain{}, ErrComposeNotFound
}
func (s *Store) RemoveComposeDomain(ctx context.Context, org, siteID, domainID string) error {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	if !s.composeSiteActiveLocked(org, siteID) {
		return ErrComposeNotFound
	}
	for i, d := range s.data.ComposeDomains {
		if d.ID == domainID && d.SiteID == siteID && d.OrganizationID == org {
			before := cloneState(s.data)
			s.data.ComposeDomains = append(s.data.ComposeDomains[:i:i], s.data.ComposeDomains[i+1:]...)
			return s.persistMutationLocked(before)
		}
	}
	return ErrComposeNotFound
}

// ResolveComposeHost uses shared-state revision refresh in AcquireRead, making
// independent Compose nodes resolve the same verified host -> site mapping.
// Publication of pages is deliberately NOT authorized here.
func (s *Store) ResolveComposeHost(ctx context.Context, authority string) (ComposeSite, bool, error) {
	host, err := CanonicalComposeHost(authority)
	if err != nil {
		return ComposeSite{}, false, nil
	}
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return ComposeSite{}, false, lockErr
	}
	defer s.mu.RUnlock()
	for _, d := range s.data.ComposeDomains {
		if d.Hostname == host && d.Status == "verified" {
			if d.RegisteredDomainID != "" {
				registered := false
				for _, domain := range s.data.WorkspaceDomains {
					if domain.ID == d.RegisteredDomainID && workspaceDomainPurpose(domain) == "compose" && domain.Status == "verified" && domain.Hostname == d.Hostname {
						registered = true
						break
					}
				}
				if !registered {
					continue
				}
			}
			for _, site := range s.data.ComposeSites {
				if site.ID == d.SiteID && site.OrganizationID == d.OrganizationID && site.Status != "archived" {
					return site, true, nil
				}
			}
		}
	}
	return ComposeSite{}, false, nil
}
