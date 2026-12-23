package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Compose is optional at deployment time, but its metadata is persisted in the
// existing (PostgreSQL-capable) coordinated Nelvi state authority. No public
// routes are enabled by these definitions.
var (
	ErrComposeNotFound = errors.New("compose resource not found")
	ErrComposeConflict = errors.New("compose resource conflict")
	ErrComposeInvalid  = errors.New("invalid compose resource")
)

type ComposeSite struct {
	ID             string              `json:"id"`
	OrganizationID string              `json:"organizationId"`
	ProjectID      string              `json:"projectId,omitempty"`
	Name           string              `json:"name"`
	Slug           string              `json:"slug"`
	Theme          ComposeTheme        `json:"theme"`
	Templates      ComposeTemplates    `json:"templates,omitempty"`
	Chrome         ComposeSiteChrome   `json:"chrome"`
	Media          []ComposeMediaAsset `json:"media,omitempty"`
	Status         string              `json:"status"` // draft or archived; public snapshots are separate
	Revision       uint64              `json:"revision"`
	CreatedAt      string              `json:"createdAt"`
	UpdatedAt      string              `json:"updatedAt"`
}

// ComposeSEO is safely projected only from immutable publications.
// It is not a script injection point or an external fetch capability.
type ComposeSEO struct {
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	NoIndex     bool   `json:"noIndex,omitempty"`
}

func validateComposeSEO(seo ComposeSEO) error {
	if len(seo.Title) > 160 || len(seo.Description) > 320 || !utf8.ValidString(seo.Title) || !utf8.ValidString(seo.Description) {
		return ErrComposeInvalid
	}
	for _, value := range []string{seo.Title, seo.Description} {
		for _, r := range value {
			if unicode.IsControl(r) {
				return ErrComposeInvalid
			}
		}
	}
	return nil
}

// Media is a reusable HTTPS URL catalogue, not an upload store or proxy.
type ComposeMediaAsset struct {
	URL   string `json:"url"`
	Alt   string `json:"alt"`
	Label string `json:"label"`
}

func validateComposeMedia(media []ComposeMediaAsset) error {
	if len(media) > 60 {
		return ErrComposeInvalid
	}
	seen := make(map[string]bool)
	for _, asset := range media {
		if len(asset.URL) > 2048 || !strings.HasPrefix(asset.URL, "https://") || strings.ContainsAny(asset.URL, "\\\r\n\t ") || strings.Contains(asset.URL, "@") || strings.Contains(asset.URL, "#") || len(asset.URL) < 12 || len(asset.Alt) > 240 || len(asset.Label) > 120 || asset.Label == "" || seen[asset.URL] {
			return ErrComposeInvalid
		}
		if err := validateComposeLabel(asset.Label, 120); err != nil {
			return ErrComposeInvalid
		}
		for _, r := range asset.Alt {
			if unicode.IsControl(r) {
				return ErrComposeInvalid
			}
		}
		parsed, err := url.Parse(asset.URL)
		if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.Fragment != "" || parsed.Opaque != "" || !utf8.ValidString(asset.Alt) {
			return ErrComposeInvalid
		}
		seen[asset.URL] = true
	}
	return nil
}

type ComposePage struct {
	ID             string          `json:"id"`
	SiteID         string          `json:"siteId"`
	OrganizationID string          `json:"organizationId"`
	Path           string          `json:"path"`
	Title          string          `json:"title"`
	SEO            ComposeSEO      `json:"seo,omitempty"`
	Status         string          `json:"status"`
	Document       json.RawMessage `json:"document"`
	Revision       uint64          `json:"revision"`
	CreatedAt      string          `json:"createdAt"`
	UpdatedAt      string          `json:"updatedAt"`
}

type ComposePageRevision struct {
	ID             string          `json:"id"`
	PageID         string          `json:"pageId"`
	SiteID         string          `json:"siteId"`
	OrganizationID string          `json:"organizationId"`
	Revision       uint64          `json:"revision"`
	Document       json.RawMessage `json:"document"`
	Title          string          `json:"title"`
	SEO            ComposeSEO      `json:"seo,omitempty"`
	SavedAt        string          `json:"savedAt"`
}

