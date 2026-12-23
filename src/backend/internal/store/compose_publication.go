package store

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ComposeEntityForm is declarative form metadata, not an execution capability.
// Public forms use only the containing signed app slot's authenticated Core bridge.
type ComposeEntityFormField struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Kind     string `json:"kind"`
	Required bool   `json:"required,omitempty"`
}
type ComposeEntityForm struct {
	EntityType  string                   `json:"entityType"`
	Title       string                   `json:"title"`
	Fields      []ComposeEntityFormField `json:"fields"`
	ShowList    bool                     `json:"showList,omitempty"`
	AllowEdit   bool                     `json:"allowEdit,omitempty"`
	AllowDelete bool                     `json:"allowDelete,omitempty"`
}

func validComposeEntityForm(form *ComposeEntityForm) bool {
	if form == nil {
		return true
	}
	if len(form.EntityType) < 3 || len(form.EntityType) > 160 || !validComposeAppID(form.EntityType) ||
		len(form.Title) < 1 || len(form.Title) > 120 || !utf8.ValidString(form.Title) || strings.IndexFunc(form.Title, unicode.IsControl) >= 0 ||
		len(form.Fields) < 1 || len(form.Fields) > 12 ||
		((form.AllowEdit || form.AllowDelete) && !form.ShowList) {
		return false
	}
	seen := map[string]bool{}
	for _, field := range form.Fields {
		if len(field.Key) < 1 || len(field.Key) > 64 || len(field.Label) < 1 || len(field.Label) > 80 ||
			!utf8.ValidString(field.Label) || strings.IndexFunc(field.Label, unicode.IsControl) >= 0 || strings.IndexFunc(field.Label, unicode.IsControl) >= 0 ||
			(field.Kind != "text" && field.Kind != "number" && field.Kind != "boolean") ||
			seen[field.Key] || field.Key == "__proto__" || field.Key == "constructor" || field.Key == "prototype" ||
			field.Key == "visitorOwnerId" || field.Key == "visitorAppId" {
			return false
		}
		for i, ch := range field.Key {
			if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || i > 0 && (ch >= '0' && ch <= '9' || ch == '_')) {
				return false
			}
		}
		seen[field.Key] = true
	}
	return true
}

// ComposeEntityCollection describes a visitor-scoped view of an existing Core Entity type.
// A collection is not a public API: it only runs through the signed app slot's
// visitor-scoped entities.query capability and its server-enforced ownership.
// ComposeEntityAction is a declarative field transition, not executable logic.
// Core must separately grant entities.update for the exact signed app slot.
type ComposeEntityAction struct {
	Label string `json:"label"`
	Field string `json:"field"`
	Value string `json:"value"`
}

type ComposeEntityCollection struct {
	EntityType         string               `json:"entityType"`
	Title              string               `json:"title"`
	TitleField         string               `json:"titleField"`
	SummaryField       string               `json:"summaryField,omitempty"`
	Layout             string               `json:"layout"`
	Limit              int                  `json:"limit"`
	FilterField        string               `json:"filterField,omitempty"`
	FilterValue        string               `json:"filterValue,omitempty"`
	SortField          string               `json:"sortField,omitempty"`
	SortDirection      string               `json:"sortDirection,omitempty"`
	RelationType       string               `json:"relationType,omitempty"`
	RelationField      string               `json:"relationField,omitempty"`
	RelationTitleField string               `json:"relationTitleField,omitempty"`
	DetailAction       *ComposeEntityAction `json:"detailAction,omitempty"`
	AllowDelete        bool                 `json:"allowDelete,omitempty"`
}

