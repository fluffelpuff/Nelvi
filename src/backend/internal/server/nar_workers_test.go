package server

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/protocol"
	"nelvi/internal/serviceruntime"
	"nelvi/internal/store"
	"nelvi/internal/workerruntime"
)

func TestNServiceCannotUseCoreAsNetworkProxy(t *testing.T) {
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), EventReplayCapacity: 32}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	service := nar.NewDocument(nar.FormatService, "com.example.network-denied", "1.0.0", "Network Denied")
	service.Permissions = []string{"nelvi.network.request"}
	service.Resources = []nar.Resource{nar.NewResource("service.main", "php", "application/x-httpd-php", []byte("<?php"))}
	service.Service = &nar.ServiceSpec{Runtime: "php", Entry: "service.main", Scope: "installation", Start: "manual", Restart: "never"}
	component, err := nar.Embed(service)
	if err != nil {
		t.Fatal(err)
	}
	bundle := nar.NewDocument(nar.FormatBundle, "com.example.network-denied.bundle", "1.0.0", "Network Denied Bundle")
	bundle.Bundle = &nar.BundleSpec{Components: []nar.EmbeddedComponent{component}}
	raw, err := nar.Encode(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.narStore.Install("network-denied.nbundle", raw); err != nil {
		t.Fatal(err)
	}
	resolved, err := s.narStore.ServiceComponent("com.example.network-denied", true)
	if err != nil {
		t.Fatal(err)
	}
	instance := serviceruntime.Instance{ID: "service:com.example.network-denied", ServiceID: "com.example.network-denied", BundleID: bundle.ID, Scope: "installation"}
	if _, err := s.serviceHostCall(context.Background(), instance, "network.request", map[string]any{"url": "https://example.com"}); err == nil || !strings.Contains(err.Error(), "network access is disabled") {
		t.Fatalf("service network proxy call was not denied: %v", err)
	}
	if _, err := s.narWorkerHostCall(context.Background(), workerruntime.Invocation{Component: resolved}, "network.request", map[string]any{"url": "https://example.com"}); err == nil || !strings.Contains(err.Error(), "network access is disabled") {
		t.Fatalf("service-owned worker network proxy call was not denied: %v", err)
	}
}

func TestNARWorkerEnqueuePinsComponentArtifact(t *testing.T) {
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), EventReplayCapacity: 32, WorkerDefaultTimeout: 0}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	installNARReferenceBundle(t, s)
	resolved, err := s.narStore.AppComponent("com.example.notes", true)
	if err != nil {
		t.Fatal(err)
	}
	definition, ok := findComponentWorker(resolved.Document, "export")
	if !ok {
		t.Fatal("reference app worker missing")
	}
	base := mustListUsers(t, dataStore)[0]
	admin, ok := mustContextualUserRead(t, dataStore, base.ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("default organization context missing")
	}
	job, replay, err := s.enqueueNARWorker(context.Background(), resolved, definition, map[string]any{"title": "Report"}, narWorkerEnqueueContext{OrganizationID: admin.OrganizationID, OwnerID: admin.ID, OwnerUsername: admin.Username, AppID: resolved.Component.ID, ContextScope: "user", RequestID: "req-worker", ClientKind: "web", ClientName: "test"}, store.MutationMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if replay {
		t.Fatal("unexpected replay")
	}
	if job.Type != workerruntime.JobType || job.ComponentID != resolved.Component.ID || job.ComponentSHA256 != resolved.Component.SHA256 || job.WorkerID != "export" || job.BundleID != resolved.BundleID {
		t.Fatalf("unexpected NAR worker job %#v", job)
	}
}

