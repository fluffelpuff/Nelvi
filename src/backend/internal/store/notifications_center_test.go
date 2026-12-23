package store

import "context"

import (
	"testing"
	"time"
)

func TestNotificationCenterPaginationPreferencesAndOwnership(t *testing.T) {
	dir := t.TempDir()
	s, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	alice, err := s.CreateUser(context.Background(), "alice", "Alice", "user", "AlicePass123!")
	if err != nil {
		t.Fatal(err)
	}
	bob, err := s.CreateUser(context.Background(), "bob", "Bob", "user", "BobPass123!")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetNotificationPreference(context.Background(), alice.ID, "bundle.mail", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateNotification(context.Background(), CreateNotificationInput{UserID: alice.ID, BundleID: "bundle.mail", Title: "Muted"}); err != ErrNotificationDisabled {
		t.Fatalf("muted notification stored: %v", err)
	}
	if mustS1fNotificationsEnabled(t, s, alice.ID, "bundle.mail") || !mustS1fNotificationsEnabled(t, s, bob.ID, "bundle.mail") {
		t.Fatal("preference crossed user boundary")
	}
	if err := s.SetNotificationPreference(context.Background(), alice.ID, "", false); err == nil {
		t.Fatal("empty source key allowed")
	}
	if err := s.SetNotificationPreference(context.Background(), alice.ID, "bundle.mail", false); err != nil {
		t.Fatal(err)
	}
	if len(mustS1fListNotificationPreferences(t, s, alice.ID)) != 1 || len(mustS1fListNotificationPreferences(t, s, bob.ID)) != 0 {
		t.Fatal("preferences were not isolated")
	}
	for i := 0; i < 91; i++ {
		_, err = s.CreateNotification(context.Background(), CreateNotificationInput{UserID: alice.ID, BundleID: "bundle.files", Title: "File", Tone: "info"})
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err = s.CreateNotification(context.Background(), CreateNotificationInput{UserID: bob.ID, Title: "Private", Tone: "warning"})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	cursor := ""
	for page := 0; page < 3; page++ {
		items, next, total := mustS1fListNotificationPage(t, s, alice.ID, "", 40, false, cursor)
		if total != 91 {
			t.Fatalf("unread count %d", total)
		}
		if page < 2 && (len(items) != 40 || next == "") {
			t.Fatalf("page %d: %d items, cursor %q", page, len(items), next)
		}
		if page == 2 && (len(items) != 11 || next != "") {
			t.Fatalf("last page %d %q", len(items), next)
		}
		for _, item := range items {
			if seen[item.ID] || item.UserID != alice.ID {
				t.Fatal("duplicate or cross-user notification")
			}
			seen[item.ID] = true
		}
		cursor = next
	}
	if len(seen) != 91 {
		t.Fatal("lost notifications")
	}
	foreign := mustS1fListNotifications(t, s, bob.ID, "", 10, false)[0]
	items, next, total := mustS1fListNotificationPage(t, s, alice.ID, "", 40, false, foreign.ID)
	if len(items) != 0 || next != "" || total != 91 {
		t.Fatal("foreign cursor permitted")
	}
	first := mustS1fListNotifications(t, s, alice.ID, "", 1, false)[0]
	if _, err := s.MarkNotificationRead(context.Background(), first.ID, alice.ID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	_, _, total = mustS1fListNotificationPage(t, s, alice.ID, "", 40, false, "")
	if total != 90 {
		t.Fatalf("read didn't update unread count: %d", total)
	}
	// Open persisted settings under the same state directory.
	s2, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	if mustS1fNotificationsEnabled(t, s2, alice.ID, "bundle.mail") {
		t.Fatal("muted preference lost after reopening store")
	}
	if err := s2.SetNotificationPreference(context.Background(), alice.ID, "bundle.mail", true); err != nil {
		t.Fatal(err)
	}
	if !mustS1fNotificationsEnabled(t, s2, alice.ID, "bundle.mail") {
		t.Fatal("could not enable app")
	}
}
