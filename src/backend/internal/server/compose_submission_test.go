package server

import "context"

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"nelvi/internal/config"
	"nelvi/internal/store"
)

func TestComposePublicSubmissionServiceBoundaryAndAdminInbox(t *testing.T) {
	db := testStore(t)
	const token = "1234567890abcdef1234567890abcdef"
	srv, err := newTestServer(t, config.Config{ServiceToken: token, BundleDir: t.TempDir(), StaticDir: t.TempDir(), EventReplayCapacity: 32}, db)
	if err != nil {
		t.Fatal(err)
	}
	org := store.DefaultOrganizationID
	site, err := db.CreateComposeSite(context.Background(), org, "Contact", "contact")
	if err != nil {
		t.Fatal(err)
	}
	doc := json.RawMessage(`{"version":3,"nodes":[{"type":"submission-form","template":"submission-form.core","submissionForm":{"kind":"contact","title":"Contact us","fields":[{"key":"message","label":"Message","kind":"textarea","required":true}]}}]}`)
	if _, err = db.CreateComposePage(context.Background(), org, site.ID, "/", "Home", doc); err != nil {
		t.Fatal(err)
	}
	if _, err = db.BindComposeDomain(context.Background(), org, site.ID, "localhost:4300"); err != nil {
		t.Fatal(err)
	}
	post := func(service string) int {
		data, _ := json.Marshal(map[string]any{"host": "localhost:4300", "path": "/", "slot": "0", "values": map[string]string{"message": "Hello Core"}})
		r := httptest.NewRequest(http.MethodPost, "/_nelvi/internal/compose/submission", bytes.NewReader(data))
		if service != "" {
			r.Header.Set("Authorization", "NelviService "+service)
		}
		w := httptest.NewRecorder()
		srv.handleComposeSubmission(w, r)
		return w.Code
	}
	if status := post(token); status != 404 {
		t.Fatalf("draft accepted: %d", status)
	}
	if _, err = db.BuildComposePublication(context.Background(), org, site.ID, site.Revision); err != nil {
		t.Fatal(err)
	}
	if status := post(""); status != 401 {
		t.Fatalf("missing service accepted: %d", status)
	}
	if status := post("wrong"); status != 401 {
		t.Fatalf("bad service accepted: %d", status)
	}
	if status := post(token); status != 201 {
		t.Fatalf("valid form not saved: %d", status)
	}
	items, err := db.ListComposeSubmissions(context.Background(), org, site.ID, 50)
	if err != nil || len(items) != 1 || items[0].Values["message"] != "Hello Core" {
		t.Fatalf("Core persistence: %+v %v", items, err)
	}
}
