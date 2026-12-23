package store

import "context"

import "testing"

func TestPersonalAccentAndWallpaperAccentIndependent(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	admin, ok, readErr10 := s.Authenticate(context.Background(), "admin", "AdminPass123!")
	if readErr10 != nil {
		t.Fatal(readErr10)
	}
	if !ok {
		t.Fatal("authenticate")
	}
	settings := mustS1fSettings(t, s, admin.ID)
	if settings.AccentColor != defaultUserAccentColor {
		t.Fatalf("default UI accent: %s", settings.AccentColor)
	}
	if _, err := s.SetSetting(context.Background(), SettingScopeUser, admin.ID, "ui", "wallpaperaccentcolor", "#123456"); err != nil {
		t.Fatal(err)
	}
	if settings = mustS1fSettings(t, s, admin.ID); settings.AccentColor != "#123456" {
		t.Fatal("legacy personal accent not preserved")
	}
	if _, err := s.SetSetting(context.Background(), SettingScopeUser, admin.ID, "ui", "accentcolor", "#267bca"); err != nil {
		t.Fatal(err)
	}
	settings = mustS1fSettings(t, s, admin.ID)
	if settings.AccentColor != "#267bca" || settings.WallpaperAccentColor != "#123456" {
		t.Fatalf("colors coupled: %+v", settings)
	}
	if _, err := s.UpdateSettings(context.Background(), admin.ID, "", "#344b70"); err != nil {
		t.Fatal(err)
	}
	settings = mustS1fSettings(t, s, admin.ID)
	if settings.BackgroundColor != "#344b70" || settings.AccentColor != "#267bca" {
		t.Fatalf("background changed accent: %+v", settings)
	}
}
