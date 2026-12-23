package store

import "context"

import (
	"path/filepath"
	"testing"
)

func TestComposeVisitorAccountsPersistSeparateFromWorkspaceIAM(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	db, _, err := Open(dir, "admin", "AdministratorPassword123!")
	if err != nil {
		t.Fatal(err)
	}
	// The organization is provisioned by the initial store setup.
	org := DefaultOrganizationID
	user, code, err := db.RegisterComposeVisitor(context.Background(), org, "com.example.portal", "customer", "Customer", "PasswordForCustomer123!")
	if err != nil {
		t.Fatal(err)
	}
	if user.Kind != PrincipalComposeVisitor || user.Role != "user" || len(user.GroupIDs) != 0 {
		t.Fatalf("unexpected visitor privileges %+v", user)
	}
	if _, ok, readErr23 := db.Authenticate(context.Background(), "customer", "PasswordForCustomer123!"); readErr23 != nil || (ok) {
		t.Fatal("Workspace login accepted visitor")
	}
	if _, ok, readErr28 := db.UserByUsername(context.Background(), "customer"); readErr28 != nil || (ok) {
		t.Fatal("visitor in Workspace user directory")
	}
	if _, ok, readErr29 := db.AuthenticateComposeVisitor(context.Background(), org, "com.example.other", "customer", "PasswordForCustomer123!"); readErr29 != nil || (ok) {
		t.Fatal("cross-app authentication")
	}
	if _, _, err = db.RegisterComposeVisitor(context.Background(), org, "com.example.portal", "customer", "Other", "PasswordForCustomer123!"); err == nil {
		t.Fatal("duplicate registration")
	}
	if _, _, err = db.RegisterComposeVisitor(context.Background(), org, "com.example.portal", "another", "Other", "short"); err == nil {
		t.Fatal("weak password")
	}
	reopened, _, err := Open(dir, "admin", "AdministratorPassword123!")
	if err != nil {
		t.Fatal(err)
	}
	again, ok, readErr42 := reopened.AuthenticateComposeVisitor(context.Background(), org, "com.example.portal", "customer", "PasswordForCustomer123!")
	if readErr42 != nil {
		t.Fatal(readErr42)
	}
	if !ok || again.ID != user.ID {
		t.Fatalf("account not persisted: %+v", again)
	}
	rotated, _, err := reopened.ResetComposeVisitorPassword(context.Background(), org, "com.example.portal", "customer", code, "NewCustomerPassword123!")
	if err != nil || rotated == code || len(rotated) != 64 {
		t.Fatalf("recovery rotation failed: %v", err)
	}
	if _, _, err = reopened.ResetComposeVisitorPassword(context.Background(), org, "com.example.portal", "customer", code, "SomeOtherPassword123!"); err == nil {
		t.Fatal("old code reused")
	}
	if _, ok, readErr53 := reopened.AuthenticateComposeVisitor(context.Background(), org, "com.example.portal", "customer", "PasswordForCustomer123!"); readErr53 != nil || (ok) {
		t.Fatal("old password valid")
	}
	if _, ok, readErr56 := reopened.AuthenticateComposeVisitor(context.Background(), org, "com.example.portal", "customer", "NewCustomerPassword123!"); readErr56 != nil || (!ok) {
		t.Fatal("reset password invalid")
	}
}
