package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/store"
)

func TestComposeGuestViewRequiresSignedPublishedApprovedAppAndService(t *testing.T) {
	db := testStore(t)
	const secret = "1234567890abcdef1234567890abcdef"
	srv, err := newTestServer(t, config.Config{ServiceToken: secret, BundleDir: t.TempDir(), StaticDir: t.TempDir(), EventReplayCapacity: 32}, db)
	if err != nil {
		t.Fatal(err)
	}
	app := nar.NewDocument(nar.FormatApp, "com.example.public", "1.0.0", "Public")
	app.Resources = []nar.Resource{nar.NewResource("ui.main", nar.ResourceTypeNexa, "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	app.App = &nar.AppSpec{GuestAccess: true, Windows: []nar.WindowDefinition{{ID: "main", Title: "Public", UI: "ui.main", Initial: true}}}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	_ = pub
	if err != nil {
		t.Fatal(err)
	}
	if err = nar.Sign(app, priv, "com.example.publisher"); err != nil {
		t.Fatal(err)
	}
	raw, err := nar.Encode(app)
	if err != nil {
		t.Fatal(err)
	}
	installation, err := srv.narStore.InstallArtifact("public.napp", raw)
	if err != nil {
		t.Fatal(err)
	}
	org := store.DefaultOrganizationID
	if _, err = db.AssignOrganizationBundle(context.Background(), org, installation.ID, installation.BundleID, true); err != nil {
		t.Fatal(err)
	}
	site, err := db.CreateComposeSite(context.Background(), org, "Public", "public")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.CreateComposePage(context.Background(), org, site.ID, "/", "Home", json.RawMessage(`{"version":3,"nodes":[{"type":"app","template":"app.inline","appId":"com.example.public","guestAllowed":true,"display":"inline"}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.BindComposeDomain(context.Background(), org, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	run := func(token, host, slot string) (int, string) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"host": host, "path": "/", "slot": slot})
		r := httptest.NewRequest(http.MethodPost, "/_nelvi/internal/compose/guest-view", bytes.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "NelviService "+token)
		}
		w := httptest.NewRecorder()
		srv.handleComposeGuestView(w, r)
		return w.Code, w.Body.String()
	}
	if code, _ := run(secret, "localhost:4300", "0"); code != 404 {
		t.Fatalf("draft leaked: %d", code)
	}
	if _, err = db.BuildComposePublication(context.Background(), org, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	if code, _ := run("", "localhost:4300", "0"); code != 401 {
		t.Fatal("unauthenticated service read")
	}
	if code, _ := run("wrong", "localhost:4300", "0"); code != 401 {
		t.Fatal("forged service credential")
	}
	if code, _ := run(secret, "attacker.example", "0"); code != 404 {
		t.Fatal("untrusted host")
	}
	if code, _ := run(secret, "localhost:4300", "1"); code != 404 {
		t.Fatal("unpublished slot")
	}
	code, body := run(secret, "localhost:4300", "0")
	if code != 200 || !strings.Contains(body, `"program":"`+base64.StdEncoding.EncodeToString([]byte("NXBF-test"))+`"`) || !strings.Contains(body, `"mode":"guest"`) || strings.Contains(body, "NelviService") {
		t.Fatalf("guest view not isolated: %d %s", code, body)
	}
	if err = db.UnassignOrganizationBundle(context.Background(), org, installation.ID); err != nil {
		t.Fatal(err)
	}
	if code, _ := run(secret, "localhost:4300", "0"); code != 404 {
		t.Fatal("removed organization assignment")
	}
}
