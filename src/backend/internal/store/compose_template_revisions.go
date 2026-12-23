package store

import "context"

// Template revisions are Core-private and scoped to their organization, project
// or website. Restoring one is a new compare-and-swap update, never mutation of
// an older publication snapshot.
type ComposeTemplateRevision struct {
	OrganizationID string           `json:"organizationId"`
	ProjectID      string           `json:"projectId,omitempty"`
	SiteID         string           `json:"siteId,omitempty"`
	Revision       uint64           `json:"revision"`
	Templates      ComposeTemplates `json:"templates"`
	SavedAt        string           `json:"savedAt"`
}

func (s *Store) recordComposeTemplateRevisionLocked(org, projectID, siteID string, rev uint64, templates ComposeTemplates) {
	s.data.ComposeTemplateRevisions = append(s.data.ComposeTemplateRevisions, ComposeTemplateRevision{OrganizationID: org, ProjectID: projectID, SiteID: siteID, Revision: rev, Templates: cloneComposeTemplates(templates), SavedAt: now()})
	// Preserve the most recent 60 revisions per scope, not a limitless journal.
	count := 0
	for i := len(s.data.ComposeTemplateRevisions) - 1; i >= 0; i-- {
		v := s.data.ComposeTemplateRevisions[i]
		if v.OrganizationID != org || v.ProjectID != projectID || v.SiteID != siteID {
			continue
		}
		count++
		if count > 60 {
			s.data.ComposeTemplateRevisions = append(s.data.ComposeTemplateRevisions[:i], s.data.ComposeTemplateRevisions[i+1:]...)
		}
	}
}
func (s *Store) ListComposeTemplateRevisions(ctx context.Context, org, projectID, siteID string) ([]ComposeTemplateRevision, error) {
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return nil, lockErr
	}
	defer s.mu.RUnlock()
	if siteID != "" {
		found := false
		for _, site := range s.data.ComposeSites {
			if site.ID == siteID && site.OrganizationID == org {
				found = true
				break
			}
		}
		if !found {
			return nil, ErrComposeNotFound
		}
	}
	if projectID != "" {
		found := false
		for _, l := range s.data.ComposeTemplateLibraries {
			if l.ProjectID == projectID && l.OrganizationID == org {
				found = true
				break
			}
		}
		if !found {
			return nil, ErrComposeNotFound
		}
	}
	if siteID == "" && projectID == "" && !s.organizationEnabledLocked(org) {
		return nil, ErrComposeNotFound
	}
	result := []ComposeTemplateRevision{}
	for _, v := range s.data.ComposeTemplateRevisions {
		if v.OrganizationID == org && v.ProjectID == projectID && v.SiteID == siteID {
			v.Templates = cloneComposeTemplates(v.Templates)
			result = append(result, v)
		}
	}
	return result, nil
}
func (s *Store) RestoreComposeTemplateRevision(ctx context.Context, org, projectID, siteID string, revision, expected uint64) (any, error) {
	list, err := s.ListComposeTemplateRevisions(ctx, org, projectID, siteID)
	if err != nil {
		return nil, err
	}
	for _, v := range list {
		if v.Revision == revision {
			if siteID != "" {
				return s.UpdateComposeSiteTemplates(ctx, org, siteID, v.Templates, expected)
			}
			return s.UpdateComposeTemplateLibrary(ctx, org, projectID, v.Templates, expected)
		}
	}
	return nil, ErrComposeNotFound
}
