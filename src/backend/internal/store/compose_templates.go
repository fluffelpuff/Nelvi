package store

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Templates are typed visual presets, never author-supplied HTML, CSS,
// scripts, classes or arbitrary DOM attributes. Names and overrides are data.
type ComposeButtonTemplate struct {
	Background string `json:"background"`
	Foreground string `json:"foreground"`
	Radius     int    `json:"radius"`
	PaddingX   int    `json:"paddingX"`
	PaddingY   int    `json:"paddingY"`
	FontWeight int    `json:"fontWeight"`
	Hover      string `json:"hover"`
}
type ComposeTemplateDefinition struct {
	Kind    string `json:"kind"`
	Extends string `json:"extends,omitempty"`
	// Preset selects renderer-owned variants only, not arbitrary CSS.
	Preset string                 `json:"preset,omitempty"`
	Button *ComposeButtonTemplate `json:"button,omitempty"`
}
type ComposeTemplates struct {
	// Backward compatibility with RC12.87: website button.primary override.
	ButtonPrimary *ComposeButtonTemplate               `json:"buttonPrimary,omitempty"`
	Registry      map[string]ComposeTemplateDefinition `json:"registry,omitempty"`
	Fragments     map[string]ComposeFragmentDefinition `json:"fragments,omitempty"`
}

var composeTemplateName = regexp.MustCompile(`^(button|heading|text|section)\.[a-z][a-z0-9-]{0,39}$`)

func validComposeTemplateName(kind, name string) bool {
	return composeTemplateName.MatchString(name) && strings.HasPrefix(name, kind+".")
}
func DefaultComposeButtonPrimary() ComposeButtonTemplate {
	return ComposeButtonTemplate{Background: "#2459b5", Foreground: "#ffffff", Radius: 10, PaddingX: 22, PaddingY: 10, FontWeight: 650, Hover: "subtle"}
}
func normalizeComposeButtonTemplate(value ComposeButtonTemplate) (ComposeButtonTemplate, error) {
	if !composeColor.MatchString(value.Background) || !composeColor.MatchString(value.Foreground) || value.Radius < 0 || value.Radius > 48 || value.PaddingX < 4 || value.PaddingX > 64 || value.PaddingY < 4 || value.PaddingY > 32 || (value.FontWeight != 400 && value.FontWeight != 500 && value.FontWeight != 600 && value.FontWeight != 650 && value.FontWeight != 700 && value.FontWeight != 800) || (value.Hover != "none" && value.Hover != "subtle" && value.Hover != "strong") {
		return ComposeButtonTemplate{}, ErrComposeInvalid
	}
	value.Background = normalizeHex(value.Background)
	value.Foreground = normalizeHex(value.Foreground)
	return value, nil
}
func normalizeHex(s string) string { return strings.ToLower(s) }
func templatePreset(kind, preset string) bool {
	switch kind {
	case "button":
		return preset == "primary" || preset == "secondary"
	case "heading":
		return preset == "hero" || preset == "section"
	case "text":
		return preset == "body" || preset == "muted"
	case "section":
		return preset == "default" || preset == "wide"
	}
	return false
}
func systemComposeTemplateRegistry() map[string]ComposeTemplateDefinition {
	b := DefaultComposeButtonPrimary()
	return map[string]ComposeTemplateDefinition{
		"button.primary":   {Kind: "button", Preset: "primary", Button: &b},
		"button.secondary": {Kind: "button", Preset: "secondary"},
		"heading.hero":     {Kind: "heading", Preset: "hero"},
		"heading.section":  {Kind: "heading", Preset: "section"},
		"text.body":        {Kind: "text", Preset: "body"},
		"text.muted":       {Kind: "text", Preset: "muted"},
		"section.default":  {Kind: "section", Preset: "default"},
		"section.wide":     {Kind: "section", Preset: "wide"},
	}
}
func cloneComposeTemplates(t ComposeTemplates) ComposeTemplates {
	out := ComposeTemplates{}
	if t.ButtonPrimary != nil {
		b := *t.ButtonPrimary
		out.ButtonPrimary = &b
	}
	if t.Registry != nil {
		out.Registry = make(map[string]ComposeTemplateDefinition, len(t.Registry))
		for key, v := range t.Registry {
			if v.Button != nil {
				b := *v.Button
				v.Button = &b
			}
			out.Registry[key] = v
		}
	}
	if t.Fragments != nil {
		out.Fragments = make(map[string]ComposeFragmentDefinition, len(t.Fragments))
		for k, v := range t.Fragments {
			v.Root = cloneComposeDocument(&ComposeDocument{Nodes: []ComposeNode{v.Root}}).Nodes[0]
			out.Fragments[k] = v
		}
	}
	return out
}
func normalizeComposeTemplates(input ComposeTemplates) (ComposeTemplates, error) {
	if len(input.Registry) > 48 || len(input.Fragments) > 24 {
		return ComposeTemplates{}, ErrComposeInvalid
	}
	result := cloneComposeTemplates(input)
	if result.ButtonPrimary != nil {
		v, err := normalizeComposeButtonTemplate(*result.ButtonPrimary)
		if err != nil {
			return ComposeTemplates{}, err
		}
		result.ButtonPrimary = &v
	}
	for name, fragment := range result.Fragments {
		if !validComposeFragmentDefinition(name, fragment) {
			return ComposeTemplates{}, ErrComposeInvalid
		}
	}
	for name, v := range result.Registry {
		if !validComposeTemplateName(v.Kind, name) || (v.Extends != "" && (!validComposeTemplateName(v.Kind, v.Extends) || v.Extends == name)) || (v.Preset != "" && !templatePreset(v.Kind, v.Preset)) || (v.Button != nil && v.Kind != "button") {
			return ComposeTemplates{}, ErrComposeInvalid
		}
		if v.Button != nil {
			b, err := normalizeComposeButtonTemplate(*v.Button)
			if err != nil {
				return ComposeTemplates{}, err
			}
			v.Button = &b
		}
		result.Registry[name] = v
	}
	return result, nil
}
func overlayComposeTemplates(parent, child ComposeTemplates) ComposeTemplates {
	result := cloneComposeTemplates(parent)
	if child.ButtonPrimary != nil {
		v := *child.ButtonPrimary
		result.ButtonPrimary = &v
		if result.Registry == nil {
			result.Registry = map[string]ComposeTemplateDefinition{}
		}
		// Legacy website button.primary is a real scoped override and wins
		// over inherited named variants, unless this scope also names it.
		if _, explicitlyNamed := child.Registry["button.primary"]; !explicitlyNamed {
			result.Registry["button.primary"] = ComposeTemplateDefinition{Kind: "button", Preset: "primary", Button: &v}
		}
	}
	if len(child.Registry) > 0 {
		if result.Registry == nil {
			result.Registry = map[string]ComposeTemplateDefinition{}
		}
		for name, v := range cloneComposeTemplates(child).Registry {
			result.Registry[name] = v
		}
	}
	if len(child.Fragments) > 0 {
		if result.Fragments == nil {
			result.Fragments = map[string]ComposeFragmentDefinition{}
		}
		for name, v := range cloneComposeTemplates(child).Fragments {
			result.Fragments[name] = v
		}
	}
	return result
}