func validComposeEntityCollection(view *ComposeEntityCollection) bool {
	if view == nil {
		return true
	}
	if len(view.EntityType) < 3 || len(view.EntityType) > 160 || !validComposeAppID(view.EntityType) ||
		len(view.Title) < 1 || len(view.Title) > 120 || !utf8.ValidString(view.Title) || strings.IndexFunc(view.Title, unicode.IsControl) >= 0 ||
		(view.Layout != "cards" && view.Layout != "list") || view.Limit < 1 || view.Limit > 25 {
		return false
	}
	validField := func(key string) bool {
		if len(key) < 1 || len(key) > 64 || key == "__proto__" || key == "constructor" || key == "prototype" || key == "visitorOwnerId" || key == "visitorAppId" {
			return false
		}
		for i, ch := range key {
			if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || i > 0 && (ch >= '0' && ch <= '9' || ch == '_')) {
				return false
			}
		}
		return true
	}
	if (view.FilterField == "") != (view.FilterValue == "") || len(view.FilterValue) > 160 || !utf8.ValidString(view.FilterValue) || strings.IndexFunc(view.FilterValue, unicode.IsControl) >= 0 ||
		(view.FilterField != "" && !validField(view.FilterField)) || (view.SortField != "" && !validField(view.SortField)) ||
		(view.SortDirection != "" && view.SortDirection != "asc" && view.SortDirection != "desc") || (view.SortField == "" && view.SortDirection != "") ||
		((view.RelationType == "") != (view.RelationField == "")) || ((view.RelationType == "") != (view.RelationTitleField == "")) ||
		(view.RelationType != "" && (len(view.RelationType) > 160 || !validComposeAppID(view.RelationType) || !validField(view.RelationField) || !validField(view.RelationTitleField))) {
		return false
	}
	if view.DetailAction != nil {
		a := view.DetailAction
		if len(a.Label) < 1 || len(a.Label) > 80 || !utf8.ValidString(a.Label) || strings.IndexFunc(a.Label, unicode.IsControl) >= 0 ||
			!validField(a.Field) || len(a.Value) < 1 || len(a.Value) > 160 || !utf8.ValidString(a.Value) || strings.IndexFunc(a.Value, unicode.IsControl) >= 0 {
			return false
		}
	}
	return validField(view.TitleField) && (view.SummaryField == "" || (validField(view.SummaryField) && view.SummaryField != view.TitleField))
}

// ComposePublicCollection is an administrator-curated list of Core records.
// Only the whitelisted fields are published as a static, immutable snapshot.
// Neither a visitor's entities.query nor arbitrary Core data is exposed.
type ComposePublicCollection struct {
	EntityType   string   `json:"entityType"`
	Title        string   `json:"title"`
	TitleField   string   `json:"titleField"`
	SummaryField string   `json:"summaryField,omitempty"`
	Layout       string   `json:"layout"`
	RecordIDs    []string `json:"recordIds"`
}
type ComposePublicItem struct {
	Title   string `json:"title"`
	Summary string `json:"summary,omitempty"`
	Href    string `json:"href,omitempty"`
}

func validComposePublicCollection(c *ComposePublicCollection) bool {
	if c == nil || !validComposeAppID(c.EntityType) || len(c.EntityType) > 160 ||
		len(c.Title) < 1 || len(c.Title) > 120 || !utf8.ValidString(c.Title) || strings.IndexFunc(c.Title, unicode.IsControl) >= 0 ||
		(c.Layout != "cards" && c.Layout != "list") || len(c.RecordIDs) < 1 || len(c.RecordIDs) > 25 {
		return false
	}
	validKey := func(key string) bool {
		if len(key) < 1 || len(key) > 64 || key == "__proto__" || key == "constructor" || key == "prototype" || key == "visitorOwnerId" || key == "visitorAppId" {
			return false
		}
		for i, ch := range key {
			if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || i > 0 && (ch >= '0' && ch <= '9' || ch == '_')) {
				return false
			}
		}
		return true
	}
	if !validKey(c.TitleField) || c.SummaryField != "" && (!validKey(c.SummaryField) || c.SummaryField == c.TitleField) {
		return false
	}
	ids := map[string]bool{}
	for _, id := range c.RecordIDs {
		if len(id) < 8 || len(id) > 128 || ids[id] {
			return false
		}
		for _, ch := range id {
			if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_') {
				return false
			}
		}
		ids[id] = true
	}
	return true
}

// ComposeInteraction is a bounded, declarative public UI control.
// It contains text only: never HTML, scripts, methods, routes or capabilities.
type ComposeInteractionItem struct {
	Label string `json:"label"`
	Text  string `json:"text"`
}
type ComposeInteraction struct {
	Kind  string                   `json:"kind"`
	Items []ComposeInteractionItem `json:"items"`
}

// ComposeSubmissionForm defines fields accepted by a public, no-login form.
// There is no arbitrary Core method, HTML or JS in this declaration.
type ComposeSubmissionForm struct {
	Kind        string                   `json:"kind"`
	Title       string                   `json:"title"`
	SubmitLabel string                   `json:"submitLabel,omitempty"`
	Fields      []ComposeEntityFormField `json:"fields"`
}