// Domain bindings are verified before serving a site; unverified hosts never route.
type ComposeDomain struct {
	ID                 string `json:"id"`
	SiteID             string `json:"siteId"`
	OrganizationID     string `json:"organizationId"`
	RegisteredDomainID string `json:"registeredDomainId,omitempty"`
	Hostname           string `json:"hostname"`
	Status             string `json:"status"` // reserved, pending, verified
	VerificationToken  string `json:"verificationToken,omitempty"`
	CreatedAt          string `json:"createdAt"`
}

// cloneComposePage copies a page for a reader; documents of an earlier format
// are converted, a document that cannot be read is returned unchanged.
func cloneComposePage(page ComposePage) ComposePage {
	page.Document = readableComposeDocument(page.Document)
	return page
}
func cloneComposeRevision(rev ComposePageRevision) ComposePageRevision {
	rev.Document = readableComposeDocument(rev.Document)
	return rev
}
func readableComposeDocument(document json.RawMessage) json.RawMessage {
	return append(json.RawMessage(nil), document...)
}

func validateComposeLabel(label string, max int) error {
	if label == "" || len(label) > max || !utf8.ValidString(label) {
		return ErrComposeInvalid
	}
	for _, r := range label {
		if unicode.IsControl(r) {
			return ErrComposeInvalid
		}
	}
	return nil
}
func validComposeSlug(value string) bool {
	if len(value) == 0 || len(value) > 64 || value[0] == '-' || value[len(value)-1] == '-' {
		return false
	}
	for _, c := range value {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}
func validComposePath(value string) bool {
	if len(value) == 0 || len(value) > 200 || value[0] != '/' || strings.Contains(value, "//") || strings.Contains(value, "\\") || strings.Contains(value, "?") || strings.Contains(value, "#") {
		return false
	}
	if value == "/" {
		return true
	}
	if strings.HasSuffix(value, "/") {
		return false
	}
	for _, part := range strings.Split(strings.TrimPrefix(value, "/"), "/") {
		if part == "." || part == ".." || !validComposeSlug(part) {
			return false
		}
	}
	return true
}

const maxComposeDocumentBytes = 256 * 1024

// savableComposeDocument checks the shape of a draft. A draft may be incomplete;
// publication validates its content.
func savableComposeDocument(document json.RawMessage) (json.RawMessage, error) {
	if len(document) == 0 || len(document) > maxComposeDocumentBytes {
		return nil, ErrComposeInvalid
	}
	var doc ComposeDocument
	if err := json.Unmarshal(document, &doc); err != nil || doc.Version != composeDocumentVersion || doc.Nodes == nil {
		return nil, ErrComposeInvalid
	}
	return document, nil
}
func (s *Store) ListComposeSites(ctx context.Context, organizationID string) ([]ComposeSite, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	out := make([]ComposeSite, 0)
	for _, site := range s.data.ComposeSites {
		if site.OrganizationID == organizationID {
			site.Chrome.Links = append([]ComposePublicNavigation(nil), site.Chrome.Links...)
			site.Media = append([]ComposeMediaAsset(nil), site.Media...)
			site.Templates = cloneComposeTemplates(site.Templates)
			out = append(out, site)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out, nil
}
func (s *Store) ComposeSiteByID(ctx context.Context, id string) (ComposeSite, bool, error) {
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return ComposeSite{}, false, lockErr
	}
	defer s.mu.RUnlock()
	for _, site := range s.data.ComposeSites {
		if site.ID == id {
			site.Chrome.Links = append([]ComposePublicNavigation(nil), site.Chrome.Links...)
			site.Media = append([]ComposeMediaAsset(nil), site.Media...)
			site.Templates = cloneComposeTemplates(site.Templates)
			return site, true, nil
		}
	}
	return ComposeSite{}, false, nil
}
func (s *Store) CreateComposeSite(ctx context.Context, organizationID, name, slug string) (ComposeSite, error) {
	organizationID = strings.TrimSpace(organizationID)
	name = strings.TrimSpace(name)
	slug = strings.TrimSpace(slug)
	if err := validateComposeLabel(name, 120); err != nil || !validComposeSlug(slug) {
		return ComposeSite{}, ErrComposeInvalid
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return ComposeSite{}, lockErr
	}
	defer s.mu.Unlock()
	if !s.organizationEnabledLocked(organizationID) {
		return ComposeSite{}, ErrComposeNotFound
	}
	for _, site := range s.data.ComposeSites {
		if site.OrganizationID == organizationID && site.Slug == slug {
			return ComposeSite{}, ErrComposeConflict
		}
	}
	before := cloneState(s.data)
	timestamp := now()
	site := ComposeSite{ID: "site-" + randomID(), OrganizationID: organizationID, Name: name, Slug: slug, Status: "draft", Theme: DefaultComposeTheme(), Chrome: ComposeSiteChrome{NavigationMode: "auto"}, Revision: 1, CreatedAt: timestamp, UpdatedAt: timestamp}
	s.data.ComposeSites = append(s.data.ComposeSites, site)
	if err := s.persistMutationLocked(before); err != nil {
		return ComposeSite{}, err
	}
	return site, nil
}
func (s *Store) UpdateComposeSite(ctx context.Context, organizationID, id, name string, expectedRevision uint64, archive bool) (ComposeSite, error) {
	name = strings.TrimSpace(name)
	if !archive {
		if err := validateComposeLabel(name, 120); err != nil {
			return ComposeSite{}, err
		}
	}
	if expectedRevision == 0 {
		return ComposeSite{}, ErrComposeInvalid
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return ComposeSite{}, lockErr
	}
	defer s.mu.Unlock()
	for i, site := range s.data.ComposeSites {
		if site.ID != id || site.OrganizationID != organizationID {
			continue
		}
		if site.Revision != expectedRevision || site.Status == "archived" {
			return ComposeSite{}, ErrComposeConflict
		}
		before := cloneState(s.data)
		if archive {
			s.data.ComposeSites[i].Status = "archived"
			// Revoke all host bindings atomically with archival. This prevents
			// orphaned domain reservations and instant public reactivation.
			kept := s.data.ComposeDomains[:0]
			for _, domain := range s.data.ComposeDomains {
				if domain.SiteID != site.ID {
					kept = append(kept, domain)
				}
			}
			s.data.ComposeDomains = kept
			// Remove public snapshots during archival; never reactivate content.
			publications := s.data.ComposePublications[:0]
			for _, pub := range s.data.ComposePublications {
				if pub.SiteID != site.ID {
					publications = append(publications, pub)
				}
			}
			s.data.ComposePublications = publications
		} else {
			s.data.ComposeSites[i].Name = name
		}
		s.data.ComposeSites[i].Revision++
		s.data.ComposeSites[i].UpdatedAt = now()
		if err := s.persistMutationLocked(before); err != nil {
			return ComposeSite{}, err
		}
		return s.data.ComposeSites[i], nil
	}
	return ComposeSite{}, ErrComposeNotFound
}
func (s *Store) ListComposePages(ctx context.Context, organizationID, siteID string) ([]ComposePage, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	out := make([]ComposePage, 0)
	if !s.composeSiteActiveLocked(organizationID, siteID) {
		return out, nil
	}
	for _, page := range s.data.ComposePages {
		if page.OrganizationID == organizationID && page.SiteID == siteID && page.Status != "archived" {
			out = append(out, cloneComposePage(page))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}
func (s *Store) composeSiteActiveLocked(organizationID, siteID string) bool {
	for _, site := range s.data.ComposeSites {
		if site.ID == siteID && site.OrganizationID == organizationID && site.Status == "draft" {
			return true
		}
	}
	return false
}
func (s *Store) ComposePageByID(ctx context.Context, organizationID, siteID, pageID string) (ComposePage, bool, error) {
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return ComposePage{}, false, lockErr
	}
	defer s.mu.RUnlock()
	if !s.composeSiteActiveLocked(organizationID, siteID) {
		return ComposePage{}, false, nil
	}
	for _, page := range s.data.ComposePages {
		if page.ID == pageID && page.SiteID == siteID && page.OrganizationID == organizationID && page.Status != "archived" {
			return cloneComposePage(page), true, nil
		}
	}
	return ComposePage{}, false, nil
}
func (s *Store) CreateComposePage(ctx context.Context, organizationID, siteID, path, title string, document json.RawMessage) (ComposePage, error) {
	title = strings.TrimSpace(title)
	document, err := savableComposeDocument(document)
	if err != nil || !validComposePath(path) || validateComposeLabel(title, 160) != nil {
		return ComposePage{}, ErrComposeInvalid
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return ComposePage{}, lockErr
	}
	defer s.mu.Unlock()
	if !s.composeSiteActiveLocked(organizationID, siteID) {
		return ComposePage{}, ErrComposeNotFound
	}
	for _, page := range s.data.ComposePages {
		if page.SiteID == siteID && page.Path == path && page.Status != "archived" {
			return ComposePage{}, ErrComposeConflict
		}
	}
	before := cloneState(s.data)
	t := now()
	page := ComposePage{ID: "page-" + randomID(), SiteID: siteID, OrganizationID: organizationID, Path: path, Title: title, Status: "draft", Document: append(json.RawMessage(nil), document...), Revision: 1, CreatedAt: t, UpdatedAt: t}
	s.data.ComposePages = append(s.data.ComposePages, page)
	s.data.ComposeRevisions = append(s.data.ComposeRevisions, ComposePageRevision{ID: "rev-" + randomID(), PageID: page.ID, SiteID: siteID, OrganizationID: organizationID, Revision: 1, Document: append(json.RawMessage(nil), document...), Title: title, SavedAt: t})
	if err := s.persistMutationLocked(before); err != nil {
		return ComposePage{}, err
	}
	return cloneComposePage(page), nil
}
func (s *Store) UpdateComposePage(ctx context.Context, organizationID, siteID, pageID, title string, document json.RawMessage, expectedRevision uint64) (ComposePage, error) {
	title = strings.TrimSpace(title)
	document, err := savableComposeDocument(document)
	if err != nil || expectedRevision == 0 || validateComposeLabel(title, 160) != nil {
		return ComposePage{}, ErrComposeInvalid
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return ComposePage{}, lockErr
	}
	defer s.mu.Unlock()
	if !s.composeSiteActiveLocked(organizationID, siteID) {
		return ComposePage{}, ErrComposeNotFound
	}
	for i, page := range s.data.ComposePages {
		if page.ID != pageID || page.SiteID != siteID || page.OrganizationID != organizationID || page.Status == "archived" {
			continue
		}
		if page.Revision != expectedRevision {
			return ComposePage{}, ErrComposeConflict
		}
		before := cloneState(s.data)
		t := now()
		s.data.ComposePages[i].Title = title
		s.data.ComposePages[i].Document = append(json.RawMessage(nil), document...)
		s.data.ComposePages[i].Revision++
		s.data.ComposePages[i].UpdatedAt = t
		updated := s.data.ComposePages[i]
		s.data.ComposeRevisions = append(s.data.ComposeRevisions, ComposePageRevision{ID: "rev-" + randomID(), PageID: pageID, SiteID: siteID, OrganizationID: organizationID, Revision: updated.Revision, Title: title, SEO: updated.SEO, Document: append(json.RawMessage(nil), document...), SavedAt: t})
		if err := s.persistMutationLocked(before); err != nil {
			return ComposePage{}, err
		}
		return cloneComposePage(updated), nil
	}
	return ComposePage{}, ErrComposeNotFound
}

// UpdateComposePageSEO is independent of the content editor; it still
// generates a new page revision and cannot silently publish a draft.
func (s *Store) UpdateComposePageSEO(ctx context.Context, org, siteID, pageID string, seo ComposeSEO, expected uint64) (ComposePage, error) {
	if expected == 0 || validateComposeSEO(seo) != nil {
		return ComposePage{}, ErrComposeInvalid
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return ComposePage{}, lockErr
	}
	defer s.mu.Unlock()
	if !s.composeSiteActiveLocked(org, siteID) {
		return ComposePage{}, ErrComposeNotFound
	}
	for i, page := range s.data.ComposePages {
		if page.ID != pageID || page.SiteID != siteID || page.OrganizationID != org || page.Status == "archived" {
			continue
		}
		if page.Revision != expected {
			return ComposePage{}, ErrComposeConflict
		}
		before := cloneState(s.data)
		t := now()
		s.data.ComposePages[i].SEO = seo
		s.data.ComposePages[i].Revision++
		s.data.ComposePages[i].UpdatedAt = t
		updated := s.data.ComposePages[i]
		s.data.ComposeRevisions = append(s.data.ComposeRevisions, ComposePageRevision{ID: "rev-" + randomID(), PageID: pageID, SiteID: siteID, OrganizationID: org, Revision: updated.Revision, Title: updated.Title, SEO: seo, Document: append(json.RawMessage(nil), updated.Document...), SavedAt: t})
		if err := s.persistMutationLocked(before); err != nil {
			return ComposePage{}, err
		}
		return cloneComposePage(updated), nil
	}
	return ComposePage{}, ErrComposeNotFound
}

// UpdateComposeMediaCatalog persists URL references only. No arbitrary files
// or unvalidated external content are accepted by the control plane.
func (s *Store) UpdateComposeMediaCatalog(ctx context.Context, org, siteID string, media []ComposeMediaAsset, expected uint64) (ComposeSite, error) {
	if expected == 0 || validateComposeMedia(media) != nil {
		return ComposeSite{}, ErrComposeInvalid
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return ComposeSite{}, lockErr
	}
	defer s.mu.Unlock()
	for i, site := range s.data.ComposeSites {
		if site.ID != siteID || site.OrganizationID != org {
			continue
		}
		if site.Status != "draft" || site.Revision != expected {
			return ComposeSite{}, ErrComposeConflict
		}
		before := cloneState(s.data)
		s.data.ComposeSites[i].Media = append([]ComposeMediaAsset(nil), media...)
		s.data.ComposeSites[i].Revision++
		s.data.ComposeSites[i].UpdatedAt = now()
		updated := s.data.ComposeSites[i]
		updated.Media = append([]ComposeMediaAsset(nil), updated.Media...)
		if err := s.persistMutationLocked(before); err != nil {
			return ComposeSite{}, err
		}
		return updated, nil
	}
	return ComposeSite{}, ErrComposeNotFound
}
func (s *Store) ListComposePageRevisions(ctx context.Context, organizationID, siteID, pageID string) ([]ComposePageRevision, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	out := make([]ComposePageRevision, 0)
	if !s.composeSiteActiveLocked(organizationID, siteID) {
		return out, nil
	}
	for _, rev := range s.data.ComposeRevisions {
		if rev.OrganizationID == organizationID && rev.SiteID == siteID && rev.PageID == pageID {
			out = append(out, cloneComposeRevision(rev))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Revision < out[j].Revision })
	return out, nil
}
func (s *Store) ValidateComposeSite(ctx context.Context, organizationID, siteID string) error {
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.RUnlock()
	if !s.composeSiteActiveLocked(organizationID, siteID) {
		return fmt.Errorf("%w: site", ErrComposeNotFound)
	}
	return nil
}

// ArchiveComposePage removes a draft from active routing without discarding its
// immutable revision history. Publishing remains a separate future lifecycle.
func (s *Store) ArchiveComposePage(ctx context.Context, organizationID, siteID, pageID string, expectedRevision uint64) (ComposePage, error) {
	if expectedRevision == 0 {
		return ComposePage{}, ErrComposeInvalid
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return ComposePage{}, lockErr
	}
	defer s.mu.Unlock()
	if !s.composeSiteActiveLocked(organizationID, siteID) {
		return ComposePage{}, ErrComposeNotFound
	}
	for i, page := range s.data.ComposePages {
		if page.OrganizationID != organizationID || page.SiteID != siteID || page.ID != pageID || page.Status == "archived" {
			continue
		}
		if page.Revision != expectedRevision {
			return ComposePage{}, ErrComposeConflict
		}
		before := cloneState(s.data)
		s.data.ComposePages[i].Status = "archived"
		s.data.ComposePages[i].Revision++
		s.data.ComposePages[i].UpdatedAt = now()
		if err := s.persistMutationLocked(before); err != nil {
			return ComposePage{}, err
		}
		return cloneComposePage(s.data.ComposePages[i]), nil
	}
	return ComposePage{}, ErrComposeNotFound
}
