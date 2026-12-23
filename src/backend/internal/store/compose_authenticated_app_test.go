package store

import "context"

import (
	"encoding/json"
	"testing"
)

func TestResolvePublishedComposeAppUsesSnapshotAndRealCoordinates(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org, err := s.CreateOrganization(context.Background(), "Booking", "booking")
	if err != nil {
		t.Fatal(err)
	}
	site, err := s.CreateComposeSite(context.Background(), org.ID, "Site", "site")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateComposePage(context.Background(), org.ID, site.ID, "/", "Home", json.RawMessage(`{"version":3,"nodes":[{"type":"section","template":"section.default","children":[{"type":"app","template":"app.inline","appId":"com.example.booking","display":"inline"}]}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateComposePage(context.Background(), org.ID, site.ID, "/booking", "Booking", json.RawMessage(`{"version":3,"nodes":[{"type":"app","template":"app.page","appId":"com.example.booking","display":"page"}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err = s.BindComposeDomain(context.Background(), org.ID, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := mustS1fResolvePublishedComposeApp(t, s, "localhost:4300", "/", "0/children/0"); ok {
		t.Fatal("draft mount allowed")
	}
	if _, err = s.BuildComposePublication(context.Background(), org.ID, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ path, slot string }{{"/", "0/children/0"}, {"/booking", "0"}} {
		id, owner, ok := mustS1fResolvePublishedComposeApp(t, s, "localhost:4300", tc.path, tc.slot)
		if !ok || id != "com.example.booking" || owner != org.ID {
			t.Fatalf("slot %+v: id=%q owner=%q ok=%v", tc, id, owner, ok)
		}
	}
	for _, tc := range []struct{ host, path, slot string }{{"attacker.example", "/", "0/children/0"}, {"localhost:4300", "/", "0/children/1"}, {"localhost:4300", "/", "0"}, {"localhost:4300", "/", "../0"}, {"localhost:4300", "/missing", "0"}, {"localhost:4300", "/", "00/children/0"}} {
		if _, _, ok := mustS1fResolvePublishedComposeApp(t, s, tc.host, tc.path, tc.slot); ok {
			t.Fatalf("forged mount accepted: %+v", tc)
		}
	}
	if err = s.UnpublishComposeSite(context.Background(), org.ID, site.ID, 1); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := mustS1fResolvePublishedComposeApp(t, s, "localhost:4300", "/", "0/children/0"); ok {
		t.Fatal("unpublished mount resolved")
	}
}

func TestPublishedGuestApprovalIsImmutableAndRedacted(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	org := DefaultOrganizationID
	site, err := s.CreateComposeSite(context.Background(), org, "Guest Test", "guest-test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateComposePage(context.Background(), org, site.ID, "/", "Home", json.RawMessage(`{"version":3,"nodes":[{"type":"app","template":"app.page","appId":"com.example.notes","display":"page","guestAllowed":true}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err = s.BindComposeDomain(context.Background(), org, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, ok := mustS1fResolvePublishedComposeAppPolicy(t, s, "localhost:4300", "/", "0"); ok {
		t.Fatal("draft app admitted")
	}
	if _, err = s.BuildComposePublication(context.Background(), org, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	id, owner, guests, ok := mustS1fResolvePublishedComposeAppPolicy(t, s, "localhost:4300", "/", "0")
	if !ok || id != "com.example.notes" || owner != org || !guests {
		t.Fatalf("published guest bit missing: %q %q %v %v", id, owner, guests, ok)
	}
	public, ok := mustS1fPublicComposePageByHost(t, s, "localhost:4300", "/")
	if !ok || len(public.Document.Nodes) != 1 {
		t.Fatal("public page missing")
	}
	if public.Document.Nodes[0].GuestAllowed || public.Document.Nodes[0].AppID != "" {
		t.Fatal("public projection exposes private guest approval or app id")
	}
	if _, _, _, ok := mustS1fResolvePublishedComposeAppPolicy(t, s, "attacker.example", "/", "0"); ok {
		t.Fatal("foreign domain admitted")
	}
	if err = s.UnpublishComposeSite(context.Background(), org, site.ID, 1); err != nil {
		t.Fatal(err)
	}
	if _, _, _, ok := mustS1fResolvePublishedComposeAppPolicy(t, s, "localhost:4300", "/", "0"); ok {
		t.Fatal("unpublished guest slot admitted")
	}
}
