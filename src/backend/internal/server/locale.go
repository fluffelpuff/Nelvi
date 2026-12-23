package server

import (
	"context"
	"strings"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

var supportedLocales = []string{"en-US", "de-DE"}

func validLocalePreference(value string) bool {
	value = normalizeLocalePreference(value)
	return value == "auto" || value == "de-DE" || value == "en-US"
}

func normalizeLocalePreference(value string) string {
	value = strings.TrimSpace(value)
	if strings.EqualFold(value, "auto") || value == "" {
		return "auto"
	}
	return normalizeSupportedLocale(value)
}

func normalizeSupportedLocale(value string) string {
	value = strings.TrimSpace(strings.ReplaceAll(value, "_", "-"))
	lower := strings.ToLower(value)
	switch {
	case lower == "de" || strings.HasPrefix(lower, "de-"):
		return "de-DE"
	case lower == "en" || strings.HasPrefix(lower, "en-"):
		return "en-US"
	default:
		return ""
	}
}

func requestLocale(request protocol.Request) string {
	if request.Context == nil {
		return ""
	}
	return strings.TrimSpace(request.Context.Locale)
}

// resolveLocale follows the platform precedence contract:
// explicit user -> organization -> instance -> (explicit auto: browser/device) -> en-US.
func (s *Server) resolveLocale(ctx context.Context, user store.PublicUser, browserLocale string) (string, error) {
	resolved, _, err := s.resolveLocaleWithSource(ctx, user, browserLocale)
	return resolved, err
}

// resolveLocaleWithSource resolves the effective locale and reports which layer
// supplied it. Explicit "auto" values continue down the precedence chain;
// only an explicitly selected auto preference enables browser detection.
func (s *Server) resolveLocaleWithSource(ctx context.Context, user store.PublicUser, browserLocale string) (string, string, error) {
	autoRequested := false
	if value, ok, err := s.store.Setting(ctx, store.SettingScopeUser, user.ID, "ui", "locale"); err != nil {
		return "", "", err
	} else if ok {
		if locale, valid := value.Value.(string); valid {
			if normalized := normalizeSupportedLocale(locale); normalized != "" {
				return normalized, "user", nil
			}
			if strings.EqualFold(strings.TrimSpace(locale), "auto") {
				autoRequested = true
			}
		}
	}
	if user.OrganizationID != "" {
		if value, ok, err := s.store.Setting(ctx, store.SettingScopeOrganization, user.OrganizationID, "ui", "locale"); err != nil {
			return "", "", err
		} else if ok {
			if locale, valid := value.Value.(string); valid {
				if normalized := normalizeSupportedLocale(locale); normalized != "" {
					return normalized, "organization", nil
				}
				if strings.EqualFold(strings.TrimSpace(locale), "auto") {
					autoRequested = true
				}
			}
		}
	}
	if value, ok, err := s.store.Setting(ctx, store.SettingScopeSystem, "", "ui", "locale"); err != nil {
		return "", "", err
	} else if ok {
		if locale, valid := value.Value.(string); valid {
			if normalized := normalizeSupportedLocale(locale); normalized != "" {
				return normalized, "instance", nil
			}
			if strings.EqualFold(strings.TrimSpace(locale), "auto") {
				autoRequested = true
			}
		}
	}
	if autoRequested {
		if normalized := normalizeSupportedLocale(browserLocale); normalized != "" {
			return normalized, "browser", nil
		}
	}
	return "en-US", "fallback", nil
}

func localeContext(preference, resolved, source string) map[string]any {
	return map[string]any{
		"preference": preference,
		"resolved":   resolved,
		"source":     source,
		"available":  append([]string(nil), supportedLocales...),
		"fallback":   "en-US",
	}
}
