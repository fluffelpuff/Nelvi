package store

import (
	"context"
	"testing"
)

func TestOrganizationAppAudienceDefaultRestrictedAndPersisted(t *testing.T) {
	dir := t.TempDir()
	s, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	orgA, _ := s.CreateOrganization(context.Background(), "Branch A audience", "branch-a-audience")
	orgB, _ := s.CreateOrganization(context.Background(), "Branch B audience", "branch-b-audience")
	a, _ := s.CreateUser(context.Background(), "audience-a", "A", "user", "Password123!")
	b, _ := s.CreateUser(context.Background(), "audience-b", "B", "user", "Password123!")
	outsider, _ := s.CreateUser(context.Background(), "audience-outsider", "Outsider", "user", "Password123!")
	if _, err = s.SetOrganizationAssignment(context.Background(), orgA.ID, a.ID, "member", nil); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetOrganizationAssignment(context.Background(), orgA.ID, b.ID, "member", nil); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetOrganizationAssignment(context.Background(), orgB.ID, outsider.ID, "member", nil); err != nil {
		t.Fatal(err)
	}
	group, err := s.CreateOrganizationGroup(context.Background(), orgA.ID, "Editors", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	foreignGroup, err := s.CreateOrganizationGroup(context.Background(), orgB.ID, "Other", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetOrganizationAssignment(context.Background(), orgA.ID, b.ID, "member", []string{group.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.AssignOrganizationBundle(context.Background(), orgA.ID, "inst-notes", "com.nelvi.notes", true); err != nil {
		t.Fatal(err)
	}
	ua, _ := mustContextualUserRead(t, s, a.ID, orgA.ID)
	ub, _ := mustContextualUserRead(t, s, b.ID, orgA.ID)
	if !mustOrganizationAppAllowedForUserRead(t, s, ua, "com.nelvi.notes") || !mustOrganizationAppAllowedForUserRead(t, s, ub, "com.nelvi.notes") {
		t.Fatal("existing assignments should default to all")
	}
	for _, tt := range []struct{ users, groups []string }{{[]string{outsider.ID}, nil}, {nil, []string{foreignGroup.ID}}, {[]string{"missing"}, nil}, {nil, []string{"missing"}}} {
		if _, err = s.SetOrganizationBundleAudience(context.Background(), orgA.ID, "inst-notes", "selected", tt.users, tt.groups); err == nil {
			t.Fatalf("accepted foreign or unknown audience: %#v", tt)
		}
	}
	if _, err = s.SetOrganizationBundleAudience(context.Background(), orgB.ID, "inst-notes", "all", nil, nil); err == nil {
		t.Fatal("accepted unassigned bundle")
	}
	if _, err = s.SetOrganizationBundleAudience(context.Background(), orgA.ID, "inst-notes", "selected", nil, []string{group.ID}); err != nil {
		t.Fatal(err)
	}
	if mustOrganizationAppAllowedForUserRead(t, s, ua, "com.nelvi.notes") || !mustOrganizationAppAllowedForUserRead(t, s, ub, "com.nelvi.notes") {
		t.Fatal("group audience not enforced")
	}
	if _, err = s.SetOrganizationAssignment(context.Background(), orgA.ID, b.ID, "member", nil); err != nil {
		t.Fatal(err)
	}
	if mustOrganizationAppAllowedForUserRead(t, s, ub, "com.nelvi.notes") {
		t.Fatal("stale context retained revoked group")
	}
	if _, err = s.SetOrganizationAssignment(context.Background(), orgA.ID, b.ID, "member", []string{group.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetOrganizationBundleAudience(context.Background(), orgA.ID, "inst-notes", "selected", []string{a.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if !mustOrganizationAppAllowedForUserRead(t, s, ua, "com.nelvi.notes") || mustOrganizationAppAllowedForUserRead(t, s, ub, "com.nelvi.notes") {
		t.Fatal("user audience not enforced")
	}
	reopened, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	if !mustOrganizationAppAllowedForUserRead(t, reopened, ua, "com.nelvi.notes") || mustOrganizationAppAllowedForUserRead(t, reopened, ub, "com.nelvi.notes") {
		t.Fatal("audience not persistent")
	}
	if _, err = reopened.SetOrganizationBundleAudience(context.Background(), orgA.ID, "inst-notes", "all", nil, nil); err != nil {
		t.Fatal(err)
	}
	if !mustOrganizationAppAllowedForUserRead(t, reopened, ub, "com.nelvi.notes") {
		t.Fatal("all audience not restored")
	}
	if _, err = reopened.SetOrganizationBundleAudience(context.Background(), orgA.ID, "inst-notes", "selected", nil, nil); err != nil {
		t.Fatal(err)
	}
	if mustOrganizationAppAllowedForUserRead(t, reopened, ua, "com.nelvi.notes") {
		t.Fatal("empty selected audience must deny")
	}
	if _, err = reopened.AssignOrganizationBundle(context.Background(), orgA.ID, "inst-notes", "com.nelvi.notes", true); err != nil {
		t.Fatal(err)
	}
	if mustOrganizationAppAllowedForUserRead(t, reopened, ua, "com.nelvi.notes") {
		t.Fatal("reactivation must not reset audience")
	}
	if err = reopened.UnassignOrganizationBundle(context.Background(), orgA.ID, "inst-notes"); err != nil {
		t.Fatal(err)
	}
	if mustOrganizationAppAllowedForUserRead(t, reopened, ua, "com.nelvi.notes") {
		t.Fatal("unassignment must deny")
	}
}

func TestOrganizationAppAudienceAncestorContextAndMove(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	parent, _ := s.CreateOrganization(context.Background(), "Parent audience", "parent-audience")
	child, _ := s.CreateOrganizationUnder(context.Background(), "Child audience", "child-audience", parent.ID)
	other, _ := s.CreateOrganization(context.Background(), "Other audience", "other-audience")
	u, _ := s.CreateUser(context.Background(), "parent-user-audience", "Parent User", "user", "Password123!")
	group, _ := s.CreateOrganizationGroup(context.Background(), parent.ID, "Parent Staff", "", nil)
	if _, err = s.SetOrganizationAssignment(context.Background(), parent.ID, u.ID, "member", []string{group.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.AssignOrganizationBundle(context.Background(), child.ID, "inst-child", "notes", true); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetOrganizationBundleAudience(context.Background(), child.ID, "inst-child", "selected", nil, []string{group.ID}); err != nil {
		t.Fatal(err)
	}
	actor, ok := mustContextualUserRead(t, s, u.ID, child.ID)
	if !ok || !mustOrganizationAppAllowedForUserRead(t, s, actor, "notes") {
		t.Fatal("parent group cannot access permitted child")
	}
	if _, err = s.SetOrganizationAssignment(context.Background(), other.ID, u.ID, "member", nil); err != nil {
		t.Fatal(err)
	}
	if _, ok = mustContextualUserRead(t, s, u.ID, child.ID); ok {
		t.Fatal("old child context survived move")
	}
	if mustOrganizationAppAllowedForUserRead(t, s, actor, "notes") {
		t.Fatal("stale session retained old organization access")
	}
	actor, _ = mustContextualUserRead(t, s, u.ID, other.ID)
	if mustOrganizationAppAllowedForUserRead(t, s, actor, "notes") {
		t.Fatal("moved user still has access")
	}
}
