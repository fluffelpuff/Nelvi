package server

import (
	"context"
	"nelvi/internal/store"
	"testing"
)

func mustS1fAddonAuditCount(t testing.TB, db interface {
	AddonAuditCount(context.Context) (int, error)
}) int {
	t.Helper()
	v, e := db.AddonAuditCount(context.Background())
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
func mustS1fListNotifications(t testing.TB, db interface {
	ListNotifications(context.Context, string, string, int, bool) ([]store.NotificationRecord, error)
}, user, org string, limit int, unread bool) []store.NotificationRecord {
	t.Helper()
	v, e := db.ListNotifications(context.Background(), user, org, limit, unread)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fListNotificationPage(t testing.TB, db interface {
	ListNotificationPage(context.Context, string, string, int, bool, string) ([]store.NotificationRecord, string, int, error)
}, user, org string, limit int, unread bool, before string) ([]store.NotificationRecord, string, int) {
	t.Helper()
	v, c, n, e := db.ListNotificationPage(context.Background(), user, org, limit, unread, before)
	if e != nil {
		t.Fatal(e)
	}
	return v, c, n
}