func ValidComposeSubmissionForm(f *ComposeSubmissionForm) bool {
	if f == nil || (f.Kind != "contact" && f.Kind != "feedback" && f.Kind != "survey") || len(f.Title) < 1 || len(f.Title) > 120 || !utf8.ValidString(f.Title) || strings.IndexFunc(f.Title, unicode.IsControl) >= 0 || len(f.SubmitLabel) > 80 || strings.IndexFunc(f.SubmitLabel, unicode.IsControl) >= 0 || len(f.Fields) < 1 || len(f.Fields) > 12 {
		return false
	}
	seen := map[string]bool{}
	for _, field := range f.Fields {
		if len(field.Key) < 1 || len(field.Key) > 64 || len(field.Label) < 1 || len(field.Label) > 80 || !utf8.ValidString(field.Label) || strings.IndexFunc(field.Label, unicode.IsControl) >= 0 || strings.IndexFunc(field.Label, unicode.IsControl) >= 0 || (field.Kind != "text" && field.Kind != "number" && field.Kind != "boolean" && field.Kind != "email" && field.Kind != "textarea") || seen[field.Key] || field.Key == "__proto__" || field.Key == "constructor" || field.Key == "prototype" || field.Key == "visitorOwnerId" || field.Key == "visitorAppId" {
			return false
		}
		for i, ch := range field.Key {
			if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || i > 0 && (ch >= '0' && ch <= '9' || ch == '_')) {
				return false
			}
		}
		seen[field.Key] = true
	}
	return true
}

type ComposePublishedPage struct {
	Path            string          `json:"path"`
	Title           string          `json:"title"`
	SEO             ComposeSEO      `json:"seo,omitempty"`
	Document        ComposeDocument `json:"document"`
	GeneratedDetail bool            `json:"generatedDetail,omitempty"`
	// Program is the compiled Nexa program of the page (active publication only).
	Program []byte `json:"program,omitempty"`
}
type ComposePublication struct {
	SiteID         string                 `json:"siteId"`
	SiteName       string                 `json:"siteName"`
	OrganizationID string                 `json:"organizationId"`
	Revision       uint64                 `json:"revision"`
	Active         bool                   `json:"active"`
	Pages          []ComposePublishedPage `json:"pages"`
	Theme          ComposeTheme           `json:"theme"`
	Templates      ComposeTemplates       `json:"templates,omitempty"`
	Chrome         ComposeSiteChrome      `json:"chrome"`
	PublishedAt    string                 `json:"publishedAt"`
	// Compiler is the version that compiled the programs of the pages.
	Compiler string `json:"compiler,omitempty"`
}

// ComposePublicationSummary is intentionally metadata-only: drafts and public
// document bodies must never be exposed by a history listing.
type ComposePublicationSummary struct {
	Revision    uint64 `json:"revision"`
	Active      bool   `json:"active"`
	PageCount   int    `json:"pageCount"`
	PublishedAt string `json:"publishedAt"`
}

func (s *Store) ListComposePublications(ctx context.Context, org, siteID string) ([]ComposePublicationSummary, error) {
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return nil, lockErr
	}
	defer s.mu.RUnlock()
	if !s.composeSiteActiveLocked(org, siteID) {
		return nil, ErrComposeNotFound
	}
	result := make([]ComposePublicationSummary, 0)
	for _, pub := range s.data.ComposePublications {
		if pub.SiteID == siteID && pub.OrganizationID == org {
			count := 0
			for _, page := range pub.Pages {
				if !page.GeneratedDetail {
					count++
				}
			}
			result = append(result, ComposePublicationSummary{pub.Revision, pub.Active, count, pub.PublishedAt})
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Revision > result[j].Revision })
	return result, nil
}