// resolveComposeTemplates flattens transitive inheritance at publish time.
// A cycle, missing parent or cross-kind inheritance aborts the publication.
// Snapshots contain only fully validated, resolved variants.
func resolveComposeTemplates(input ComposeTemplates) (ComposeTemplates, error) {
	normalized, err := normalizeComposeTemplates(input)
	if err != nil {
		return ComposeTemplates{}, err
	}
	raw := systemComposeTemplateRegistry()
	if normalized.ButtonPrimary != nil {
		p := raw["button.primary"]
		p.Button = normalized.ButtonPrimary
		raw["button.primary"] = p
	}
	for name, variant := range normalized.Registry {
		raw[name] = variant
	}
	resolved := make(map[string]ComposeTemplateDefinition, len(raw))
	visiting := map[string]bool{}
	var resolve func(string) (ComposeTemplateDefinition, error)
	resolve = func(name string) (ComposeTemplateDefinition, error) {
		if value, ok := resolved[name]; ok {
			return value, nil
		}
		value, ok := raw[name]
		if !ok || visiting[name] {
			return ComposeTemplateDefinition{}, fmt.Errorf("%w: template missing or cyclic: %s", ErrComposeInvalid, name)
		}
		visiting[name] = true
		parent := value.Extends
		if parent == "" && value.Preset == "" {
			switch value.Kind {
			case "button":
				parent = "button.primary"
			case "heading":
				parent = "heading.section"
			case "text":
				parent = "text.body"
			case "section":
				parent = "section.default"
			}
		}
		if parent == name {
			return ComposeTemplateDefinition{}, ErrComposeInvalid
		}
		if parent != "" {
			if !validComposeTemplateName(value.Kind, parent) {
				return ComposeTemplateDefinition{}, ErrComposeInvalid
			}
			base, e := resolve(parent)
			if e != nil {
				return ComposeTemplateDefinition{}, e
			}
			if value.Preset == "" {
				value.Preset = base.Preset
			}
			if value.Button == nil && base.Button != nil {
				v := *base.Button
				value.Button = &v
			}
		}
		if !templatePreset(value.Kind, value.Preset) {
			return ComposeTemplateDefinition{}, ErrComposeInvalid
		}
		value.Extends = ""
		resolved[name] = value
		delete(visiting, name)
		return value, nil
	}
	names := make([]string, 0, len(raw))
	for name := range raw {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if _, err := resolve(name); err != nil {
			return ComposeTemplates{}, err
		}
	}
	fragments := systemComposeFragmentRegistry()
	for name, fragment := range normalized.Fragments {
		fragments[name] = fragment
	}
	result := ComposeTemplates{Registry: resolved, Fragments: fragments}
	if b := resolved["button.primary"].Button; b != nil {
		copy := *b
		result.ButtonPrimary = &copy
	}
	return result, nil
}

// Compatibility helper for the legacy site-only public projection.
func resolvedComposeTemplates(t ComposeTemplates) ComposeTemplates {
	r, err := resolveComposeTemplates(t)
	if err != nil {
		return ComposeTemplates{ButtonPrimary: ptrComposeDefault()}
	}
	// Public projections require only renderer-owned style presets. The Core
	// has already expanded linked fragments into immutable page nodes.
	r.Fragments = nil
	return r
}
func ptrComposeDefault() *ComposeButtonTemplate { b := DefaultComposeButtonPrimary(); return &b }

func (s *Store) UpdateComposeSiteTemplates(ctx context.Context, org, id string, input ComposeTemplates, expectedRevision uint64) (ComposeSite, error) {
	if expectedRevision == 0 {
		return ComposeSite{}, ErrComposeInvalid
	}
	templates, err := normalizeComposeTemplates(input)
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
		candidate := site
		candidate.Templates = templates
		if _, err = s.resolveSiteTemplatesLocked(candidate); err != nil {
			return ComposeSite{}, err
		}
		before := cloneState(s.data)
		s.data.ComposeSites[i].Templates = templates
		s.data.ComposeSites[i].Revision++
		s.recordComposeTemplateRevisionLocked(org, "", id, s.data.ComposeSites[i].Revision, templates)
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
