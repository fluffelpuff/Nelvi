package server

import "context"

import (
	"bytes"
	"testing"

	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/protocol"
	"nelvi/internal/serviceruntime"
	"nelvi/internal/store"
)

// One .nbundle owns both its app and its service. Service administration must
// show the owning installation, not invent a second NAR installation record.
func TestNARBundleServiceInstallationAndRuntimeDiscovery(t *testing.T) {
	repo := testStore(t)
	srv, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), EventReplayCapacity: 32}, repo)
	if err != nil {
		t.Fatal(err)
	}
	admin, ok := mustContextualUserRead(t, repo, mustListUsers(t, repo)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("missing organization context")
	}

	app := nar.NewDocument(nar.FormatApp, "com.example.bundle-client", "1.0.0", "Client")
	app.Resources = []nar.Resource{nar.NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	app.App = &nar.AppSpec{Windows: []nar.WindowDefinition{{ID: "main", Title: "Client", UI: "ui.main", Initial: true}}}
	service := nar.NewDocument(nar.FormatService, "com.example.bundle-service", "1.0.0", "Service")
	service.Resources = []nar.Resource{nar.NewResource("service.main", "php", "application/x-httpd-php", []byte("<?php"))}
	service.Service = &nar.ServiceSpec{Runtime: "php", Entry: "service.main", Scope: "organization", Start: "manual", Restart: "never"}
	appComponent, err := nar.Embed(app)
	if err != nil {
		t.Fatal(err)
	}
	serviceComponent, err := nar.Embed(service)
	if err != nil {
		t.Fatal(err)
	}
	bundle := nar.NewDocument(nar.FormatBundle, "com.example.service-package", "1.0.0", "App and Service")
	bundle.Bundle = &nar.BundleSpec{Components: []nar.EmbeddedComponent{appComponent, serviceComponent}}
	raw, err := nar.Encode(bundle)
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the actual Admin Center installation endpoint, not a second
	// test-only NAR install path. It also creates the organization assignment.
	blob, err := srv.fileBlobs.Put(bytes.NewReader(raw), int64(nar.MaxArtifactBytes))
	if err != nil {
		t.Fatal(err)
	}
	file, err := repo.CreateFile(context.Background(), store.FileCreateInput{
		Kind: store.FileKindFile, Name: "app-and-service.nbundle", Path: "/app-and-service.nbundle",
		ParentPath: "/", Scope: store.FileScopeTemp, OrganizationID: admin.OrganizationID,
		OwnerID: admin.ID, OwnerUsername: admin.Username, Size: blob.Size,
		SHA256: blob.SHA256, BlobKey: blob.BlobKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	installation := dispatchNARTest(t, srv, admin, "nar.artifacts.install", map[string]any{"fileId": file.ID, "expectedSha256": blob.SHA256})
	if !installation.OK {
		t.Fatalf("install bundle: %#v", installation.Error)
	}
	installed := installation.Result.(map[string]any)["installation"].(narstore.Installation)
	if installed.ServiceCount != 1 || installed.AppCount != 1 {
		t.Fatalf("component counts: %#v", installed)
	}
	if !mustOrganizationBundleAllowedRead(t, repo, admin.OrganizationID, installed.BundleID) {
		t.Fatal("installer omitted organization assignment")
	}

	listed := dispatchNARTest(t, srv, admin, "nar.installations.list", map[string]any{})
	if !listed.OK {
		t.Fatalf("installation list: %#v", listed.Error)
	}
	result := listed.Result.(map[string]any)
	servicePackages := result["serviceInstallations"].([]narstore.Installation)
	if len(servicePackages) != 1 || servicePackages[0].ID != installed.ID || servicePackages[0].ServiceCount != 1 {
		t.Fatalf("embedded service missing or represented as separate package: %#v", servicePackages)
	}
	matches := 0
	for _, item := range result["installations"].([]narstore.Installation) {
		if item.ID == installed.ID {
			matches++
		}
		if item.ID == service.ID {
			t.Fatal("embedded NService unexpectedly installed as a second NAR package")
		}
	}
	if matches != 1 {
		t.Fatalf("expected exactly one bundle installation, got %d", matches)
	}

	// No runtime goroutine is started. A manual refresh must still discover
	// the installed service via the canonical Manager.Reconcile path.
	services := dispatchServicesVisibilityTest(t, srv, admin)
	if !services.OK {
		t.Fatalf("service list: %#v", services.Error)
	}
	status := services.Result.(map[string]any)["runtime"]
	if !statusHasServiceID(status, service.ID) {
		t.Fatalf("service not visible immediately after install: %#v", status)
	}

	disabled := dispatchNARTest(t, srv, admin, "nar.installations.disable", map[string]any{"id": installed.ID})
	if !disabled.OK {
		t.Fatalf("disable bundle: %#v", disabled.Error)
	}
	services = dispatchServicesVisibilityTest(t, srv, admin)
	if !services.OK || statusHasServiceID(services.Result.(map[string]any)["runtime"], service.ID) {
		t.Fatalf("disabled bundle left a visible service: %#v", services)
	}
}

func statusHasServiceID(value any, id string) bool {
	status, ok := value.(serviceruntime.Status)
	if !ok {
		return false
	}
	for _, definition := range status.Definitions {
		if definition.ServiceID == id {
			return true
		}
	}
	return false
}

func dispatchServicesVisibilityTest(t *testing.T, s *Server, user store.PublicUser) protocol.Response {
	t.Helper()
	rc := &requestContext{Context: s1dTestContext(), request: protocol.Request{ID: "visibility-test", Method: "nar.services.list"}}
	result, handled := s.dispatchServices(rc, user)
	if !handled {
		t.Fatal("nar.services.list not handled")
	}
	return result.response
}
