package store

import (
	"context"
	"testing"
	"time"
)

func TestUserHasSingleOrganizationAssignmentAndCanSelectDescendants(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	user, err := s.CreateUser(context.Background(), "alice", "Alice", "user", "AlicePass123!")
	if err != nil {
		t.Fatal(err)
	}
	research, err := s.CreateOrganizationUnder(context.Background(), "Research", "research", DefaultOrganizationID)
	if err != nil {
		t.Fatal(err)
	}
	team, err := s.CreateOrganizationUnder(context.Background(), "Research Team", "research-team", research.ID)
	if err != nil {
		t.Fatal(err)
	}
	sibling, err := s.CreateOrganizationUnder(context.Background(), "Sales", "sales", DefaultOrganizationID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetOrganizationAssignment(context.Background(), research.ID, user.ID, "admin", nil); err != nil {
		t.Fatal(err)
	}

	assignment, ok := mustOrganizationAssignmentRead(t, s, user.ID)
	if !ok || assignment.OrganizationID != research.ID {
		t.Fatalf("unexpected assignment: %#v ok=%v", assignment, ok)
	}
	organizations := mustListUserOrganizationsRead(t, s, user.ID)
	if len(organizations) != 2 || organizations[0].ID != research.ID || organizations[1].ID != team.ID {
		t.Fatalf("expected assigned organization + descendant only, got %#v", organizations)
	}

	raw, session, err := s.CreateSession(context.Background(), user.ID, "test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if session.OrganizationID != research.ID {
		t.Fatalf("session should start in home organization, got %q", session.OrganizationID)
	}
	selected, err := s.SetSessionOrganization(context.Background(), session.ID, user.ID, team.ID)
	if err != nil {
		t.Fatal(err)
	}
	if selected.OrganizationID != team.ID {
		t.Fatalf("selected organization=%q", selected.OrganizationID)
	}
	if _, err := s.SetSessionOrganization(context.Background(), session.ID, user.ID, sibling.ID); err == nil {
		t.Fatal("sibling organization must not be selectable")
	}
	if _, err := s.SetSessionOrganization(context.Background(), session.ID, user.ID, DefaultOrganizationID); err == nil {
		t.Fatal("parent organization must not be selectable")
	}
	contextual, resolved, ok, readErr63 := s.ResolveSession(context.Background(), raw)
	if readErr63 != nil {
		t.Fatal(readErr63)
	}
	if !ok || resolved.OrganizationID != team.ID {
		// Failed parent/sibling selections must not mutate the last valid descendant selection.
		t.Fatalf("resolved session invalid: ok=%v user=%#v session=%#v", ok, contextual, resolved)
	}
	var readErr68 error
	contextual, _, ok, readErr68 = s.ResolveSession(context.Background(), raw)
	if readErr68 != nil {
		t.Fatal(readErr68)
	}
	if !ok || contextual.HomeOrganizationID != research.ID || contextual.OrganizationID != team.ID || contextual.OrganizationRole != "admin" {
		t.Fatalf("descendant context invalid: ok=%v user=%#v", ok, contextual)
	}
}

func TestReassignUserMovesSingleAssignmentAndRehomesSessions(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	user, err := s.CreateUser(context.Background(), "bob", "Bob", "user", "BobPass12345!")
	if err != nil {
		t.Fatal(err)
	}
	orgA, err := s.CreateOrganization(context.Background(), "Org A", "org-a")
	if err != nil {
		t.Fatal(err)
	}
	orgB, err := s.CreateOrganization(context.Background(), "Org B", "org-b")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetOrganizationAssignment(context.Background(), orgA.ID, user.ID, "member", nil); err != nil {
		t.Fatal(err)
	}
	_, session, err := s.CreateSession(context.Background(), user.ID, "test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if session.OrganizationID != orgA.ID {
		t.Fatalf("session org=%q", session.OrganizationID)
	}

	if _, err := s.SetOrganizationAssignment(context.Background(), orgB.ID, user.ID, "member", nil); err != nil {
		t.Fatal(err)
	}
	if assignment, ok := mustOrganizationAssignmentRead(t, s, user.ID); !ok || assignment.OrganizationID != orgB.ID {
		t.Fatalf("canonical assignment=%#v ok=%v, want %s", assignment, ok, orgB.ID)
	}
	moved, ok, readErr := s.SessionByID(context.Background(), session.ID)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !ok || moved.OrganizationID != orgB.ID {
		t.Fatalf("session was not rehomed: %#v ok=%v", moved, ok)
	}
}

func TestOrganizationAdminAccessesDescendantsNotParentOrSibling(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	user, err := s.CreateUser(context.Background(), "carol", "Carol", "user", "CarolPass123!")
	if err != nil {
		t.Fatal(err)
	}
	orgA, _ := s.CreateOrganization(context.Background(), "Org A", "org-a")
	child, _ := s.CreateOrganizationUnder(context.Background(), "Org A Child", "org-a-child", orgA.ID)
	orgB, _ := s.CreateOrganization(context.Background(), "Org B", "org-b")
	if _, err := s.SetOrganizationAssignment(context.Background(), orgA.ID, user.ID, "admin", nil); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{orgA.ID, child.ID} {
		if _, ok := mustCanAccessOrganizationRead(t, s, user.ID, id); !ok {
			t.Fatalf("expected access to %s", id)
		}
	}
	for _, id := range []string{DefaultOrganizationID, orgB.ID} {
		if _, ok := mustCanAccessOrganizationRead(t, s, user.ID, id); ok {
			t.Fatalf("unexpected access to %s", id)
		}
	}
}

func TestDisabledOrganizationInvalidatesSelectedSession(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	user, err := s.CreateUser(context.Background(), "dave", "Dave", "user", "DavePass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, err := s.CreateOrganization(context.Background(), "Temporary", "temporary")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetOrganizationAssignment(context.Background(), org.ID, user.ID, "member", nil); err != nil {
		t.Fatal(err)
	}
	raw, _, err := s.CreateSession(context.Background(), user.ID, "test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok, readErr161 := s.ResolveSession(context.Background(), raw); readErr161 != nil || (!ok) {
		t.Fatal("session did not resolve before disabling organization")
	}
	if _, err := s.UpdateOrganization(context.Background(), org.ID, org.Name, false); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, readErr167 := s.ResolveSession(context.Background(), raw); readErr167 != nil || (ok) {
		t.Fatal("session in disabled home organization still resolves")
	}
}

func TestLegacyMultiMembershipMigrationKeepsOneAssignment(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	user, err := s.CreateUser(context.Background(), "erin", "Erin", "user", "ErinPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, _ := s.CreateOrganization(context.Background(), "Legacy", "legacy")
	if err := s.mu.AcquireWrite(context.Background()); err != nil {
		panic(err)
	}
	timestamp := now()
	s.data.OrganizationAssignments = append(s.data.OrganizationAssignments, OrganizationAssignment{OrganizationID: org.ID, UserID: user.ID, Role: "member", Enabled: true, CreatedAt: timestamp, UpdatedAt: timestamp})
	changed, report := s.ensureSingleOrganizationAssignmentsLocked()
	s.mu.Unlock()
	if !changed || report.DuplicateAssignmentsCollapsed != 1 {
		t.Fatalf("legacy duplicate assignment migration changed=%v report=%#v", changed, report)
	}
	count := 0
	for _, m := range s.data.OrganizationAssignments {
		if m.UserID == user.ID {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected one assignment after migration, got %d", count)
	}
	m, ok := mustOrganizationAssignmentRead(t, s, user.ID)
	if !ok || m.OrganizationID != org.ID {
		t.Fatalf("expected non-default legacy assignment to win, got %#v", m)
	}
}

func TestMoveOrganizationRejectsCyclesAndRehomesAncestorSessions(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	admin, _, readErr222 := s.UserByUsername(context.Background(), "admin")
	if readErr222 != nil {
		t.Fatal(readErr222)
	}
	orgA, _ := s.CreateOrganization(context.Background(), "Org A Move", "org-a-move")
	child, _ := s.CreateOrganizationUnder(context.Background(), "Org A Child Move", "org-a-child-move", orgA.ID)
	grandchild, _ := s.CreateOrganizationUnder(context.Background(), "Org A Grandchild Move", "org-a-grandchild-move", child.ID)
	orgB, _ := s.CreateOrganization(context.Background(), "Org B Move", "org-b-move")
	manager, err := s.CreateUser(context.Background(), "move-manager", "Move Manager", "user", "MoveManager123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetOrganizationAssignment(context.Background(), orgA.ID, manager.ID, "admin", nil); err != nil {
		t.Fatal(err)
	}
	_, managerSession, err := s.CreateSession(context.Background(), manager.ID, "move-test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetSessionOrganization(context.Background(), managerSession.ID, manager.ID, child.ID); err != nil {
		t.Fatal(err)
	}
	moved, err := s.MoveOrganization(context.Background(), child.ID, orgB.ID)
	if err != nil {
		t.Fatal(err)
	}
	if moved.ParentOrganizationID != orgB.ID {
		t.Fatalf("parent=%q want %q", moved.ParentOrganizationID, orgB.ID)
	}
	if !mustOrganizationInSubtreeRead(t, s, grandchild.ID, child.ID) {
		t.Fatal("grandchild must move with subtree")
	}
	rehomed, ok, readErr := s.SessionByID(context.Background(), managerSession.ID)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !ok || rehomed.OrganizationID != orgA.ID {
		t.Fatalf("manager session not rehomed: %#v", rehomed)
	}
	if _, err := s.MoveOrganization(context.Background(), orgB.ID, grandchild.ID); err == nil {
		t.Fatal("cycle move unexpectedly succeeded")
	}
	if _, err := s.MoveOrganization(context.Background(), DefaultOrganizationID, orgB.ID); err == nil {
		t.Fatal("root move unexpectedly succeeded")
	}
	_ = admin
}

func TestOrganizationArchiveRestoreAndDeleteRules(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := s.CreateOrganization(context.Background(), "Archive Leaf", "archive-leaf")
	archived, err := s.ArchiveOrganization(context.Background(), leaf.ID)
	if err != nil {
		t.Fatal(err)
	}
	if archived.Enabled || archived.ArchivedAt == "" {
		t.Fatalf("unexpected archived state: %#v", archived)
	}
	if err := s.DeleteOrganization(context.Background(), leaf.ID); err != nil {
		t.Fatalf("empty archived leaf should delete: %v", err)
	}
	if _, ok := mustOrganizationByIDRead(t, s, leaf.ID); ok {
		t.Fatal("deleted organization still exists")
	}

	parent, _ := s.CreateOrganization(context.Background(), "Archive Parent", "archive-parent")
	child, _ := s.CreateOrganizationUnder(context.Background(), "Archive Child", "archive-child", parent.ID)
	if _, err := s.ArchiveOrganization(context.Background(), parent.ID); err == nil {
		t.Fatal("parent with child archived unexpectedly")
	}
	user, err := s.CreateUser(context.Background(), "archive-user", "Archive User", "user", "ArchiveUser123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetOrganizationAssignment(context.Background(), child.ID, user.ID, "member", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ArchiveOrganization(context.Background(), child.ID); err == nil {
		t.Fatal("organization with direct user archived unexpectedly")
	}
	if _, err := s.SetOrganizationAssignment(context.Background(), DefaultOrganizationID, user.ID, "member", nil); err != nil {
		t.Fatal(err)
	}
	archivedChild, err := s.ArchiveOrganization(context.Background(), child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RestoreOrganization(context.Background(), archivedChild.ID); err != nil {
		t.Fatal(err)
	}
	if restored, _ := mustOrganizationByIDRead(t, s, child.ID); !restored.Enabled || restored.ArchivedAt != "" {
		t.Fatalf("restore failed: %#v", restored)
	}
}
