package store

import "context"

import "strings"

// Organization and project libraries are private Core resources. Website overrides
// are stored on ComposeSite; publication freezes the resolved inheritance chain.
type ComposeTemplateLibrary struct {
	OrganizationID string           `json:"organizationId"`
	ProjectID      string           `json:"projectId,omitempty"` // empty = organization library
	Name           string           `json:"name,omitempty"`      // project display name
	Templates      ComposeTemplates `json:"templates"`
	Revision       uint64           `json:"revision"`
}

func (s *Store) ListComposeTemplateLibraries(ctx context.Context, org string) ([]ComposeTemplateLibrary, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	result := []ComposeTemplateLibrary{}
	for _, l := range s.data.ComposeTemplateLibraries {
		if l.OrganizationID == org {
			l.Templates = cloneComposeTemplates(l.Templates)
			result = append(result, l)
		}
	}
	return result, nil
}
func (s *Store) CreateComposeTemplateProject(ctx context.Context, org, name string) (ComposeTemplateLibrary, error) {
	name = strings.TrimSpace(name)
	if err := validateComposeLabel(name, 120); err != nil {
		return ComposeTemplateLibrary{}, err
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return ComposeTemplateLibrary{}, lockErr
	}
	defer s.mu.Unlock()
	if !s.organizationEnabledLocked(org) {
		return ComposeTemplateLibrary{}, ErrComposeNotFound
	}
	if len(s.data.ComposeTemplateLibraries) > 1024 {
		return ComposeTemplateLibrary{}, ErrComposeInvalid
	}
	before := cloneState(s.data)
	project := ComposeTemplateLibrary{OrganizationID: org, ProjectID: "compose-project-" + randomID(), Name: name, Revision: 1}
	s.data.ComposeTemplateLibraries = append(s.data.ComposeTemplateLibraries, project)
	s.recordComposeTemplateRevisionLocked(org, project.ProjectID, "", project.Revision, project.Templates)
	if err := s.persistMutationLocked(before); err != nil {
		return ComposeTemplateLibrary{}, err
	}
	return project, nil
}
func (s *Store) UpdateComposeTemplateLibrary(ctx context.Context, org, projectID string, templates ComposeTemplates, expectedRevision uint64) (ComposeTemplateLibrary, error) {
	if expectedRevision == 0 {
		return ComposeTemplateLibrary{}, ErrComposeInvalid
	}
	normalized, err := normalizeComposeTemplates(templates)
	if err != nil {
		return ComposeTemplateLibrary{}, err
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return ComposeTemplateLibrary{}, lockErr
	}
	defer s.mu.Unlock()
	index := -1
	for i, l := range s.data.ComposeTemplateLibraries {
		if l.OrganizationID == org && l.ProjectID == projectID {
			index = i
			break
		}
	}
	if index < 0 && projectID == "" && s.organizationEnabledLocked(org) {
		if expectedRevision != 1 {
			return ComposeTemplateLibrary{}, ErrComposeConflict
		}
		before := cloneState(s.data)
		lib := ComposeTemplateLibrary{OrganizationID: org, Templates: normalized, Revision: 2}
		// Validate at least against builtin registry; child scopes are validated on publish.
		if _, err := resolveComposeTemplates(normalized); err != nil {
			return ComposeTemplateLibrary{}, err
		}
		s.data.ComposeTemplateLibraries = append(s.data.ComposeTemplateLibraries, lib)
		s.recordComposeTemplateRevisionLocked(org, "", "", lib.Revision, lib.Templates)
		if err := s.persistMutationLocked(before); err != nil {
			return ComposeTemplateLibrary{}, err
		}
		lib.Templates = cloneComposeTemplates(lib.Templates)
		return lib, nil
	}
	if index < 0 {
		return ComposeTemplateLibrary{}, ErrComposeNotFound
	}
	if s.data.ComposeTemplateLibraries[index].Revision != expectedRevision {
		return ComposeTemplateLibrary{}, ErrComposeConflict
	}
	// Project templates may derive from its organization, not another tenant.
	parent := ComposeTemplates{}
	if projectID != "" {
		for _, l := range s.data.ComposeTemplateLibraries {
			if l.OrganizationID == org && l.ProjectID == "" {
				parent = l.Templates
				break
			}
		}
	}
	if _, err := resolveComposeTemplates(overlayComposeTemplates(parent, normalized)); err != nil {
		return ComposeTemplateLibrary{}, err
	}
	before := cloneState(s.data)
	s.data.ComposeTemplateLibraries[index].Templates = normalized
	s.data.ComposeTemplateLibraries[index].Revision++
	s.recordComposeTemplateRevisionLocked(org, projectID, "", s.data.ComposeTemplateLibraries[index].Revision, s.data.ComposeTemplateLibraries[index].Templates)
	if err := s.persistMutationLocked(before); err != nil {
		return ComposeTemplateLibrary{}, err
	}
	result := s.data.ComposeTemplateLibraries[index]
	result.Templates = cloneComposeTemplates(result.Templates)
	return result, nil
}
func (s *Store) AssignComposeSiteProject(ctx context.Context, org, siteID, projectID string, expectedRevision uint64) (ComposeSite, error) {
	if expectedRevision == 0 {
		return ComposeSite{}, ErrComposeInvalid
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return ComposeSite{}, lockErr
	}
	defer s.mu.Unlock()
	if projectID != "" {
		found := false
		for _, l := range s.data.ComposeTemplateLibraries {
			if l.OrganizationID == org && l.ProjectID == projectID {
				found = true
				break
			}
		}
		if !found {
			return ComposeSite{}, ErrComposeNotFound
		}
	}
	for i, site := range s.data.ComposeSites {
		if site.ID != siteID || site.OrganizationID != org {
			continue
		}
		if site.Status != "draft" || site.Revision != expectedRevision {
			return ComposeSite{}, ErrComposeConflict
		}
		candidate := site
		candidate.ProjectID = projectID
		if _, err := s.resolveSiteTemplatesLocked(candidate); err != nil {
			return ComposeSite{}, err
		}
		before := cloneState(s.data)
		s.data.ComposeSites[i].ProjectID = projectID
		s.data.ComposeSites[i].Revision++
		s.data.ComposeSites[i].UpdatedAt = now()
		if err := s.persistMutationLocked(before); err != nil {
			return ComposeSite{}, err
		}
		result := s.data.ComposeSites[i]
		result.Templates = cloneComposeTemplates(result.Templates)
		return result, nil
	}
	return ComposeSite{}, ErrComposeNotFound
}
func (s *Store) resolveSiteTemplatesLocked(site ComposeSite) (ComposeTemplates, error) {
	templates := ComposeTemplates{}
	for _, l := range s.data.ComposeTemplateLibraries {
		if l.OrganizationID == site.OrganizationID && l.ProjectID == "" {
			templates = overlayComposeTemplates(templates, l.Templates)
		}
	}
	if site.ProjectID != "" {
		found := false
		for _, l := range s.data.ComposeTemplateLibraries {
			if l.OrganizationID == site.OrganizationID && l.ProjectID == site.ProjectID {
				templates = overlayComposeTemplates(templates, l.Templates)
				found = true
				break
			}
		}
		if !found {
			return ComposeTemplates{}, ErrComposeInvalid
		}
	}
	templates = overlayComposeTemplates(templates, site.Templates)
	return resolveComposeTemplates(templates)
}

func (s *Store) ResolveComposeSiteTemplates(ctx context.Context, org, siteID string) (ComposeTemplates, error) {
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return ComposeTemplates{}, lockErr
	}
	defer s.mu.RUnlock()
	for _, site := range s.data.ComposeSites {
		if site.OrganizationID == org && site.ID == siteID {
			return s.resolveSiteTemplatesLocked(site)
		}
	}
	return ComposeTemplates{}, ErrComposeNotFound
}