func TestNARPHPWorkerExecutesPinnedAppWorker(t *testing.T) {
	if _, err := exec.LookPath("php"); err != nil {
		t.Skip("php CLI unavailable")
	}
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), EventReplayCapacity: 32, WorkerDefaultTimeout: 5_000_000_000, WorkerPHPBinary: "php", WorkerTempDir: t.TempDir(), WorkerDefaultMemoryMB: 64, WorkerPHPMaxConcurrent: 1}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	installNARReferenceBundle(t, s)
	resolved, err := s.narStore.AppComponent("com.example.notes", true)
	if err != nil {
		t.Fatal(err)
	}
	definition, _ := findComponentWorker(resolved.Document, "export")
	base := mustListUsers(t, dataStore)[0]
	admin, _ := mustContextualUserRead(t, dataStore, base.ID, store.DefaultOrganizationID)
	job, _, err := s.enqueueNARWorker(context.Background(), resolved, definition, map[string]any{"title": "Quarterly"}, narWorkerEnqueueContext{OrganizationID: admin.OrganizationID, OwnerID: admin.ID, OwnerUsername: admin.Username, AppID: resolved.Component.ID, ContextScope: "user"}, store.MutationMeta{})
	if err != nil {
		t.Fatal(err)
	}
	job.Attempts = 1
	progress := false
	result, execErr := s.executeNARWorkerJob(context.Background(), job, func(p store.JobProgress) {
		if p.Percent > 0 {
			progress = true
		}
	})
	if execErr != nil {
		t.Fatal(execErr)
	}
	if !progress {
		t.Fatal("worker did not report progress")
	}
	out, ok := result.(map[string]any)
	if !ok || out["exported"] != true || out["title"] != "Quarterly" {
		t.Fatalf("unexpected result %#v", result)
	}
}

func TestServiceHostStartsOwnDurableWorker(t *testing.T) {
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), EventReplayCapacity: 32}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	installNARReferenceBundle(t, s)
	base := mustListUsers(t, dataStore)[0]
	admin, _ := mustContextualUserRead(t, dataStore, base.ID, store.DefaultOrganizationID)
	value, err := s.serviceHostCall(context.Background(), serviceruntime.Instance{ID: "service:com.example.mail.sync:user:" + admin.ID, ServiceID: "com.example.mail.sync", BundleID: "com.example.product", Scope: "user", OrganizationID: admin.OrganizationID, UserID: admin.ID}, "worker.start", map[string]any{"workerId": "sync-now", "input": map[string]any{"force": true}})
	if err != nil {
		t.Fatal(err)
	}
	root, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("unexpected host result %#v", value)
	}
	job, ok := root["job"].(JobView)
	if !ok || job.Type != workerruntime.JobType || job.ComponentID != "com.example.mail.sync" || job.WorkerID != "sync-now" || job.ContextScope != "user" {
		t.Fatalf("unexpected worker job view %#v", value)
	}
}

func TestNARAppMayOnlyStartOwnDeclaredWorker(t *testing.T) {
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), EventReplayCapacity: 32}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	installNARReferenceBundle(t, s)
	base := mustListUsers(t, dataStore)[0]
	admin, _ := mustContextualUserRead(t, dataStore, base.ID, store.DefaultOrganizationID)
	own := protocol.Request{ID: "own", Method: "nar.workers.start", Params: json.RawMessage(`{"workerId":"export"}`), Context: &protocol.ClientContext{AppID: "com.example.notes", AppInstanceID: "i1", WindowID: "w1"}}
	if denied := s.authorizeAppContext(context.Background(), own, admin); denied != nil {
		t.Fatalf("own worker denied %#v", denied)
	}
	foreign := protocol.Request{ID: "foreign", Method: "nar.workers.start", Params: json.RawMessage(`{"componentId":"com.example.mail.sync","workerId":"sync-now"}`), Context: &protocol.ClientContext{AppID: "com.example.notes", AppInstanceID: "i1", WindowID: "w1"}}
	denied := s.authorizeAppContext(context.Background(), foreign, admin)
	if denied == nil || denied.Error == nil || denied.Error.Code != "APP_WORKER_COMPONENT_DENIED" {
		t.Fatalf("expected APP_WORKER_COMPONENT_DENIED, got %#v", denied)
	}
}
