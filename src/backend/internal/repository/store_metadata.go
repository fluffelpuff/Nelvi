package repository

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Store media remain optional for backwards compatibility with repository/v1.
// Remote links are display-only and NEVER fetched by the Core during a refresh.
func validateStoreMetadata(entry Entry) error {
	if len(entry.IconURL) > 2048 {
		return errors.New("icon URL too long")
	}
	if entry.IconURL != "" {
		if err := validRemote(entry.IconURL); err != nil {
			return fmt.Errorf("icon: %w", err)
		}
	}
	if len(entry.Screenshots) > 8 {
		return errors.New("too many screenshots (max 8)")
	}
	for _, img := range entry.Screenshots {
		if len(img) > 2048 {
			return errors.New("screenshot URL too long")
		}
		if err := validRemote(img); err != nil {
			return fmt.Errorf("screenshot: %w", err)
		}
	}
	if len(entry.Categories) > 8 {
		return errors.New("too many categories (max 8)")
	}
	categories := make(map[string]bool)
	for _, category := range entry.Categories {
		if category != strings.TrimSpace(category) || !utf8.ValidString(category) || utf8.RuneCountInString(category) > 32 || category == "" {
			return errors.New("invalid category")
		}
		key := strings.ToLower(category)
		if categories[key] {
			return errors.New("duplicate category")
		}
		categories[key] = true
	}
	if len(entry.ReleaseNotes) > 4000 || !utf8.ValidString(entry.ReleaseNotes) {
		return errors.New("release notes too long or invalid")
	}
	return nil
}