// UnpublishComposeSite revokes public access atomically, retaining immutable
// snapshots for an explicitly authorized restore. A stale UI cannot revoke a
// newer publication.
func (s *Store) UnpublishComposeSite(ctx context.Context, org, siteID string, expectedActiveRevision uint64) error {
	if expectedActiveRevision == 0 {
		return ErrComposeInvalid
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	if !s.composeSiteActiveLocked(org, siteID) {
		return ErrComposeNotFound
	}
	current := s.composeActiveRevisionLocked(org, siteID)
	if current != expectedActiveRevision {
		return ErrComposeConflict
	}
	before := cloneState(s.data)
	s.deactivateComposePublicationsLocked(org, siteID)
	return s.persistMutationLocked(before)
}

// RestoreComposePublication activates a NEW snapshot copied from an older
// version. Existing snapshot content/history is never mutated.
func (s *Store) RestoreComposePublication(ctx context.Context, org, siteID string, revision, expectedActiveRevision uint64) (ComposePublicationSummary, error) {
	if revision == 0 {
		return ComposePublicationSummary{}, ErrComposeInvalid
	}
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return ComposePublicationSummary{}, lockErr
	}
	restored, err := s.composePublicationToRestoreLocked(org, siteID, revision, expectedActiveRevision)
	s.mu.RUnlock()
	if err != nil {
		return ComposePublicationSummary{}, err
	}
	if err := s.compileComposePublication(ctx, &restored); err != nil {
		return ComposePublicationSummary{}, err
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return ComposePublicationSummary{}, lockErr
	}
	defer s.mu.Unlock()
	if _, err := s.composePublicationToRestoreLocked(org, siteID, revision, expectedActiveRevision); err != nil {
		return ComposePublicationSummary{}, err
	}
	if restored, err = s.activateComposePublicationLocked(restored); err != nil {
		return ComposePublicationSummary{}, err
	}
	return ComposePublicationSummary{restored.Revision, true, len(restored.Pages), restored.PublishedAt}, nil
}

func (s *Store) composePublicationToRestoreLocked(org, siteID string, revision, expectedActiveRevision uint64) (ComposePublication, error) {
	if !s.composeSiteActiveLocked(org, siteID) {
		return ComposePublication{}, ErrComposeNotFound
	}
	if s.composeActiveRevisionLocked(org, siteID) != expectedActiveRevision {
		return ComposePublication{}, ErrComposeConflict
	}
	for _, pub := range s.data.ComposePublications {
		if pub.OrganizationID == org && pub.SiteID == siteID && pub.Revision == revision {
			return cloneComposePublication(pub), nil
		}
	}
	return ComposePublication{}, ErrComposeNotFound
}

// activateComposePublicationLocked stores a publication under the next revision
// and makes it the public one.
func (s *Store) activateComposePublicationLocked(pub ComposePublication) (ComposePublication, error) {
	newest := uint64(0)
	for _, p := range s.data.ComposePublications {
		if p.OrganizationID == pub.OrganizationID && p.SiteID == pub.SiteID {
			newest = max(newest, p.Revision)
		}
	}
	if newest == ^uint64(0) {
		return ComposePublication{}, ErrComposeConflict
	}
	before := cloneState(s.data)
	s.deactivateComposePublicationsLocked(pub.OrganizationID, pub.SiteID)
	pub.Revision, pub.Active, pub.PublishedAt = newest+1, true, now()
	s.data.ComposePublications = append(s.data.ComposePublications, pub)
	if err := s.persistMutationLocked(before); err != nil {
		return ComposePublication{}, err
	}
	return cloneComposePublication(pub), nil
}

func (s *Store) composeActiveRevisionLocked(org, siteID string) uint64 {
	var active uint64
	for _, p := range s.data.ComposePublications {
		if p.OrganizationID == org && p.SiteID == siteID && p.Active && p.Revision > active {
			active = p.Revision
		}
	}
	return active
}

type ComposePublicNavigation struct {
	Path  string `json:"path"`
	Title string `json:"title"`
}
type ComposePublicPage struct {
	SiteName string     `json:"siteName"`
	Path     string     `json:"path"`
	Title    string     `json:"title"`
	SEO      ComposeSEO `json:"seo,omitempty"`
	// Document stays inside the Core; visitors receive only the compiled program.
	Document   ComposeDocument           `json:"-"`
	Program    []byte                    `json:"program"`
	Navigation []ComposePublicNavigation `json:"navigation"`
	Theme      ComposeTheme              `json:"theme"`
	Chrome     ComposeSiteChrome         `json:"chrome"`
}

