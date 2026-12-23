package store

import "context"

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBootstrapAndUserLifecycle(t *testing.T) {
	dir := t.TempDir()
	s, generated, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	if generated != "" {
		t.Fatalf("unexpected generated password")
	}
	admin, ok, readErr21 := s.Authenticate(context.Background(), "admin", "AdminPass123!")
	if readErr21 != nil {
		t.Fatal(readErr21)
	}
	if !ok || admin.Role != "admin" {
		t.Fatalf("bootstrap admin authentication failed")
	}

	user, err := s.CreateUser(context.Background(), "alice", "Alice", "user", "AlicePass123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, readErr30 := s.Authenticate(context.Background(), "alice", "AlicePass123!"); readErr30 != nil || (!ok) {
		t.Fatalf("created user cannot authenticate")
	}
	if _, err := s.UpdateUser(context.Background(), user.ID, "Alice Updated", "user", false, user.GroupIDs); err != nil {
		t.Fatal(err)
	}
	if _, ok, readErr36 := s.Authenticate(context.Background(), "alice", "AlicePass123!"); readErr36 != nil || (ok) {
		t.Fatalf("disabled user can authenticate")
	}

	if _, err := s.UpdateUser(context.Background(), admin.ID, admin.DisplayName, "user", true, admin.GroupIDs); err == nil {
		t.Fatalf("last admin invariant not enforced")
	}
}

