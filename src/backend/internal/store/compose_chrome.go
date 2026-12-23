package store

import (
	"context"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ComposeSiteChrome contains a finite, text-only, site-wide header/footer and
// navigation model. Public content is snapshotted, never read from live drafts.
type ComposeSiteChrome struct {
	Brand          string                    `json:"brand"`
	Footer         string                    `json:"footer"`
	NavigationMode string                    `json:"navigationMode"` // auto or custom
	Links          []ComposePublicNavigation `json:"links"`
}

func normalizeComposeSiteChrome(chrome ComposeSiteChrome) (ComposeSiteChrome, error) {
	if chrome.NavigationMode == "" {
		chrome.NavigationMode = "auto"
	} // old persisted sites
	if chrome.NavigationMode != "auto" && chrome.NavigationMode != "custom" {
		return ComposeSiteChrome{}, ErrComposeInvalid
	}
	for _, field := range []struct {
		value string
		limit int
	}{{chrome.Brand, 120}, {chrome.Footer, 240}} {
		if len(field.value) > field.limit || !utf8.ValidString(field.value) {
			return ComposeSiteChrome{}, ErrComposeInvalid
		}
		for _, r := range field.value {
			if unicode.IsControl(r) {
				return ComposeSiteChrome{}, ErrComposeInvalid
			}
		}
	}
	if len(chrome.Links) > 16 {
		return ComposeSiteChrome{}, ErrComposeInvalid
	}
	if chrome.NavigationMode == "auto" && len(chrome.Links) > 0 {
		return ComposeSiteChrome{}, ErrComposeInvalid
	}
	seen := map[string]bool{}
	for _, link := range chrome.Links {
		if !validComposePath(link.Path) || validateComposeLabel(link.Title, 80) != nil || seen[link.Path] {
			return ComposeSiteChrome{}, ErrComposeInvalid
		}
		seen[link.Path] = true
	}
	chrome.Links = append([]ComposePublicNavigation(nil), chrome.Links...)
	return chrome, nil
}

func (s *Store) UpdateComposeSiteChrome(ctx context.Context, org, id string, input ComposeSiteChrome, expectedRevision uint64) (ComposeSite, error) {
	if expectedRevision == 0 {
		return ComposeSite{}, ErrComposeInvalid
	}
	chrome, err := normalizeComposeSiteChrome(input)
	if err != nil {
		return ComposeSite{}, err
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return ComposeSite{}, lockErr
	}
	defer s.mu.Unlock()
	for i, site := range s.data.ComposeSites {
		if site.ID != id || site.OrganizationID != org {
			continue
		}
		if site.Status != "draft" || site.Revision != expectedRevision {
			return ComposeSite{}, ErrComposeConflict
		}
		before := cloneState(s.data)
		s.data.ComposeSites[i].Chrome = chrome
		s.data.ComposeSites[i].Revision++
		s.data.ComposeSites[i].UpdatedAt = now()
		if err := s.persistMutationLocked(before); err != nil {
			return ComposeSite{}, err
		}
		result := s.data.ComposeSites[i]
		result.Chrome.Links = append([]ComposePublicNavigation(nil), chrome.Links...)
		return result, nil
	}
	return ComposeSite{}, ErrComposeNotFound
}

func validateComposeChromePages(chrome ComposeSiteChrome, pages []ComposePublishedPage) error {
	if chrome.NavigationMode != "custom" {
		return nil
	}
	paths := map[string]bool{}
	for _, p := range pages {
		paths[p.Path] = true
	}
	for _, link := range chrome.Links {
		if !paths[link.Path] {
			return fmt.Errorf("%w: Navigationsziel %s ist keine gespeicherte aktive Seite", ErrComposeInvalid, strings.TrimSpace(link.Path))
		}
	}
	return nil
}