func cloneComposePublication(p ComposePublication) ComposePublication {
	p.Pages = append([]ComposePublishedPage(nil), p.Pages...)
	p.Chrome.Links = append([]ComposePublicNavigation(nil), p.Chrome.Links...)
	p.Templates = cloneComposeTemplates(p.Templates)
	for i := range p.Pages {
		p.Pages[i].Document = *cloneComposeDocument(&p.Pages[i].Document)
	}
	return p
}

func validComposePublicLink(raw string) bool {
	if len(raw) < 1 || len(raw) > 2048 || !utf8.ValidString(raw) || strings.ContainsAny(raw, "\\\r\n\t") {
		return false
	}
	if strings.HasPrefix(raw, "/") {
		return validComposePath(raw)
	} // no protocol-relative or arbitrary paths
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return false
	}
	return u.Hostname() != "" && !strings.HasSuffix(u.Hostname(), ".")
}

// Image URLs are never fetched by the Core. Only public HTTPS URLs are rendered
// by the browser; no embedded data, inline SVG, local files or URL credentials.
func validComposePublicImageURL(raw string) bool {
	if !validComposePublicLink(raw) || !strings.HasPrefix(raw, "https://") || strings.IndexFunc(raw, unicode.IsSpace) >= 0 {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	// Prevent pages from triggering image GET requests to loopback/intranet.
	if !strings.Contains(host, ".") || host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal") {
		return false
	}
	if net.ParseIP(host) != nil {
		return false
	}
	return true
}
func validComposeInteraction(in *ComposeInteraction) bool {
	if in == nil || (in.Kind != "tabs" && in.Kind != "accordion" && in.Kind != "dialog") {
		return false
	}
	count := len(in.Items)
	if in.Kind == "dialog" {
		if count != 1 {
			return false
		}
	} else if count < 2 || count > 8 {
		return false
	}
	for _, item := range in.Items {
		if !utf8.ValidString(item.Label) || !utf8.ValidString(item.Text) || len(item.Label) < 1 || len(item.Label) > 80 || len(item.Text) < 1 || len(item.Text) > 2048 {
			return false
		}
		if strings.IndexFunc(item.Label+item.Text, unicode.IsControl) >= 0 {
			return false
		}
	}
	return true
}

// publicComposeNodes copies the nodes of a page without anything a visitor must
// not see: app IDs and admission policy, and the record selection of a
// collection. The Core keeps both in the publication.
func publicComposeNodes(nodes []ComposeNode) []ComposeNode {
	for i := range nodes {
		nodes[i].AppID = ""
		nodes[i].GuestAllowed = false
		nodes[i].VisitorRegistrationAllowed = nil
		nodes[i].PublicCollection = nil
		publicComposeNodes(nodes[i].Children)
	}
	return nodes
}

func validComposeAppID(id string) bool {
	if len(id) < 3 || len(id) > 160 || id[0] < 'a' || id[0] > 'z' {
		return false
	}
	lastSep := false
	for _, ch := range id {
		sep := ch == '.' || ch == '-'
		if !sep && !(ch >= 'a' && ch <= 'z') && !(ch >= '0' && ch <= '9') {
			return false
		}
		if sep && lastSep {
			return false
		}
		lastSep = sep
	}
	return !lastSep
}

// composePublicDetailSlug is deliberately independent of record IDs. Public
// URLs disclose only the explicitly approved title, never internal identifiers.
// Reject collisions instead of silently changing URLs between publications.
func composePublicDetailSlug(title string) string {
	var out strings.Builder
	separator := false
	for _, r := range strings.ToLower(title) {
		switch r {
		case 'ä':
			r = 'a'
		case 'ö':
			r = 'o'
		case 'ü':
			r = 'u'
		case 'ß':
			r = 's'
		}
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if separator && out.Len() > 0 && out.Len() < 62 {
				out.WriteByte('-')
			}
			separator = false
			if out.Len() < 62 {
				out.WriteRune(r)
			}
		} else {
			separator = true
		}
	}
	return strings.Trim(out.String(), "-")
}

func composePublicDetailPath(sourcePath, title string) string {
	slug := composePublicDetailSlug(title)
	if slug == "" {
		return ""
	}
	if sourcePath == "/" {
		return "/" + slug
	}
	return sourcePath + "/" + slug
}

