package store

import "context"

import (
	"testing"
	"time"
)

func TestServiceAccountTokenAndPersistentSessionLifecycle(t *testing.T) {
	dir := t.TempDir()
	s, _, err := Open(dir, "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	group, err := s.CreateGroup(context.Background(), "Automation", "", []string{"nelvi.system.read"})
	if err != nil {
		t.Fatal(err)
	}
	service, err := s.CreateServiceAccount(context.Background(), "automation", "Automation", []string{group.ID})
	if err != nil {
		t.Fatal(err)
	}
	if service.Kind != PrincipalService {
		t.Fatalf("unexpected kind %q", service.Kind)
	}
	if _, ok, readErr25 := s.Authenticate(context.Background(), "automation", "anything"); readErr25 != nil || (ok) {
		t.Fatal("service account authenticated with password")
	}

	rawToken, metadata, err := s.CreateAPIToken(context.Background(), service.ID, "deploy", time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	resolved, resolvedToken, ok, readErr33 := s.ResolveAPIToken(context.Background(), rawToken)
	if readErr33 != nil {
		t.Fatal(readErr33)
	}
	if !ok || resolved.ID != service.ID || resolvedToken.ID != metadata.ID {
		t.Fatalf("api token did not resolve: ok=%v principal=%#v token=%#v", ok, resolved, resolvedToken)
	}

	rawSession, session, err := s.CreateSession(context.Background(), service.ID, "test-client/1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if session.ClientName != "test-client/1" {
		t.Fatalf("client name missing: %#v", session)
	}

	reopened, _, err := Open(dir, "ignored", "")
	if err != nil {
		t.Fatal(err)
	}
	principal, restored, ok, readErr50 := reopened.ResolveSession(context.Background(), rawSession)
	if readErr50 != nil {
		t.Fatal(readErr50)
	}
	if !ok || principal.ID != service.ID || restored.ID != session.ID {
		t.Fatalf("persistent session did not survive reopen: ok=%v principal=%#v session=%#v", ok, principal, restored)
	}
	if revoked, err := reopened.RevokeSession(context.Background(), session.ID); err != nil || !revoked {
		t.Fatal("session revoke failed")
	}
	if _, _, ok, readErr57 := reopened.ResolveSession(context.Background(), rawSession); readErr57 != nil || (ok) {
		t.Fatal("revoked session still resolves")
	}
	if revoked, err := reopened.RevokeAPIToken(context.Background(), metadata.ID); err != nil || !revoked {
		t.Fatal("token revoke failed")
	}
	if _, _, ok, readErr63 := reopened.ResolveAPIToken(context.Background(), rawToken); readErr63 != nil || (ok) {
		t.Fatal("revoked token still resolves")
	}
}

func TestServiceAccountDeleteRemovesCredentials(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	service, err := s.CreateServiceAccount(context.Background(), "worker", "Worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	rawToken, token, err := s.CreateAPIToken(context.Background(), service.ID, "worker", time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	rawSession, _, err := s.CreateSession(context.Background(), service.ID, "worker/1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteServiceAccount(context.Background(), service.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, readErr88 := s.ResolveAPIToken(context.Background(), rawToken); readErr88 != nil || (ok) {
		t.Fatal("deleted service account token still resolves")
	}
	if _, _, ok, readErr91 := s.ResolveSession(context.Background(), rawSession); readErr91 != nil || (ok) {
		t.Fatal("deleted service account session still resolves")
	}
	if _, ok, err := s.APITokenByID(context.Background(), token.ID); err != nil || ok {
		t.Fatal("deleted service account token metadata still exists")
	}
}

func TestSessionAndTokenExpirationAreFiltered(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	admin, ok, readErr104 := s.Authenticate(context.Background(), "admin", "AdminPass123!")
	if readErr104 != nil {
		t.Fatal(readErr104)
	}
	if !ok {
		t.Fatal("admin authentication failed")
	}
	rawSession, _, err := s.CreateSession(context.Background(), admin.ID, "test", time.Nanosecond)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Millisecond)
	if _, _, ok, readErr113 := s.ResolveSession(context.Background(), rawSession); readErr113 != nil || (ok) {
		t.Fatal("expired session resolved")
	}
	if sessions, err := s.ListSessions(context.Background(), admin.ID); err != nil || len(sessions) != 0 {
		t.Fatalf("expired sessions returned: %#v", sessions)
	}
}
