package store

import (
	"context"
	"regexp"
	"strings"
)

// ComposeDesignTokens are typed choices mapped to renderer-owned CSS. Empty values
// keep legacy site and publication snapshots compatible with the system defaults.
// No author CSS strings, arbitrary breakpoints, units or selectors are accepted.
type ComposeDesignTokens struct {
	ContentWidth string `json:"contentWidth,omitempty"` // narrow, standard, wide
	TextScale    string `json:"textScale,omitempty"`    // compact, normal, large
	CornerStyle  string `json:"cornerStyle,omitempty"`  // square, soft, rounded
	SectionGap   string `json:"sectionGap,omitempty"`   // compact, normal, relaxed
	GridCollapse string `json:"gridCollapse,omitempty"` // tablet, mobile
}

// ComposeTheme is a deliberately finite visual token set. Never persist raw CSS,
// HTML or URLs. Fonts are allowlisted and colors are strictly six-digit hex.
type ComposeTheme struct {
	Background string              `json:"background"`
	Surface    string              `json:"surface"`
	Text       string              `json:"text"`
	Accent     string              `json:"accent"`
	Font       string              `json:"font"`
	Spacing    string              `json:"spacing"`
	Tokens     ComposeDesignTokens `json:"tokens"`
}

var composeColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func DefaultComposeTheme() ComposeTheme {
	return ComposeTheme{Background: "#fafbfe", Surface: "#ffffff", Text: "#1d2639", Accent: "#2459b5", Font: "sans", Spacing: "normal"}
}

func normalizeComposeTheme(theme ComposeTheme) (ComposeTheme, error) {
	if !composeColor.MatchString(theme.Background) || !composeColor.MatchString(theme.Surface) || !composeColor.MatchString(theme.Text) || !composeColor.MatchString(theme.Accent) {
		return ComposeTheme{}, ErrComposeInvalid
	}
	if theme.Font != "sans" && theme.Font != "serif" && theme.Font != "mono" {
		return ComposeTheme{}, ErrComposeInvalid
	}
	if theme.Spacing != "compact" && theme.Spacing != "normal" && theme.Spacing != "relaxed" {
		return ComposeTheme{}, ErrComposeInvalid
	}
	theme.Background = strings.ToLower(theme.Background)
	theme.Surface = strings.ToLower(theme.Surface)
	theme.Text = strings.ToLower(theme.Text)
	theme.Accent = strings.ToLower(theme.Accent)
	t := theme.Tokens
	valid := func(v string, permitted ...string) bool {
		if v == "" {
			return true
		} // legacy fallback, not a user-defined value
		for _, choice := range permitted {
			if v == choice {
				return true
			}
		}
		return false
	}
	if !valid(t.ContentWidth, "narrow", "standard", "wide") ||
		!valid(t.TextScale, "compact", "normal", "large") ||
		!valid(t.CornerStyle, "square", "soft", "rounded") ||
		!valid(t.SectionGap, "compact", "normal", "relaxed") ||
		!valid(t.GridCollapse, "tablet", "mobile") {
		return ComposeTheme{}, ErrComposeInvalid
	}
	return theme, nil
}

func (s *Store) UpdateComposeSiteTheme(ctx context.Context, org, id string, input ComposeTheme, expectedRevision uint64) (ComposeSite, error) {
	if expectedRevision == 0 {
		return ComposeSite{}, ErrComposeInvalid
	}
	theme, err := normalizeComposeTheme(input)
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
		s.data.ComposeSites[i].Theme = theme
		s.data.ComposeSites[i].Revision++
		s.data.ComposeSites[i].UpdatedAt = now()
		if err := s.persistMutationLocked(before); err != nil {
			return ComposeSite{}, err
		}
		return s.data.ComposeSites[i], nil
	}
	return ComposeSite{}, ErrComposeNotFound
}
