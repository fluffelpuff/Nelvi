package store

import (
	"context"
	"errors"
	"testing"
)

func TestComposeAuthorityValidation(t *testing.T) {
	good := map[string]string{
		" ExAMPle.COM:443 ": "example.com", "example.com:8443": "example.com:8443", "localhost:4300": "localhost:4300", "127.0.0.1:4300": "127.0.0.1:4300", "[::1]:4300": "[::1]:4300", "[::1]": "[::1]", "example.com.": "example.com",
	}
	for raw, want := range good {
		got, err := CanonicalComposeHost(raw)
		if err != nil || got != want {
			t.Errorf("%q = %q, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"", "https://example.com", "evil@foo.com", "a/b", "example.com:0", "example.com:99999", "example.com:abc", "*.example.com", "a..com", "-x.com", "bad_domain.com", "foo.local", "[::]:4300", "192.168.0.1:0", "other.example.com#fragment", "example.com:4300\r\nX-Foo"} {
		if _, err := CanonicalComposeHost(raw); !errors.Is(err, ErrComposeInvalid) {
			t.Errorf("accepted bad authority: %q (%v)", raw, err)
		}
	}
}
func TestComposeVerifiedDNSAndClusterRouting(t *testing.T) {
	backend := &coordinatedMemoryBackend{}
	a, _, err := OpenWithBackend(backend, "", "admin", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := OpenWithBackend(backend, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	org, _ := a.CreateOrganization(context.Background(), "First", "first")
	other, _ := a.CreateOrganization(context.Background(), "Second", "second")
	site, _ := a.CreateComposeSite(context.Background(), org.ID, "Home", "home")
	foreign, _ := b.CreateComposeSite(context.Background(), other.ID, "Foreign", "foreign")
	d, err := a.BindComposeDomain(context.Background(), org.ID, site.ID, "My.Example.com:8443")
	if err != nil {
		t.Fatal(err)
	}
	if d.Status != "pending" || d.VerificationToken == "" {
		t.Fatalf("unverified domain activated: %+v", d)
	}
	if _, ok := mustS1fResolveComposeHost(t, b, "my.example.com:8443"); ok {
		t.Fatal("unverified domain resolved on node B")
	}
	if _, err = b.BindComposeDomain(context.Background(), other.ID, foreign.ID, "my.example.com:8443"); !errors.Is(err, ErrComposeConflict) {
		t.Fatalf("global host collision: %v", err)
	}
	wrongOrg := d.ID
	if _, err = b.VerifyComposeDomain(context.Background(), other.ID, foreign.ID, wrongOrg, func(context.Context, string) ([]string, error) { return []string{d.VerificationToken}, nil }); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("foreign verification: %v", err)
	}
	if _, err = a.VerifyComposeDomain(context.Background(), org.ID, site.ID, d.ID, func(_ context.Context, name string) ([]string, error) {
		if name != "_nelvi-compose.my.example.com" {
			t.Error(name)
		}
		return []string{"not-the-token"}, nil
	}); !errors.Is(err, ErrComposeInvalid) {
		t.Fatalf("invalid proof accepted: %v", err)
	}
	verified, err := a.VerifyComposeDomain(context.Background(), org.ID, site.ID, d.ID, func(_ context.Context, name string) ([]string, error) { return []string{d.VerificationToken}, nil })
	if err != nil || verified.Status != "verified" {
		t.Fatalf("valid proof: %+v %v", verified, err)
	}
	if verified.VerificationToken != "" {
		t.Fatal("token still exposed after verification")
	}
	if resolved, ok := mustS1fResolveComposeHost(t, b, "MY.EXAMPLE.COM:8443"); !ok || resolved.ID != site.ID {
		t.Fatalf("other node cannot resolve site: %+v %v", resolved, ok)
	}
	local, err := b.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4300")
	if err != nil || local.Status != "verified" {
		t.Fatalf("local development host: %+v %v", local, err)
	}
	ip, err := b.BindComposeDomain(context.Background(), org.ID, site.ID, "192.168.1.45:4300")
	if err != nil || ip.Status != "pending" {
		t.Fatalf("LAN IP should require explicit ownership: %+v %v", ip, err)
	}
	if _, ok := mustS1fResolveComposeHost(t, a, "192.168.1.45:4300"); ok {
		t.Fatal("unverified LAN IP routed")
	}
	if err = b.RemoveComposeDomain(context.Background(), other.ID, foreign.ID, d.ID); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("cross tenant removal: %v", err)
	}
	if err = b.RemoveComposeDomain(context.Background(), org.ID, site.ID, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := mustS1fResolveComposeHost(t, a, "my.example.com:8443"); ok {
		t.Fatal("removed binding still routes")
	}
	if _, err = b.BindComposeDomain(context.Background(), other.ID, foreign.ID, "my.example.com:8443"); err != nil {
		t.Fatalf("host not reusable: %v", err)
	}
	updated, err := a.UpdateComposeSite(context.Background(), org.ID, site.ID, "", site.Revision, true)
	if err != nil || updated.Status != "archived" {
		t.Fatalf("archive: %v", err)
	}
	if _, ok := mustS1fResolveComposeHost(t, b, "localhost:4300"); ok {
		t.Fatal("archived site still routes")
	}
	if len(mustS1fListComposeDomains(t, b, org.ID, site.ID)) != 0 {
		t.Fatal("archived site retained public domains")
	}
}

func TestComposeDomainsRequireCentralRegistrationAndAudienceGrant(t *testing.T) {
	backend := &coordinatedMemoryBackend{}
	s, _, err := OpenWithBackend(backend, "", "admin", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	org, err := s.CreateOrganization(context.Background(), "Compose Org", "compose-org")
	if err != nil {
		t.Fatal(err)
	}
	otherOrg, err := s.CreateOrganization(context.Background(), "Other Org", "other-org")
	if err != nil {
		t.Fatal(err)
	}
	group, err := s.CreateOrganizationGroup(context.Background(), org.ID, "Compose Authors", "Can assign approved Compose domains", nil)
	if err != nil {
		t.Fatal(err)
	}
	member, err := s.CreateUserInOrganization(context.Background(), "compose-member", "Compose Member", "user", "ComposePass123!", nil, org.ID, "member", []string{group.ID})
	if err != nil {
		t.Fatal(err)
	}
	outsider, err := s.CreateUserInOrganization(context.Background(), "compose-outsider", "Compose Outsider", "user", "ComposePass123!", nil, org.ID, "member", nil)
	if err != nil {
		t.Fatal(err)
	}
	domain, err := s.SaveWorkspaceDomain(context.Background(), WorkspaceDomain{
		Hostname:               "compose.example.com",
		OwnerOrganizationID:    org.ID,
		Purpose:                "compose",
		AccessMode:             "selected",
		AllowedOrganizationIDs: []string{org.ID},
		ComposeAudienceMode:    "selected",
		AllowedGroupIDs:        []string{group.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	verified, err := s.VerifyWorkspaceDomain(context.Background(), domain.ID, func(_ context.Context, name string) ([]string, error) {
		if name != "_nelvi-compose.compose.example.com" {
			t.Fatalf("unexpected Compose DNS challenge name %q", name)
		}
		return []string{domain.VerificationToken}, nil
	})
	if err != nil || verified.Status != "verified" {
		t.Fatalf("central Compose domain verification: %+v %v", verified, err)
	}
	if got, err := s.ListComposeAvailableDomains(context.Background(), member.ID, org.ID); err != nil || len(got) != 1 || got[0].ID != domain.ID {
		t.Fatalf("granted group member did not receive the domain: %+v", got)
	}
	if allowed, err := s.ManagedDomainAvailableToOrganization(context.Background(), domain.ID, org.ID); err != nil || !allowed {
		t.Fatal("Admin Center could not see a domain shared with the organization")
	}
	if got, err := s.ListComposeAvailableDomains(context.Background(), outsider.ID, org.ID); err != nil || len(got) != 0 {
		t.Fatalf("domain leaked to an ungranted user: %+v", got)
	}
	if got, err := s.ListComposeAvailableDomains(context.Background(), member.ID, otherOrg.ID); err != nil || len(got) != 0 {
		t.Fatalf("domain leaked to an ungranted organization: %+v", got)
	}
	site, err := s.CreateComposeSite(context.Background(), org.ID, "Home", "home")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.BindRegisteredComposeDomain(context.Background(), outsider.ID, org.ID, site.ID, domain.ID); !errors.Is(err, ErrComposeNotFound) {
		t.Fatalf("ungranted user bound domain: %v", err)
	}
	binding, err := s.BindRegisteredComposeDomain(context.Background(), member.ID, org.ID, site.ID, domain.ID)
	if err != nil || binding.Status != "verified" || binding.RegisteredDomainID != domain.ID {
		t.Fatalf("registered domain bind: %+v %v", binding, err)
	}
	if resolved, ok := mustS1fResolveComposeHost(t, s, "compose.example.com"); !ok || resolved.ID != site.ID {
		t.Fatalf("registered domain did not route to the site: %+v %v", resolved, ok)
	}
	if err := s.DeleteWorkspaceDomain(context.Background(), domain.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := mustS1fResolveComposeHost(t, s, "compose.example.com"); ok {
		t.Fatal("deleted central domain continued to route publicly")
	}
}

func TestLegacyComposeDomainsMoveIntoCentralRegistry(t *testing.T) {
	backend := &coordinatedMemoryBackend{}
	s, _, err := OpenWithBackend(backend, "", "admin", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	org, err := s.CreateOrganization(context.Background(), "Legacy Compose", "legacy-compose")
	if err != nil {
		t.Fatal(err)
	}
	site, err := s.CreateComposeSite(context.Background(), org.ID, "Legacy site", "legacy-site")
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := s.BindComposeDomain(context.Background(), org.ID, site.ID, "legacy-compose.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if legacy.Status != "pending" || legacy.RegisteredDomainID != "" {
		t.Fatalf("unexpected pre-migration fixture: %+v", legacy)
	}

	// Reopening an existing store runs the actual startup migration and persists
	// the shared registry record before any later coordinated write refreshes it.
	reopened, _, err := OpenWithBackend(backend, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	bindings := mustS1fListComposeDomains(t, reopened, org.ID, site.ID)
	if len(bindings) != 1 || bindings[0].RegisteredDomainID == "" {
		t.Fatalf("legacy binding was not connected to the registry: %+v", bindings)
	}
	registered, ok, err := reopened.WorkspaceDomainByID(context.Background(), bindings[0].RegisteredDomainID)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || registered.Purpose != "compose" || registered.Hostname != legacy.Hostname || registered.Status != "pending" {
		t.Fatalf("legacy registry entry missing: %+v %v", registered, ok)
	}
	if _, err := reopened.VerifyWorkspaceDomain(context.Background(), registered.ID, func(_ context.Context, name string) ([]string, error) {
		if name != "_nelvi-compose.legacy-compose.example.com" {
			t.Fatalf("unexpected migrated DNS challenge name %q", name)
		}
		return []string{registered.VerificationToken}, nil
	}); err != nil {
		t.Fatal(err)
	}
	bindings = mustS1fListComposeDomains(t, reopened, org.ID, site.ID)
	if len(bindings) != 1 || bindings[0].Status != "verified" {
		t.Fatalf("central verification did not activate the legacy binding: %+v", bindings)
	}
	if resolved, ok := mustS1fResolveComposeHost(t, reopened, legacy.Hostname); !ok || resolved.ID != site.ID {
		t.Fatalf("migration broke existing public routing: %+v %v", resolved, ok)
	}
}