// BuildComposePublication snapshots saved drafts. The optional active revision
// is a compare-and-swap guard required by the Workspace publish endpoint;
// legacy internal callers may omit it.
func (s *Store) BuildComposePublication(ctx context.Context, org, siteID string, expectedRevision uint64, expectedActiveRevision ...uint64) (ComposePublication, error) {
	if expectedRevision == 0 || len(expectedActiveRevision) > 1 {
		return ComposePublication{}, ErrComposeInvalid
	}
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return ComposePublication{}, lockErr
	}
	pub, err := s.composePublicationDraftLocked(org, siteID, expectedRevision, expectedActiveRevision)
	s.mu.RUnlock()
	if err != nil {
		return ComposePublication{}, err
	}
	if err := s.compileComposePublication(ctx, &pub); err != nil {
		return ComposePublication{}, err
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return ComposePublication{}, lockErr
	}
	defer s.mu.Unlock()
	current, err := s.composePublicationDraftLocked(org, siteID, expectedRevision, expectedActiveRevision)
	if err != nil {
		return ComposePublication{}, err
	}
	if !sameComposeContent(pub, current) {
		return ComposePublication{}, ErrComposeConflict
	}
	return s.activateComposePublicationLocked(pub)
}

// composePublicationDraftLocked collects what a publication of the saved pages
// contains. It changes nothing.
func (s *Store) composePublicationDraftLocked(org, siteID string, expectedRevision uint64, expectedActiveRevision []uint64) (ComposePublication, error) {
	var site ComposeSite
	for _, candidate := range s.data.ComposeSites {
		if candidate.ID == siteID && candidate.OrganizationID == org && candidate.Status == "draft" {
			site = candidate
			break
		}
	}
	if site.ID == "" {
		return ComposePublication{}, ErrComposeNotFound
	}
	if site.Revision != expectedRevision {
		return ComposePublication{}, ErrComposeConflict
	}
	if len(expectedActiveRevision) == 1 && s.composeActiveRevisionLocked(org, siteID) != expectedActiveRevision[0] {
		return ComposePublication{}, ErrComposeConflict
	}
	pages := make([]ComposePublishedPage, 0)
	home := false
	detailPages := make([]ComposePublishedPage, 0)
	// Expand and validate structural templates before projecting public Core
	// records; a fragment can contain a curated collection or a Core form.
	siteTemplates, templateErr := s.resolveSiteTemplatesLocked(site)
	if templateErr != nil {
		return ComposePublication{}, templateErr
	}
	for _, page := range s.data.ComposePages {
		if page.SiteID != siteID || page.OrganizationID != org || page.Status == "archived" {
			continue
		}
		doc, err := parseComposeDocument(page.Document)
		if err != nil {
			return ComposePublication{}, fmt.Errorf("%w: Seite %s enthält ungültige Inhalte. Bitte die Seite im Editor korrigieren und speichern", ErrComposeInvalid, page.Path)
		}
		expanded, err := expandComposeFragments(&doc, siteTemplates)
		if err != nil || !composeTemplatesDefined(expanded, siteTemplates) {
			return ComposePublication{}, ErrComposeInvalid
		}
		doc = *expanded
		// Publish curated, owner-free, organization-bound Core records as a field-
		// projected snapshot. Fail the entire publication if any chosen record
		// is no longer eligible; never silently publish only a partial list.
		var project func([]ComposeNode) error
		project = func(nodes []ComposeNode) error {
			for i := range nodes {
				n := &nodes[i]
				if c := n.PublicCollection; c != nil {
					n.PublicTitle = c.Title
					n.PublicLayout = c.Layout
					for _, id := range c.RecordIDs {
						record, ok := s.data.Entities[c.EntityType][id]
						if !ok || record.OrganizationID != org || record.VisitorOwnerID != "" || record.VisitorAppID != "" || record.Data["status"] != "published" {
							return fmt.Errorf("%w: öffentlicher Datensatz ist nicht freigegeben", ErrComposeInvalid)
						}
						title, ok := record.Data[c.TitleField].(string)
						if !ok || len(title) < 1 || len(title) > 240 || !utf8.ValidString(title) || strings.IndexFunc(title, unicode.IsControl) >= 0 {
							return fmt.Errorf("%w: ungültiger öffentlicher Titel", ErrComposeInvalid)
						}
						item := ComposePublicItem{Title: title}
						if c.SummaryField != "" {
							summary, ok := record.Data[c.SummaryField].(string)
							if !ok || len(summary) > 1000 || !utf8.ValidString(summary) || strings.IndexFunc(summary, unicode.IsControl) >= 0 {
								return fmt.Errorf("%w: ungültiger öffentlicher Kurztext", ErrComposeInvalid)
							}
							item.Summary = summary
						}
						// Generated routes are published from exactly the same immutable
						// field projection as the card. No extra Entity query occurs.
						item.Href = composePublicDetailPath(page.Path, item.Title)
						if !validComposePath(item.Href) {
							return fmt.Errorf("%w: öffentlicher Titel kann nicht als URL verwendet werden", ErrComposeInvalid)
						}
						n.PublicItems = append(n.PublicItems, item)
						detail := []ComposeNode{{Type: "heading", Template: "heading.hero", Level: 1, Text: item.Title}}
						if item.Summary != "" {
							detail = append(detail, ComposeNode{Type: "text", Template: "text.body", Text: item.Summary})
						}
						detail = append(detail, ComposeNode{Type: "link", Template: "link.default", Label: "Zurück zur Übersicht", Href: page.Path})
						detailPages = append(detailPages, ComposePublishedPage{Path: item.Href, Title: item.Title, Document: ComposeDocument{Version: composeDocumentVersion, Nodes: detail}, GeneratedDetail: true})
					}
				}
				if err := project(n.Children); err != nil {
					return err
				}
			}
			return nil
		}
		if err := project(doc.Nodes); err != nil {
			return ComposePublication{}, err
		}
		pages = append(pages, ComposePublishedPage{Path: page.Path, Title: page.Title, SEO: page.SEO, Document: doc})
		if page.Path == "/" {
			home = true
		}
	}
	if !home {
		return ComposePublication{}, fmt.Errorf("%w: Startseite / fehlt. Bitte zuerst unter Seiten eine Startseite erstellen und speichern", ErrComposeInvalid)
	}
	// Generated routes must never shadow an editor-authored route or another
	// projected item (including items in different collections).
	if len(pages)+len(detailPages) > 256 {
		return ComposePublication{}, fmt.Errorf("%w: maximal 256 veröffentlichte Seiten und Datenrouten", ErrComposeInvalid)
	}
	usedPaths := make(map[string]bool, len(pages)+len(detailPages))
	for _, authored := range pages {
		usedPaths[authored.Path] = true
	}
	for _, detail := range detailPages {
		if usedPaths[detail.Path] {
			return ComposePublication{}, fmt.Errorf("%w: doppelte Datenroute %s – Titel oder Seitenpfad ändern", ErrComposeInvalid, detail.Path)
		}
		usedPaths[detail.Path] = true
	}
	pages = append(pages, detailPages...)
	sort.Slice(pages, func(i, j int) bool { return pages[i].Path < pages[j].Path })
	chrome, err := normalizeComposeSiteChrome(site.Chrome)
	if err != nil {
		return ComposePublication{}, err
	}
	if err := validateComposeChromePages(chrome, pages); err != nil {
		return ComposePublication{}, err
	}
	// The public payload contains only expanded nodes and visual presets.
	// Unused library drafts must never be exposed to anonymous visitors.
	publishedTemplates := cloneComposeTemplates(siteTemplates)
	publishedTemplates.Fragments = nil
	pub := ComposePublication{SiteName: site.Name, SiteID: siteID, OrganizationID: org, Pages: pages, Chrome: chrome, Theme: func() ComposeTheme { t, _ := normalizeComposeTheme(site.Theme); return t }(), Templates: publishedTemplates}
	return cloneComposePublication(pub), nil
}

