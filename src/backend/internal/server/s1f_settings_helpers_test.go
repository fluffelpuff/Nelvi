package server

import (
	"context"
	"nelvi/internal/store"
	"testing"
)

func mustS1fSetting(t testing.TB, db interface {
	Setting(context.Context, string, string, string, string) (store.SettingRecord, bool, error)
}, scope, owner, ns, key string) (store.SettingRecord, bool) {
	t.Helper()
	v, ok, e := db.Setting(context.Background(), scope, owner, ns, key)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
func mustS1fUserSettings(t testing.TB, s *Server, id string) store.UserSettings {
	t.Helper()
	v, e := s.userSettings(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fUserSettingsFor(t testing.TB, s *Server, user store.PublicUser) store.UserSettings {
	t.Helper()
	v, e := s.userSettingsFor(context.Background(), user)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fWorkspacePolicy(t testing.TB, s *Server, user store.PublicUser) workspacePolicy {
	t.Helper()
	v, e := s.workspacePolicyFor(context.Background(), user)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fWorkspaceMode(t testing.TB, s *Server, user store.PublicUser, p workspacePolicy) string {
	t.Helper()
	v, e := s.resolvedWorkspaceMode(context.Background(), user, p)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fResolveLocale(t testing.TB, s *Server, user store.PublicUser, locale string) string {
	t.Helper()
	v, e := s.resolveLocale(context.Background(), user, locale)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fResolveLocaleWithSource(t testing.TB, s *Server, user store.PublicUser, locale string) (string, string) {
	t.Helper()
	v, src, e := s.resolveLocaleWithSource(context.Background(), user, locale)
	if e != nil {
		t.Fatal(e)
	}
	return v, src
}
func mustS1fSettingsPayload(t testing.TB, s *Server, user store.PublicUser, settings store.UserSettings, src string) map[string]any {
	t.Helper()
	v, e := s.settingsPayloadForUser(context.Background(), user, settings, src)
	if e != nil {
		t.Fatal(e)
	}
	return jsonObject(t, v)
}
func mustS1fLocaleDefault(t testing.TB, s *Server, scope, owner string) string {
	t.Helper()
	v, e := s.localeDefault(context.Background(), scope, owner)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
