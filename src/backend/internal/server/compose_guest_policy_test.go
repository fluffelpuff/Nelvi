package server

import (
	"context"
	"encoding/json"
	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/store"
	"testing"
)

func TestComposeGuestRequiresDeveloperAndAdministratorApproval(t *testing.T) {
	db := testStore(t)
	srv, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), StaticDir: t.TempDir(), EventReplayCapacity: 32}, db)
	if err != nil {
		t.Fatal(err)
	}
	app := nar.NewDocument(nar.FormatApp, "com.example.guest", "1.0.0", "Guest")
	app.Resources = []nar.Resource{nar.NewResource("ui.main", nar.ResourceTypeNexa, "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	app.App = &nar.AppSpec{GuestAccess: true, Windows: []nar.WindowDefinition{{ID: "main", Title: "Guest", UI: "ui.main", Initial: true}}}
	install := func() string {
		t.Helper()
		raw, err := nar.Encode(app)
		if err != nil {
			t.Fatal(err)
		}
		instance, err := srv.narStore.InstallArtifact("guest.napp", raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.AssignOrganizationBundle(context.Background(), store.DefaultOrganizationID, instance.ID, instance.BundleID, true); err != nil {
			t.Fatal(err)
		}
		return instance.ID
	}
	instanceID := install()
	org := store.DefaultOrganizationID
	site, err := db.CreateComposeSite(context.Background(), org, "Guest", "guest")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.CreateComposePage(context.Background(), org, site.ID, "/", "Home", json.RawMessage(`{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"com.example.guest","display":"inline","guestAllowed":true}]}`)); err != nil {
		t.Fatal(err)
	}
	// Both decisions are independent: the same guest-capable app has no
	// public grant on an ordinary published block without admin opt-in.
	if _, err = db.CreateComposePage(context.Background(), org, site.ID, "/private", "Private", json.RawMessage(`{"version":3,"nodes":[{"type":"app","template":"app.page","appId":"com.example.guest","display":"page"}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.BindComposeDomain(context.Background(), org, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	check := func(expect bool) {
		t.Helper()
		id, ok := mustEligibleGuestRead(t, srv, "localhost:4300", "/", "0")
		if ok != expect || (ok && id != "com.example.guest") {
			t.Fatalf("guest policy unexpected: %v %q want %v", ok, id, expect)
		}
	}
	check(false) // draft cannot authorize
	if _, err = db.BuildComposePublication(context.Background(), org, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	if _, ok := mustEligibleGuestRead(t, srv, "localhost:4300", "/private", "0"); ok {
		t.Fatal("publisher did not authorize guest access for private slot")
	}
	check(true) // developer and administrator both explicitly opted in
	if _, ok := mustEligibleGuestRead(t, srv, "attacker.example", "/", "0"); ok {
		t.Fatal("untrusted host accepted")
	}
	// Remove the owning organization assignment: public access is revoked.
	if err = db.UnassignOrganizationBundle(context.Background(), org, instanceID); err != nil {
		t.Fatal(err)
	}
	// A no-longer-assigned app must always deny even if the publication remains.
	check(false)
	if err = db.UnpublishComposeSite(context.Background(), org, site.ID, 1); err != nil {
		t.Fatal(err)
	}
	check(false)
}