// PublicComposePageByHost is the ONLY projection used by the internet-facing
// Compose process. It never reads ComposePages drafts and never leaks org IDs.
func (s *Store) PublicComposePageByHost(ctx context.Context, authority, path string) (ComposePublicPage, bool, error) {
	host, err := CanonicalComposeHost(authority)
	if err != nil || !validComposePath(path) {
		return ComposePublicPage{}, false, nil
	}
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return ComposePublicPage{}, false, lockErr
	}
	defer s.mu.RUnlock()
	for _, domain := range s.data.ComposeDomains {
		if domain.Hostname != host || domain.Status != "verified" {
			continue
		}
		for _, site := range s.data.ComposeSites {
			if site.ID != domain.SiteID || site.OrganizationID != domain.OrganizationID || site.Status == "archived" {
				continue
			}
			for _, pub := range s.data.ComposePublications {
				if !pub.Active || pub.SiteID != site.ID || pub.OrganizationID != site.OrganizationID {
					continue
				}
				for _, page := range pub.Pages {
					if page.Path != path {
						continue
					}
					nav := make([]ComposePublicNavigation, 0, len(pub.Pages))
					for _, link := range pub.Pages {
						if link.GeneratedDetail {
							continue
						}
						nav = append(nav, ComposePublicNavigation{Path: link.Path, Title: link.Title})
					}
					chrome, _ := normalizeComposeSiteChrome(pub.Chrome)
					if chrome.NavigationMode == "custom" {
						nav = append([]ComposePublicNavigation(nil), chrome.Links...)
					}
					siteName := pub.SiteName
					if siteName == "" {
						siteName = site.Name
					} // legacy snapshot
					document := *cloneComposeDocument(&page.Document)
					publicComposeNodes(document.Nodes)
					return ComposePublicPage{SiteName: siteName, Path: page.Path, Title: page.Title, SEO: page.SEO, Chrome: chrome, Theme: func() ComposeTheme { t, _ := normalizeComposeTheme(pub.Theme); return t }(), Document: document, Program: page.Program, Navigation: nav}, true, nil
				}
			}
		}
	}
	return ComposePublicPage{}, false, nil
}

