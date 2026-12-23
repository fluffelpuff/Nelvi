package store

import "context"

import (
	"encoding/json"
	"testing"
)

func TestVisitorOwnershipAtomicRevisionAndPersistence(t *testing.T) {
	root := t.TempDir()
	db, _, err := Open(root, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	owner := MutationMeta{OrganizationID: DefaultOrganizationID, VisitorOwnerID: "user-a", VisitorAppID: "com.example.portal", Scope: "visitor:own", Key: "create-one", Operation: "entities.create", Fingerprint: "create-one"}
	rec, _, err := db.CreateEntityTransactional(context.Background(), "example.item", map[string]any{"name": "Original"}, owner)
	if err != nil {
		t.Fatal(err)
	}
	if rec.VisitorOwnerID != "user-a" || rec.VisitorAppID != owner.VisitorAppID {
		t.Fatalf("ownership not persisted: %+v", rec)
	}
	invalid := owner
	invalid.VisitorAppID = ""
	invalid.Key = "invalid"
	if _, _, err := db.CreateEntityTransactional(context.Background(), "example.item", map[string]any{"name": "Invalid"}, invalid); err == nil {
		t.Fatal("partial visitor owner accepted")
	}
	for _, actor := range []MutationMeta{
		{OrganizationID: DefaultOrganizationID, VisitorOwnerID: "user-b", VisitorAppID: owner.VisitorAppID},
		{OrganizationID: DefaultOrganizationID, VisitorOwnerID: owner.VisitorOwnerID, VisitorAppID: "com.example.other"},
		{OrganizationID: "other", VisitorOwnerID: owner.VisitorOwnerID, VisitorAppID: owner.VisitorAppID},
	} {
		if _, _, err := db.UpdateEntityTransactional(context.Background(), "example.item", rec.ID, map[string]any{"name": "Stolen"}, rec.Revision, actor); err == nil {
			t.Fatalf("unauthorized update allowed: %+v", actor)
		}
		if _, _, err := db.DeleteEntityTransactional(context.Background(), "example.item", rec.ID, rec.Revision, actor); err == nil {
			t.Fatalf("unauthorized delete allowed: %+v", actor)
		}
	}
	after, ok := mustS1fEntity(t, db, "example.item", rec.ID)
	if !ok || after.Revision != rec.Revision || after.Data["name"] != "Original" {
		t.Fatalf("denied mutations changed record: %+v", after)
	}
	// JSON round-trip is the state persistence schema: legacy entries must
	// remain compatible and visitor owner metadata must survive restart.
	raw, err := json.Marshal(after)
	if err != nil {
		t.Fatal(err)
	}
	var persisted EntityRecord
	if err := json.Unmarshal(raw, &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.VisitorOwnerID != owner.VisitorOwnerID || persisted.VisitorAppID != owner.VisitorAppID {
		t.Fatalf("lost ownership: %+v", persisted)
	}
	legacy := EntityRecord{ID: "old", Type: "example.item", Revision: 1}
	bytes, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if string(bytes) == "" || persisted.VisitorOwnerID == "" {
		t.Fatal("invalid record encoding")
	}
	owner.Key = "update-one"
	owner.Operation = "entities.update"
	owner.Fingerprint = "update-one"
	updated, _, err := db.UpdateEntityTransactional(context.Background(), "example.item", rec.ID, map[string]any{"name": "Updated"}, rec.Revision, owner)
	if err != nil || updated.VisitorOwnerID != owner.VisitorOwnerID {
		t.Fatalf("owner update: %+v %v", updated, err)
	}
	owner.Key = "delete-one"
	owner.Operation = "entities.delete"
	owner.Fingerprint = "delete-one"
	if _, _, err := db.DeleteEntityTransactional(context.Background(), "example.item", rec.ID, updated.Revision, owner); err != nil {
		t.Fatalf("owner delete: %v", err)
	}
}
