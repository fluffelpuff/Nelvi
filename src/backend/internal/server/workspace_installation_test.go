package server

import (
	"context"
	"encoding/json"
	"nelvi/internal/config"
	"nelvi/internal/protocol"
	"net/http"
	"net/http/httptest"
	"testing"

	"nelvi/internal/store"
)

func TestInstallationPublicHostStrictValidation(t *testing.T) {
	for _, origin := range []string{"https://workspace.gneizieg.de", "https://workspace.gneizieg.de:443", "http://localhost:8080"} {
		if _, _, err := installWorkspaceHost(origin); err != nil {
			t.Fatalf("valid %s: %v", origin, err)
		}
	}
	for _, origin := range []string{"http://workspace.gneizieg.de", "https://example.org/path", "https://example.org@attacker.test", "https://*.gneizieg.de", "file:///tmp/test"} {
		if _, _, err := installWorkspaceHost(origin); err == nil {
			t.Fatalf("invalid origin %s accepted", origin)
		}
	}
}

func TestInstallationHTTPGuardRejectsUnrecognizedHosts(t *testing.T) {
	db, _, err := store.Open(t.TempDir(), "admin", "LongSecurePassword123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.EnsureInstallationWorkspaceDomain(context.Background(), "workspace.gneizieg.de"); err != nil {
		t.Fatal(err)
	}
	srv := &Server{store: db}
	handler := srv.workspaceDomainHTTPGuard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for host, want := range map[string]int{"workspace.gneizieg.de": 204, "unknown.gneizieg.de": 421, "localhost": 421} {
		r := httptest.NewRequest("GET", "http://"+host+"/", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		if rec.Code != want {
			t.Errorf("%s got %d want %d", host, rec.Code, want)
		}
	}
}

func TestInstallationSetupKeyRequiredOnConfiguredHost(t *testing.T) {
	db, _, err := store.Open(t.TempDir(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.EnsureInstallationWorkspaceDomain(context.Background(), "workspace.gneizieg.de"); err != nil {
		t.Fatal(err)
	}
	key := "Nelvi-Setup-Key-For-This-Test-32bytes!"
	srv := &Server{store: db, cfg: config.Config{WorkspacePublicOrigin: "https://workspace.gneizieg.de", WorkspaceSetupToken: key}}
	invoke := func(host, token string) protocol.Response {
		params, _ := json.Marshal(map[string]string{"username": "admin", "displayName": "Administrator", "password": "LongSecurePassword123!", "organizationName": "Gneizieg", "setupToken": token})
		rc := &requestContext{Context: context.Background(), client: &client{workspaceHost: host}, server: srv, request: protocol.Request{ID: "install", Method: "system.setup.complete", Params: params}}
		return srv.dispatch(rc).response
	}
	if response := invoke("workspace.gneizieg.de", "wrong"); response.OK || response.Error == nil || response.Error.Code != "SETUP_TOKEN_INVALID" {
		t.Fatalf("wrong key accepted %+v", response)
	}
	if response := invoke("evil.example.org", key); response.OK || response.Error == nil || response.Error.Code != "DOMAIN_ACCESS_DENIED" {
		t.Fatalf("wrong Host accepted %+v", response)
	}
	if !func() bool {
		required, err := db.SetupRequired(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return required
	}() || len(mustListOrganizationsRead(t, db)) != 1 {
		t.Fatal("denied setup modified data")
	}
}
