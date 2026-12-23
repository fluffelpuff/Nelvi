package server

import "context"

import (
	"testing"

	"nelvi/internal/config"
	"nelvi/internal/store"
)

func TestNotificationCenterHonorsSourcePreferences(t *testing.T) {
	dataStore := testStore(t)
	srv, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), EventReplayCapacity: 64}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	admin := mustListUsers(t, dataStore)[0]
	colleague, err := dataStore.CreateUser(context.Background(), "notify-colleague", "Colleague", "user", "SecretPass123!")
	if err != nil {
		t.Fatal(err)
	}
	if err := dataStore.SetNotificationPreference(context.Background(), admin.ID, "bundle.mail", false); err != nil {
		t.Fatal(err)
	}
	send := func(userID, bundleID string) int {
		t.Helper()
		items, err := srv.createNotifications(context.Background(), notificationCreateContext{UserID: userID, BundleID: bundleID, Title: "New mail", Tone: "info"})
		if err != nil {
			t.Fatal(err)
		}
		return len(items)
	}
	if send(admin.ID, "bundle.mail") != 0 {
		t.Fatal("muted app delivered notification")
	}
	if send(admin.ID, "bundle.files") != 1 {
		t.Fatal("other app was muted")
	}
	if send(colleague.ID, "bundle.mail") != 1 {
		t.Fatal("one user's preference muted another user")
	}
	if err := dataStore.SetNotificationPreference(context.Background(), admin.ID, "bundle.mail", true); err != nil {
		t.Fatal(err)
	}
	if send(admin.ID, "bundle.mail") != 1 {
		t.Fatal("re-enabled app still muted")
	}
	if err := dataStore.SetNotificationPreference(context.Background(), admin.ID, "@system", false); err != nil {
		t.Fatal(err)
	}
	if send(admin.ID, "") != 0 {
		t.Fatal("disabled system source delivered notification")
	}
	page, next, unread := mustS1fListNotificationPage(t, dataStore, admin.ID, store.DefaultOrganizationID, 40, false, "")
	if len(page) != 2 || next != "" || unread != 2 {
		t.Fatalf("incorrect history: %d, %q, %d", len(page), next, unread)
	}
}
