package store

import (
	"context"
	"errors"
	"net/mail"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ComposeSubmission is durable organization/site-scoped public input.
// Submitted fields are NEVER reflected into a public response.
type ComposeSubmission struct {
	ID             string            `json:"id"`
	OrganizationID string            `json:"organizationId"`
	SiteID         string            `json:"siteId"`
	Page           string            `json:"page"`
	Slot           string            `json:"slot"`
	Kind           string            `json:"kind"`
	Values         map[string]string `json:"values"`
	CreatedAt      string            `json:"createdAt"`
}

// SubmitPublishedComposeForm verifies the active snapshot under the same write lock
// as persistence. Retired publications and arbitrary entity mutations fail closed.
func (s *Store) SubmitPublishedComposeForm(ctx context.Context, host, path, slot string, values map[string]string) error {
	canonical, err := CanonicalComposeHost(host)
	if err != nil || !validComposePath(path) || len(slot) < 1 || len(slot) > 128 || len(values) > 12 {
		return ErrComposeInvalid
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	if s.syncErr != nil {
		return ErrComposeNotFound
	}
	var org, siteID string
	for _, d := range s.data.ComposeDomains {
		if d.Hostname == canonical && d.Status == "verified" {
			for _, site := range s.data.ComposeSites {
				if site.ID == d.SiteID && site.OrganizationID == d.OrganizationID && site.Status != "archived" {
					org = d.OrganizationID
					siteID = site.ID
					break
				}
			}
		}
	}
	if siteID == "" {
		return ErrComposeNotFound
	}
	var form *ComposeSubmissionForm
	for _, pub := range s.data.ComposePublications {
		if !pub.Active || pub.OrganizationID != org || pub.SiteID != siteID {
			continue
		}
		for _, page := range pub.Pages {
			if page.Path != path || page.GeneratedDetail {
				continue
			}
			form = ComposeFormNode(page.Document.Nodes, slot)
		}
	}
	if !ValidComposeSubmissionForm(form) {
		return ErrComposeNotFound
	}
	if len(values) != len(form.Fields) { // Optional fields may be absent.
		if len(values) > len(form.Fields) {
			return ErrComposeInvalid
		}
	}
	sanitized := make(map[string]string, len(form.Fields))
	for _, f := range form.Fields {
		value, ok := values[f.Key]
		if !ok {
			value = ""
		}
		if len(value) > 2048 || !utf8.ValidString(value) || strings.IndexFunc(value, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' }) >= 0 || (f.Required && strings.TrimSpace(value) == "") {
			return ErrComposeInvalid
		}
		switch f.Kind {
		case "text", "textarea":
			if f.Kind == "text" && strings.ContainsAny(value, "\r\n") {
				return ErrComposeInvalid
			}
		case "email":
			if value != "" {
				address, e := mail.ParseAddress(value)
				if e != nil || address.Address != value || len(value) > 254 {
					return ErrComposeInvalid
				}
			}
		case "number":
			if value != "" && !validComposeSubmissionNumber(value) {
				return ErrComposeInvalid
			}
		case "boolean":
			if value != "" && value != "true" && value != "false" {
				return ErrComposeInvalid
			}
		}
		if ok {
			sanitized[f.Key] = value
		}
	}
	for key := range values {
		known := false
		for _, f := range form.Fields {
			if key == f.Key {
				known = true
				break
			}
		}
		if !known {
			return ErrComposeInvalid
		}
	}
	// Explicit bound prevents unbounded growth of the single persistent state.
	if len(s.data.ComposeSubmissions) >= 5000 {
		return errors.New("submission capacity reached")
	}
	before := cloneState(s.data)
	s.data.ComposeSubmissions = append(s.data.ComposeSubmissions, ComposeSubmission{ID: "submission-" + randomID(), OrganizationID: org, SiteID: siteID, Page: path, Slot: slot, Kind: form.Kind, Values: sanitized, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)})
	return s.persistMutationLocked(before)
}

// Only Workspace administrators with scoped organization.manage may call this
// through compose.submissions.list; never expose it on public HTTP routes.
func (s *Store) ListComposeSubmissions(ctx context.Context, org, siteID string, limit int) ([]ComposeSubmission, error) {
	if limit < 1 || limit > 100 {
		return nil, ErrComposeInvalid
	}
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return nil, lockErr
	}
	defer s.mu.RUnlock()
	if !s.composeSiteActiveLocked(org, siteID) {
		return nil, ErrComposeNotFound
	}
	out := make([]ComposeSubmission, 0)
	for i := len(s.data.ComposeSubmissions) - 1; i >= 0 && len(out) < limit; i-- {
		v := s.data.ComposeSubmissions[i]
		if v.SiteID == siteID && v.OrganizationID == org {
			copy := v
			copy.Values = make(map[string]string, len(v.Values))
			for k, x := range v.Values {
				copy.Values[k] = x
			}
			out = append(out, copy)
		}
	}
	return out, nil
}

// DeleteComposeSubmission permanently removes one inbox item. The caller must
// have passed the Workspace Core's organization.manage authorization. Scope is
// rechecked under the same store lock as persistence to prevent cross-site or
// cross-organization deletion. No public Compose route exposes this operation.
func (s *Store) DeleteComposeSubmission(ctx context.Context, org, siteID, submissionID string) error {
	if org == "" || siteID == "" || submissionID == "" {
		return ErrComposeInvalid
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	if s.syncErr != nil || !s.composeSiteActiveLocked(org, siteID) {
		return ErrComposeNotFound
	}
	for i, item := range s.data.ComposeSubmissions {
		if item.ID != submissionID || item.SiteID != siteID || item.OrganizationID != org {
			continue
		}
		before := cloneState(s.data)
		// Allocate a new slice; never leave deleted personal data in a reused
		// element of the persistent-state backing array.
		remaining := make([]ComposeSubmission, 0, len(s.data.ComposeSubmissions)-1)
		remaining = append(remaining, s.data.ComposeSubmissions[:i]...)
		remaining = append(remaining, s.data.ComposeSubmissions[i+1:]...)
		s.data.ComposeSubmissions = remaining
		return s.persistMutationLocked(before)
	}
	return ErrComposeNotFound
}

func validComposeSubmissionNumber(s string) bool {
	if len(s) > 32 || s == "" {
		return false
	}
	dots := 0
	digits := 0
	for i, c := range s {
		if c == '.' {
			dots++
			continue
		}
		if c == '-' && i == 0 {
			continue
		}
		if c < '0' || c > '9' {
			return false
		}
		digits++
	}
	return digits > 0 && dots <= 1
}