// ResolvePublishedComposeApp is Core-only. It resolves an immutable, verified
// publication slot WITHOUT exposing app IDs to the public Compose data plane.
// The authenticated Core caller must separately authorize the principal and
// the live app registry before using its result.
// ResolvePublishedComposeApp maintains the authenticated Workspace resolution contract.
func (s *Store) ResolvePublishedComposeApp(ctx context.Context, authority, pagePath, slot string) (string, string, bool, error) {
	app, org, _, ok, err := s.ResolvePublishedComposeAppPolicy(ctx, authority, pagePath, slot)
	return app, org, ok, err
}

// ResolvePublishedComposeAppPolicy returns an administrator-approved guest bit
// from the active immutable snapshot. This is NOT a guest authorization by
// itself: the Core must ALSO verify a signed app declaration and org policy.
func (s *Store) ResolvePublishedComposeAppAdmission(ctx context.Context, authority, pagePath, slot string) (string, string, bool, bool, bool, error) {
	host, err := CanonicalComposeHost(authority)
	if err != nil || !validComposePath(pagePath) {
		return "", "", false, false, false, nil
	}
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return "", "", false, false, false, lockErr
	}
	defer s.mu.RUnlock()
	for _, domain := range s.data.ComposeDomains {
		if domain.Hostname != host || domain.Status != "verified" {
			continue
		}
		for _, site := range s.data.ComposeSites {
			if site.ID != domain.SiteID || site.OrganizationID != domain.OrganizationID || site.Status != "draft" {
				continue
			}
			for _, pub := range s.data.ComposePublications {
				if !pub.Active || pub.SiteID != site.ID || pub.OrganizationID != site.OrganizationID {
					continue
				}
				for _, page := range pub.Pages {
					if page.Path != pagePath {
						continue
					}
					// No app ID is trusted from the public page or the request.
					node := ComposeNodeAtSlot(page.Document.Nodes, slot)
					if _, ok := ComposeAppNode(page.Document.Nodes, slot); !ok || !validComposeAppID(node.AppID) {
						return "", "", false, false, false, nil
					}
					// Guest-approved slots without a separate choice keep their visitor accounts.
					visitorAllowed := node.GuestAllowed
					if node.VisitorRegistrationAllowed != nil {
						visitorAllowed = *node.VisitorRegistrationAllowed
					}
					return node.AppID, site.OrganizationID, node.GuestAllowed, visitorAllowed, true, nil
				}
			}
		}
	}
	return "", "", false, false, false, nil
}

// ResolvePublishedComposeAppPolicy preserves the anonymous guest admission API.
// Registration-only slots remain strictly unavailable to anonymous guest-view.
func (s *Store) ResolvePublishedComposeAppPolicy(ctx context.Context, authority, pagePath, slot string) (string, string, bool, bool, error) {
	app, org, guest, _, ok, err := s.ResolvePublishedComposeAppAdmission(ctx, authority, pagePath, slot)
	return app, org, guest, ok, err
}