func TestInteractiveInitialSetup(t *testing.T) {
	s, generated, err := Open(t.TempDir(), "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	if generated != "" {
		t.Fatalf("interactive setup must never generate a password")
	}
	if !func() bool {
		required, err := s.SetupRequired(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return required
	}() {
		t.Fatalf("fresh store without bootstrap secret must require setup")
	}
	admin, err := s.CompleteInitialSetup(context.Background(), "owner", "Owner", "OwnerPass123!")
	if err != nil {
		t.Fatal(err)
	}
	if admin.Role != "admin" || func() bool {
		required, err := s.SetupRequired(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return required
	}() {
		t.Fatalf("setup did not create the first administrator")
	}
	if _, ok, readErr63 := s.Authenticate(context.Background(), "owner", "OwnerPass123!"); readErr63 != nil || (!ok) {
		t.Fatalf("setup administrator cannot authenticate")
	}
	if _, err := s.CompleteInitialSetup(context.Background(), "second", "Second", "SecondPass123!"); err == nil {
		t.Fatalf("initial setup must only be completable once")
	}
}

func TestOfflineAdministratorPasswordRecovery(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "OldAdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	admin, ok, readErr76 := s.Authenticate(context.Background(), "admin", "OldAdminPass123!")
	if readErr76 != nil {
		t.Fatal(readErr76)
	}
	if !ok {
		t.Fatal("bootstrap administrator authentication failed")
	}
	rawSession, _, err := s.CreateSession(context.Background(), admin.ID, "recovery-test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	rawToken, _, err := s.CreateAPIToken(context.Background(), admin.ID, "recovery-test", time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResetAdministratorPassword(context.Background(), "admin", "NewAdminPass123!"); err != nil {
		t.Fatal(err)
	}
	if _, ok, readErr91 := s.Authenticate(context.Background(), "admin", "OldAdminPass123!"); readErr91 != nil || (ok) {
		t.Fatal("old administrator password still works")
	}
	if _, ok, readErr94 := s.Authenticate(context.Background(), "admin", "NewAdminPass123!"); readErr94 != nil || (!ok) {
		t.Fatal("new administrator password does not work")
	}
	if _, _, ok, readErr97 := s.ResolveSession(context.Background(), rawSession); readErr97 != nil || (ok) {
		t.Fatal("password recovery did not revoke existing session")
	}
	if _, _, ok, readErr100 := s.ResolveAPIToken(context.Background(), rawToken); readErr100 != nil || (ok) {
		t.Fatal("password recovery did not revoke existing API token")
	}
	user, err := s.CreateUser(context.Background(), "regular", "Regular", "user", "RegularPass123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResetAdministratorPassword(context.Background(), user.Username, "AnotherPass123!"); err == nil {
		t.Fatal("offline recovery must not reset non-administrator passwords")
	}
}

func TestGroupsAndEffectivePermissions(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	group, err := s.CreateGroup(context.Background(), "Operators", "Test", []string{"example.read", "example.write"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := s.CreateUser(context.Background(), "bob", "Bob", "user", "BobPass123!")
	if err != nil {
		t.Fatal(err)
	}
	updated, err := s.UpdateUser(context.Background(), user.ID, user.DisplayName, "user", true, []string{group.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.GroupIDs) < 2 {
		t.Fatalf("default group not retained: %#v", updated.GroupIDs)
	}
	permissions, readErr152 := s.EffectivePermissions(context.Background(), user.ID)
	if readErr152 != nil {
		t.Fatal(readErr152)
	}
	found := false
	for _, permission := range permissions {
		if permission == "example.write" {
			found = true
		}
	}
	if !found {
		t.Fatalf("group permission missing: %#v", permissions)
	}
	if err := s.DeleteGroup(context.Background(), group.ID); err != nil {
		t.Fatal(err)
	}
}

func TestEntityRevisionLifecycle(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	created, err := s.CreateEntity(context.Background(), "example.note", map[string]any{"title": "One"})
	if err != nil {
		t.Fatal(err)
	}
	if created.Revision != 1 {
		t.Fatalf("unexpected revision %d", created.Revision)
	}
	updated, err := s.UpdateEntity(context.Background(), created.Type, created.ID, map[string]any{"title": "Two"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Revision != 2 {
		t.Fatalf("unexpected revision %d", updated.Revision)
	}
	if _, err := s.UpdateEntity(context.Background(), created.Type, created.ID, map[string]any{"title": "Stale"}, 1); err != ErrRevisionConflict {
		t.Fatalf("stale update accepted: %v", err)
	}
	if err := s.DeleteEntity(context.Background(), created.Type, created.ID, 2); err != nil {
		t.Fatal(err)
	}
}

func TestOpenRejectsNonBaselineStateVersion(t *testing.T) {
	for _, version := range []int{14, 999} {
		dir := t.TempDir()
		raw := []byte(fmt.Sprintf(`{"version":%d,"users":[],"settings":{}}`, version))
		if err := os.WriteFile(filepath.Join(dir, "nelvi-state.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := Open(dir, "admin", "AdminPass123!"); err == nil || !strings.Contains(err.Error(), "does not migrate pre-RC state") {
			t.Fatalf("expected baseline rejection for v%d, got %v", version, err)
		}
	}
}

func TestFailedPersistenceRollsBackInMemoryMutation(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	brokenRoot := t.TempDir()
	brokenPath := filepath.Join(brokenRoot, "state-target")
	if err := os.Mkdir(brokenPath, 0o700); err != nil {
		t.Fatal(err)
	}
	s.path = brokenPath

	if _, err := s.CreateEntity(context.Background(), "example.rollback", map[string]any{"title": "must not stick"}); err == nil {
		t.Fatal("expected persistence failure")
	}
	if got := mustS1fListEntities(t, s, "example.rollback"); len(got) != 0 {
		t.Fatalf("failed persisted mutation leaked into memory: %#v", got)
	}
}

func TestScopedSettingsThemeContract(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	admin, ok, readErr212 := s.Authenticate(context.Background(), "admin", "AdminPass123!")
	if readErr212 != nil {
		t.Fatal(readErr212)
	}
	if !ok {
		t.Fatal("admin auth failed")
	}
	if got := mustS1fSettings(t, s, admin.ID); got.Theme != "system" || got.BackgroundColor != "#3157c8" {
		t.Fatalf("default settings=%+v", got)
	}
	if _, err := s.UpdateSettings(context.Background(), admin.ID, "dark", "#AABBCC"); err != nil {
		t.Fatal(err)
	}
	if got := mustS1fSettings(t, s, admin.ID); got.Theme != "dark" || got.BackgroundColor != "#aabbcc" {
		t.Fatalf("settings=%+v", got)
	}
	item, ok := mustS1fSetting(t, s, SettingScopeUser, admin.ID, "ui", "theme")
	if !ok || item.Value != "dark" || item.Revision != 1 {
		t.Fatalf("scoped theme=%+v ok=%v", item, ok)
	}
	background, ok := mustS1fSetting(t, s, SettingScopeUser, admin.ID, "ui", "backgroundcolor")
	if !ok || background.Value != "#aabbcc" || background.Revision != 1 {
		t.Fatalf("scoped background=%+v ok=%v", background, ok)
	}
	if _, err := s.UpdateSettings(context.Background(), admin.ID, "dark", "not-a-color"); err == nil {
		t.Fatal("invalid background color accepted")
	}
	if _, err := s.SetSetting(context.Background(), SettingScopeSystem, "", "files", "max-upload-mode", "default"); err != nil {
		t.Fatal(err)
	}
	items := mustS1fListSettings(t, s, SettingScopeSystem, "", "files")
	if len(items) != 1 || items[0].Key != "max-upload-mode" {
		t.Fatalf("system settings=%+v", items)
	}
	if _, err := s.SetSetting(context.Background(), SettingScopeApp, "example.notes.app", "general", "autosave", true); err != nil {
		t.Fatal(err)
	}
	appItem, ok := mustS1fSetting(t, s, SettingScopeApp, "example.notes.app", "general", "autosave")
	if !ok || appItem.Value != true {
		t.Fatalf("app setting=%+v ok=%v", appItem, ok)
	}
}
