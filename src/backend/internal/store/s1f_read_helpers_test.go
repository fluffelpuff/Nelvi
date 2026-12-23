package store

import (
	"context"
	"testing"
)

func mustS1fListBundleAudit(t testing.TB, db interface {
	ListBundleAudit(context.Context, int) ([]BundleAuditEntry, error)
}, limit int) []BundleAuditEntry {
	t.Helper()
	v, e := db.ListBundleAudit(context.Background(), limit)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fBundleAuditCount(t testing.TB, db interface {
	BundleAuditCount(context.Context) (int, error)
}) int {
	t.Helper()
	v, e := db.BundleAuditCount(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fListCommandAudit(t testing.TB, db interface {
	ListCommandAudit(context.Context, int) ([]CommandAuditEntry, error)
}, limit int) []CommandAuditEntry {
	t.Helper()
	v, e := db.ListCommandAudit(context.Background(), limit)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fCommandAuditCount(t testing.TB, db interface {
	CommandAuditCount(context.Context) (int, error)
}) int {
	t.Helper()
	v, e := db.CommandAuditCount(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fReliabilityCounts(t testing.TB, db interface {
	ReliabilityCounts(context.Context) (int, int, error)
}) (int, int) {
	t.Helper()
	a, b, e := db.ReliabilityCounts(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	return a, b
}
func mustS1fPendingOutbox(t testing.TB, db interface {
	PendingOutbox(context.Context, int) ([]OutboxEvent, error)
}, limit int) []OutboxEvent {
	t.Helper()
	v, e := db.PendingOutbox(context.Background(), limit)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fNotificationsEnabled(t testing.TB, db interface {
	NotificationsEnabled(context.Context, string, string) (bool, error)
}, user, bundle string) bool {
	t.Helper()
	v, e := db.NotificationsEnabled(context.Background(), user, bundle)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fListNotificationPreferences(t testing.TB, db interface {
	ListNotificationPreferences(context.Context, string) ([]NotificationPreference, error)
}, user string) []NotificationPreference {
	t.Helper()
	v, e := db.ListNotificationPreferences(context.Background(), user)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fListNotifications(t testing.TB, db interface {
	ListNotifications(context.Context, string, string, int, bool) ([]NotificationRecord, error)
}, user, org string, limit int, unread bool) []NotificationRecord {
	t.Helper()
	v, e := db.ListNotifications(context.Background(), user, org, limit, unread)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fListNotificationPage(t testing.TB, db interface {
	ListNotificationPage(context.Context, string, string, int, bool, string) ([]NotificationRecord, string, int, error)
}, user, org string, limit int, unread bool, before string) ([]NotificationRecord, string, int) {
	t.Helper()
	v, c, n, e := db.ListNotificationPage(context.Background(), user, org, limit, unread, before)
	if e != nil {
		t.Fatal(e)
	}
	return v, c, n
}
