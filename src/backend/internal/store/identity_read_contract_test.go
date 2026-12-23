package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A read failure must never masquerade as an absent account or a revoked
// credential, and each reader must recover even when the revision is unchanged.
func TestIdentityReadContractsRecoverAfterAuthorityLoss(t *testing.T) {
	ctx := context.Background()
	backend := &coordinatedMemoryBackend{}
	s, _, err := OpenWithBackend(backend, "", "admin", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	admin, ok, err := s.Authenticate(ctx, "admin", "0123456789abcdef")
	if err != nil || !ok {
		t.Fatalf("admin: %v", err)
	}
	rawSession, session, err := s.CreateSession(context.Background(), admin.ID, "read-contract-test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	rawToken, token, err := s.CreateAPIToken(context.Background(), admin.ID, "read-contract", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CreateServiceAccount(context.Background(), "read-contract-service", "Read Contract Service", nil)
	if err != nil {
		t.Fatal(err)
	}
	visitor, _, err := s.RegisterComposeVisitor(context.Background(), DefaultOrganizationID, "com.example.read-contract", "visitor", "Visitor", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveOAuthRecord(context.Background(), OAuthStateRecord{Key: "oauth:test:identity", Envelope: []byte(`{"test":true}`)}); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		read func(context.Context) (bool, error)
	}{
		{"user id", func(ctx context.Context) (bool, error) {
			v, ok, e := s.UserByID(ctx, admin.ID)
			return ok && v.ID == admin.ID, e
		}},
		{"user list", func(ctx context.Context) (bool, error) { v, e := s.ListUsers(ctx); return len(v) > 0, e }},
		{"principal list", func(ctx context.Context) (bool, error) { v, e := s.ListPrincipals(ctx); return len(v) >= 2, e }},
		{"group list", func(ctx context.Context) (bool, error) { v, e := s.ListGroups(ctx); return len(v) >= 2, e }},
		{"OAuth record", func(ctx context.Context) (bool, error) {
			v, ok, e := s.OAuthRecord(ctx, "oauth:test:identity")
			return ok && v.Key == "oauth:test:identity", e
		}},
		{"OAuth records", func(ctx context.Context) (bool, error) {
			v, e := s.OAuthRecords(ctx, "oauth:test:")
			return len(v) == 1, e
		}},
		{"setup", func(ctx context.Context) (bool, error) { v, e := s.SetupRequired(ctx); return !v, e }},
		{"password", func(ctx context.Context) (bool, error) {
			v, ok, e := s.Authenticate(ctx, "admin", "0123456789abcdef")
			return ok && v.ID == admin.ID, e
		}},
		{"username", func(ctx context.Context) (bool, error) {
			v, ok, e := s.UserByUsername(ctx, "admin")
			return ok && v.ID == admin.ID, e
		}},
		{"session", func(ctx context.Context) (bool, error) {
			_, v, ok, e := s.ResolveSession(ctx, rawSession)
			return ok && v.ID == session.ID, e
		}},
		{"session ID", func(ctx context.Context) (bool, error) {
			v, ok, e := s.SessionByID(ctx, session.ID)
			return ok && v.ID == session.ID, e
		}},
		{"session list", func(ctx context.Context) (bool, error) {
			v, e := s.ListSessions(ctx, admin.ID)
			return len(v) == 1 && v[0].ID == session.ID, e
		}},
		{"API token", func(ctx context.Context) (bool, error) {
			_, v, ok, e := s.ResolveAPIToken(ctx, rawToken)
			return ok && v.ID == token.ID, e
		}},
		{"API token ID", func(ctx context.Context) (bool, error) {
			v, ok, e := s.APITokenByID(ctx, token.ID)
			return ok && v.ID == token.ID, e
		}},
		{"API token list", func(ctx context.Context) (bool, error) {
			v, e := s.ListAPITokens(ctx, admin.ID)
			return len(v) == 1 && v[0].ID == token.ID, e
		}},
		{"service accounts", func(ctx context.Context) (bool, error) { v, e := s.ListServiceAccounts(ctx); return len(v) == 1, e }},
		{"permissions", func(ctx context.Context) (bool, error) {
			v, e := s.EffectivePermissions(ctx, admin.ID)
			return len(v) == 1 && v[0] == "*", e
		}},
		{"visitor password", func(ctx context.Context) (bool, error) {
			v, ok, e := s.AuthenticateComposeVisitor(ctx, DefaultOrganizationID, "com.example.read-contract", "visitor", "0123456789abcdef")
			return ok && v.ID == visitor.ID, e
		}},
		{"visitor ID", func(ctx context.Context) (bool, error) {
			v, ok, e := s.ComposeVisitorByID(ctx, visitor.ID, DefaultOrganizationID, "com.example.read-contract")
			return ok && v.ID == visitor.ID, e
		}},
	}
	revision := backend.rev
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if valid, err := tc.read(ctx); err != nil || !valid {
				t.Fatalf("initial read: valid=%v err=%v", valid, err)
			}
			backend.failRead = true
			_, err := tc.read(ctx)
			backend.failRead = false
			if err == nil {
				t.Fatal("database failure swallowed")
			}
			if valid, err := tc.read(ctx); err != nil || !valid {
				t.Fatalf("recovery read: valid=%v err=%v", valid, err)
			}
			if backend.rev != revision {
				t.Fatal("read mutated the durable state")
			}
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			if _, err := tc.read(cancelled); !errors.Is(err, context.Canceled) {
				t.Fatalf("cancelled read: %v", err)
			}
		})
	}
	if _, ok, err := s.Authenticate(ctx, "admin", "incorrect"); ok || err != nil {
		t.Fatalf("invalid credential conflated with outage: ok=%v err=%v", ok, err)
	}
	if _, ok, err := s.UserByUsername(ctx, "does-not-exist"); ok || err != nil {
		t.Fatalf("absent user conflated with outage: ok=%v err=%v", ok, err)
	}
}
