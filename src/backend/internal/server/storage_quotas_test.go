package server

import "context"

import (
	"bytes"
	"nelvi/internal/store"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRC12116StorageQuotaPermissionHierarchy(t *testing.T) {
	s, dataStore, root := fileTestServer(t)
	parent, _ := dataStore.CreateOrganization(context.Background(), "Quota branch", "quota-branch")
	child, _ := dataStore.CreateOrganizationUnder(context.Background(), "Quota team", "quota-team", parent.ID)
	sibling, _ := dataStore.CreateOrganization(context.Background(), "Quota sibling", "quota-sibling")
	manager, _ := dataStore.CreateUser(context.Background(), "quota-manager", "Quota Manager", "user", "QuotaManagerPass123!")
	_, _ = dataStore.SetOrganizationAssignment(context.Background(), parent.ID, manager.ID, "admin", nil)
	managerCtx, _ := mustContextualUserRead(t, dataStore, manager.ID, parent.ID)
	member, _ := dataStore.CreateUser(context.Background(), "quota-member", "Quota Member", "user", "QuotaMemberPass123!")
	_, _ = dataStore.SetOrganizationAssignment(context.Background(), parent.ID, member.ID, "member", nil)
	memberCtx, _ := mustContextualUserRead(t, dataStore, member.ID, parent.ID)
	call := func(user store.PublicUser, kind, id string, limit int64) bool {
		return dispatchFileTest(t, s, user, "organizations.storage.set", map[string]any{"kind": kind, "id": id, "limitBytes": limit}).OK
	}
	if !call(root, "organization", parent.ID, 5<<30) {
		t.Fatal("root cannot set parent")
	}
	if !call(managerCtx, "organization", child.ID, 2<<30) {
		t.Fatal("manager cannot set descendant")
	}
	if call(managerCtx, "organization", parent.ID, 3<<30) {
		t.Fatal("manager changed own ceiling")
	}
	if call(managerCtx, "organization", sibling.ID, 3<<30) {
		t.Fatal("manager changed sibling")
	}
	if call(memberCtx, "organization", child.ID, 1<<30) {
		t.Fatal("member changed quota")
	}
	if !call(managerCtx, "user", member.ID, 1<<30) {
		t.Fatal("manager cannot set user limit")
	}
	if call(memberCtx, "user", manager.ID, 1<<30) {
		t.Fatal("member changed user limit")
	}
	if result := dispatchFileTest(t, s, memberCtx, "organizations.storage.list", map[string]any{"organizationId": sibling.ID}); result.OK {
		t.Fatal("cross-tenant quota listing allowed")
	}
}
func TestRC12116RejectsOversizeAtTicketCreationAndReleasesOnFailure(t *testing.T) {
	s, dataStore, user := fileTestServer(t)
	if err := dataStore.SetStorageQuota(context.Background(), "user", user.ID, 5); err != nil {
		t.Fatal(err)
	}
	large := dispatchFileTest(t, s, user, "files.upload.create", map[string]any{"scope": "user", "path": "large.txt", "size": 6})
	if large.OK {
		t.Fatal("oversized ticket admitted")
	}
	small := dispatchFileTest(t, s, user, "files.upload.create", map[string]any{"scope": "user", "path": "small.txt", "size": 5})
	if !small.OK {
		t.Fatalf("small reservation refused: %+v", small.Error)
	}
	token := small.Result.(map[string]any)["transferToken"].(string)
	req := httptest.NewRequest(http.MethodPut, "/_nelvi/files/upload", bytes.NewBufferString("wrong!"))
	req.Header.Set("Authorization", "NelviFile "+token)
	rr := httptest.NewRecorder()
	s.fileDataHandler().ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("wrong size: %d %s", rr.Code, rr.Body.String())
	}
	again := dispatchFileTest(t, s, user, "files.upload.create", map[string]any{"scope": "user", "path": "again.txt", "size": 5})
	if !again.OK {
		t.Fatalf("failed upload retained quota: %+v", again.Error)
	}
}
