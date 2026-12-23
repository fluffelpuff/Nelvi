package store

import "context"

import (
	"testing"
	"time"
)

func TestCreateUserInOrganizationIsAtomicAndStartsSessionsAtHome(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, err := s.CreateOrganization(context.Background(), "Customer A", "customer-a")
	if err != nil {
		t.Fatal(err)
	}
	user, err := s.CreateUserInOrganization(context.Background(), "direct-user", "Direct User", "user", "DirectPass123!", nil, org.ID, "admin", nil)
	if err != nil {
		t.Fatal(err)
	}
	if user.HomeOrganizationID != org.ID {
		t.Fatalf("created home organization=%q want %q", user.HomeOrganizationID, org.ID)
	}
	assignment, ok := mustOrganizationAssignmentRead(t, s, user.ID)
	if !ok || assignment.OrganizationID != org.ID || assignment.Role != "admin" {
		t.Fatalf("unexpected assignment: %#v ok=%v", assignment, ok)
	}
	count := 0
	for _, item := range s.data.OrganizationAssignments {
		if item.UserID == user.ID {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("created user has %d assignments, want exactly 1", count)
	}
	_, session, err := s.CreateSession(context.Background(), user.ID, "test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if session.OrganizationID != org.ID {
		t.Fatalf("session organization=%q want %q", session.OrganizationID, org.ID)
	}
}

func TestCreateUserInOrganizationFailureDoesNotLeaveRootIdentity(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, err := s.CreateOrganization(context.Background(), "Disabled", "disabled")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateOrganization(context.Background(), org.ID, org.Name, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateUserInOrganization(context.Background(), "must-not-exist", "Must Not Exist", "user", "DirectPass123!", nil, org.ID, "member", nil); err == nil {
		t.Fatal("expected creation in disabled organization to fail")
	}
	if _, ok, readErr61 := s.UserByUsername(context.Background(), "must-not-exist"); readErr61 != nil || (ok) {
		t.Fatal("failed organization-targeted creation left an identity behind")
	}
}

func TestCreateServiceAccountInOrganizationStartsInSelectedHome(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, err := s.CreateOrganization(context.Background(), "Automation", "automation-home")
	if err != nil {
		t.Fatal(err)
	}
	service, err := s.CreateServiceAccountInOrganization(context.Background(), "automation-direct", "Automation Direct", nil, org.ID, "member", nil)
	if err != nil {
		t.Fatal(err)
	}
	if service.Kind != PrincipalService || service.HomeOrganizationID != org.ID {
		t.Fatalf("unexpected service identity: %#v", service)
	}
	assignment, ok := mustOrganizationAssignmentRead(t, s, service.ID)
	if !ok || assignment.OrganizationID != org.ID {
		t.Fatalf("unexpected service assignment: %#v ok=%v", assignment, ok)
	}
	_, session, err := s.CreateSession(context.Background(), service.ID, "service-test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if session.OrganizationID != org.ID {
		t.Fatalf("service session organization=%q want %q", session.OrganizationID, org.ID)
	}
}
