package server

import "context"

import (
	"testing"

	"nelvi/internal/distribution"
	"nelvi/internal/store"
)

func TestDistributionPresentationDefaultsYieldToUserPreferences(t *testing.T) {
	repo, _, err := store.Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	admin, ok, readErr15 := repo.Authenticate(context.Background(), "admin", "AdminPass123!")
	if readErr15 != nil {
		t.Fatal(readErr15)
	}
	if !ok {
		t.Fatal("bootstrap admin authentication failed")
	}
	s := &Server{
		store: repo,
		distributionManifest: distribution.Manifest{
			Defaults: distribution.Defaults{Theme: "dark", BackgroundColor: "#20242a", Wallpaper: "silk"},
		},
	}

	defaults := mustS1fUserSettings(t, s, admin.ID)
	if defaults.Theme != "dark" || defaults.BackgroundColor != "#20242a" || defaults.WallpaperID != "silk" {
		t.Fatalf("distribution defaults not used for untouched user: %#v", defaults)
	}

	updated, err := s.updateUserSettings(context.Background(), admin.ID, "light", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Theme != "light" || updated.BackgroundColor != "#20242a" || updated.WallpaperID != "silk" {
		t.Fatalf("theme-only update unexpectedly froze background default: %#v", updated)
	}

	// A later distribution default must still reach a user who never chose a
	// personal background color.
	s.distributionManifest.Defaults.BackgroundColor = "#30343a"
	s.distributionManifest.Defaults.Wallpaper = "mesh"
	resolved := mustS1fUserSettings(t, s, admin.ID)
	if resolved.Theme != "light" || resolved.BackgroundColor != "#30343a" || resolved.WallpaperID != "mesh" {
		t.Fatalf("distribution appearance defaults should still flow through: %#v", resolved)
	}

	updated, err = s.updateUserSettings(context.Background(), admin.ID, "", "#abcdef", "halo")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Theme != "light" || updated.BackgroundColor != "#abcdef" || updated.WallpaperID != "halo" {
		t.Fatalf("unexpected background-only update: %#v", updated)
	}

	s.distributionManifest.Defaults.BackgroundColor = "#111111"
	resolved = mustS1fUserSettings(t, s, admin.ID)
	if resolved.Theme != "light" || resolved.BackgroundColor != "#abcdef" || resolved.WallpaperID != "halo" {
		t.Fatalf("explicit user preferences must override later distribution defaults: %#v", resolved)
	}
}
