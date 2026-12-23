package store

import (
	"context"
	"testing"
)

func TestBundleAuditPersistsThroughStore(t *testing.T) {
	dir := t.TempDir()
	s, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AppendBundleAudit(context.Background(), "bundle.install", map[string]any{"id": "example.notes"}, BundleAuditContext{UserID: "u1", Username: "admin", Retention: 10}); err != nil {
		t.Fatal(err)
	}
	if got := mustS1fBundleAuditCount(t, s); got != 1 {
		t.Fatalf("bundle audit count=%d", got)
	}
	items := mustS1fListBundleAudit(t, s, 10)
	if len(items) != 1 || items[0].Action != "bundle.install" || items[0].UserID != "u1" {
		t.Fatalf("unexpected bundle audit: %#v", items)
	}
	reopened, _, err := Open(dir, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := mustS1fBundleAuditCount(t, reopened); got != 1 {
		t.Fatalf("reopened bundle audit count=%d", got)
	}
}
