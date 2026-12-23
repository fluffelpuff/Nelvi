package nar

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"testing"
)

func sampleApp() *Document {
	app := NewDocument(FormatApp, "com.example.notes", "1.0.0", "Notes")
	app.Permissions = []string{"com.example.notes.read", "com.example.notes.write"}
	app.Resources = []Resource{
		NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test")),
		NewResource("worker.export", "php", "application/x-httpd-php", []byte("<?php")),
	}
	app.App = &AppSpec{
		SingleInstance: true,
		Windows:        []WindowDefinition{{ID: "main", Title: "Notes", UI: "ui.main", Initial: true, Singleton: true, Width: 900, Height: 650}},
		Workers:        []WorkerDefinition{{ID: "export", Runtime: "php", Entry: "worker.export", Idempotent: true, TimeoutMs: 30000, Retry: RetryPolicy{MaxAttempts: 3, Strategy: "exponential"}}},
	}
	return app
}

func TestAppEncodeDecodeRoundTrip(t *testing.T) {
	app := sampleApp()
	raw, err := Encode(app)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Format != FormatApp || decoded.ID != app.ID || !decoded.App.SingleInstance || len(decoded.App.Windows) != 1 {
		t.Fatalf("unexpected decoded app: %#v", decoded)
	}
	raw2, err := Encode(decoded)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != string(raw2) {
		t.Fatal("canonical re-encoding changed artifact bytes")
	}
}

func TestAppFileAssociationsRoundTrip(t *testing.T) {
	app := sampleApp()
	app.App.FileAssociations = []FileAssociation{{MIMETypes: []string{"image/*", "application/pdf"}, Extensions: []string{"png", "pdf"}}}
	raw, err := Encode(app)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded.App.FileAssociations) != 1 {
		t.Fatalf("file associations=%d, want 1", len(decoded.App.FileAssociations))
	}
	got := decoded.App.FileAssociations[0]
	if len(got.MIMETypes) != 2 || len(got.Extensions) != 2 || got.MIMETypes[0] != "application/pdf" || got.Extensions[0] != "pdf" {
		t.Fatalf("unexpected file association: %#v", got)
	}
	roundTrip, err := Encode(decoded)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, roundTrip) {
		t.Fatal("canonical file-association encoding changed after round-trip")
	}
}

func TestAppServiceDependenciesRoundTripAndValidation(t *testing.T) {
	app := sampleApp()
	app.App.ServiceDependencies = []ServiceDependency{{ServiceID: "com.example.echo", Version: "1.0.0", Methods: []string{"echo", "status"}}}
	raw, err := Encode(app)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded.App.ServiceDependencies) != 1 {
		t.Fatalf("service dependencies=%d, want 1", len(decoded.App.ServiceDependencies))
	}
	got := decoded.App.ServiceDependencies[0]
	if got.ServiceID != "com.example.echo" || got.Version != "1.0.0" || len(got.Methods) != 2 || got.Methods[0] != "echo" {
		t.Fatalf("unexpected service dependency: %#v", got)
	}
	canonical, err := Encode(decoded)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, canonical) {
		t.Fatal("canonical app service dependency encoding changed after round-trip")
	}

	invalid := sampleApp()
	invalid.App.ServiceDependencies = []ServiceDependency{{ServiceID: "com.example.echo", Methods: []string{"../escape"}}}
	if _, err := Encode(invalid); err == nil {
		t.Fatal("expected invalid service API method id to be rejected")
	}
}

func TestContainerServiceAPIMethodsRoundTripAndValidation(t *testing.T) {
	service := NewDocument(FormatService, "com.example.echo", "1.0.0", "Echo")
	service.Permissions = []string{"com.example.echo.invoke", "nelvi.services.invoke"}
	service.Resources = []Resource{NewResource("service.main", "binary", "application/octet-stream", []byte("test-binary"))}
	service.Service = &ServiceSpec{
		Execution: "container", Runtime: "binary", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always",
		MemoryMB: 512, CPUMillis: 750, PIDsLimit: 96,
		Container: &ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", APIPort: 7070,
			Files:       []ServiceContainerFile{{Resource: "service.main", Path: "service", Executable: true}},
			Healthcheck: &ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}},
		APIMethods:          []ServiceAPIMethod{{ID: "echo", Permission: "com.example.echo.invoke"}},
		ServiceDependencies: []ServiceDependency{{ServiceID: "com.example.store", Version: "1.2.0", Methods: []string{"put", "get"}}},
	}
	raw, err := Encode(service)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Service.Container.APIPort != 7070 || len(decoded.Service.APIMethods) != 1 || decoded.Service.APIMethods[0].ID != "echo" || decoded.Service.MemoryMB != 512 || decoded.Service.CPUMillis != 750 || decoded.Service.PIDsLimit != 96 || len(decoded.Service.ServiceDependencies) != 1 || decoded.Service.ServiceDependencies[0].ServiceID != "com.example.store" {
		t.Fatalf("unexpected service API contract: %#v", decoded.Service)
	}
	canonical, err := Encode(decoded)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, canonical) {
		t.Fatal("container resource limits changed during canonical round-trip")
	}

	invalid := *service
	invalid.Service = &ServiceSpec{Execution: "container", Runtime: "binary", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always",
		Container:  &ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", Files: []ServiceContainerFile{{Resource: "service.main", Path: "service", Executable: true}}, Healthcheck: &ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}},
		APIMethods: []ServiceAPIMethod{{ID: "echo", Permission: "com.example.echo.invoke"}}}
	if _, err := Encode(&invalid); err == nil {
		t.Fatal("expected API methods without apiPort to be rejected")
	}

	missingInvokeCapability := *service
	missingCapabilitySpec := *service.Service
	missingCapabilitySpec.ServiceDependencies = []ServiceDependency{{ServiceID: "com.example.store", Methods: []string{"get"}}}
	missingInvokeCapability.Service = &missingCapabilitySpec
	missingInvokeCapability.Permissions = []string{"com.example.echo.invoke"}
	if _, err := Encode(&missingInvokeCapability); err == nil {
		t.Fatal("service dependencies without nelvi.services.invoke must be rejected")
	}

	invalidDependency := *service
	invalidServiceSpec := *service.Service
	invalidDependency.Service = &invalidServiceSpec
	invalidDependency.Service.ServiceDependencies = []ServiceDependency{{ServiceID: "com.example.store", Methods: []string{"../escape"}}}
	if _, err := Encode(&invalidDependency); err == nil {
		t.Fatal("expected invalid service dependency method to be rejected")
	}
	callbackDependency := *service
	callbackDependency.Service = &ServiceSpec{Runtime: "php", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always", ServiceDependencies: []ServiceDependency{{ServiceID: "com.example.store", Methods: []string{"get"}}}}
	callbackDependency.Resources = []Resource{NewResource("service.main", "php", "application/x-php", []byte("<?php"))}
	if _, err := Encode(&callbackDependency); err == nil {
		t.Fatal("callback services must not declare container service dependencies")
	}

	for _, limits := range []ServiceSpec{
		{Execution: "container", Runtime: "binary", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always", CPUMillis: 99},
		{Execution: "container", Runtime: "binary", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always", CPUMillis: 8001},
		{Execution: "container", Runtime: "binary", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always", PIDsLimit: 15},
		{Execution: "container", Runtime: "binary", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always", PIDsLimit: 4097},
	} {
		candidate := *service
		candidate.Service = &limits
		candidate.Service.Container = service.Service.Container
		if _, err := Encode(&candidate); err == nil {
			t.Fatalf("expected invalid container resource limits to be rejected: %#v", limits)
		}
	}
}

func TestBundleValidatesEmbeddedServiceDependencies(t *testing.T) {
	permission := "com.example.echo.invoke"
	app := NewDocument(FormatApp, "com.example.client", "1.0.0", "Client")
	app.Permissions = []string{permission}
	app.Resources = []Resource{NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	app.App = &AppSpec{Windows: []WindowDefinition{{ID: "main", Title: "Main", UI: "ui.main", Initial: true}}, ServiceDependencies: []ServiceDependency{{ServiceID: "com.example.echo", Version: "1.0.0", Methods: []string{"echo"}}}}
	appRaw, err := Encode(app)
	if err != nil {
		t.Fatal(err)
	}
	service := NewDocument(FormatService, "com.example.echo", "1.0.0", "Echo")
	service.Permissions = []string{permission}
	service.Resources = []Resource{NewResource("service.main", "binary", "application/octet-stream", []byte("test-binary"))}
	service.Service = &ServiceSpec{Execution: "container", Runtime: "binary", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always",
		Container:  &ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", APIPort: 7070, Files: []ServiceContainerFile{{Resource: "service.main", Path: "service", Executable: true}}, Healthcheck: &ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}},
		APIMethods: []ServiceAPIMethod{{ID: "echo", Permission: permission}}}
	serviceRaw, err := Encode(service)
	if err != nil {
		t.Fatal(err)
	}
	component := func(kind, id string, raw []byte) EmbeddedComponent {
		sum := sha256.Sum256(raw)
		return EmbeddedComponent{Kind: kind, ID: id, SHA256: append([]byte(nil), sum[:]...), Artifact: append([]byte(nil), raw...)}
	}
	bundle := NewDocument(FormatBundle, "com.example.bundle", "1.0.0", "Bundle")
	bundle.Bundle = &BundleSpec{Components: []EmbeddedComponent{component("app", app.ID, appRaw), component("service", service.ID, serviceRaw)}}
	if _, err := Encode(bundle); err != nil {
		t.Fatalf("valid embedded service dependency was rejected: %v", err)
	}

	serviceWithoutMethod := *service
	serviceWithoutMethod.Service = &ServiceSpec{Execution: "container", Runtime: "binary", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always",
		Container: &ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", APIPort: 7070, Files: []ServiceContainerFile{{Resource: "service.main", Path: "service", Executable: true}}, Healthcheck: &ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}}}
	serviceWithoutMethodRaw, err := Encode(&serviceWithoutMethod)
	if err != nil {
		t.Fatal(err)
	}
	bundle.Bundle.Components[1] = component("service", service.ID, serviceWithoutMethodRaw)
	if _, err := Encode(bundle); err == nil {
		t.Fatal("bundle accepted an app dependency method missing from the bundled service")
	}
}

func TestNoPathLikeResourceIDs(t *testing.T) {
	app := sampleApp()
	app.Resources[0].ID = "ui/main.nxsh"
	if _, err := Encode(app); err == nil {
		t.Fatal("expected path-like resource id rejection")
	}
}

func TestResourceHashMismatchRejected(t *testing.T) {
	app := sampleApp()
	app.Resources[0].Content = []byte("tampered")
	if _, err := Encode(app); err == nil {
		t.Fatal("expected resource hash mismatch")
	}
}

func TestSignatureRoundTripAndTamperDetection(t *testing.T) {
	app := sampleApp()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := Sign(app, private, "com.example.signing"); err != nil {
		t.Fatal(err)
	}
	raw, err := Encode(app)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Signature == nil {
		t.Fatal("signature missing")
	}

	decoded.Metadata.Description = "tampered"
	if err := Verify(decoded); err == nil {
		t.Fatal("expected signature verification failure")
	}
}

func TestBundleEmbedsIndependentCanonicalComponents(t *testing.T) {
	app := sampleApp()
	component, err := Embed(app)
	if err != nil {
		t.Fatal(err)
	}
	bundle := NewDocument(FormatBundle, "com.example.product", "1.0.0", "Example Product")
	bundle.Bundle = &BundleSpec{Components: []EmbeddedComponent{component}}
	raw, err := Encode(bundle)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(decoded.Bundle.Components); got != 1 {
		t.Fatalf("components=%d", got)
	}
	nested, err := Decode(decoded.Bundle.Components[0].Artifact)
	if err != nil {
		t.Fatal(err)
	}
	if nested.ID != app.ID {
		t.Fatalf("nested id=%s", nested.ID)
	}
}

func TestBundleRejectsHashMismatch(t *testing.T) {
	app := sampleApp()
	component, err := Embed(app)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("wrong"))
	component.SHA256 = sum[:]
	bundle := NewDocument(FormatBundle, "com.example.product", "1.0.0", "Example Product")
	bundle.Bundle = &BundleSpec{Components: []EmbeddedComponent{component}}
	if _, err := Encode(bundle); err == nil {
		t.Fatal("expected embedded hash mismatch")
	}
}

func TestServiceBackendDefinition(t *testing.T) {
	service := NewDocument(FormatService, "com.example.mail.sync", "1.0.0", "Mail Sync")
	service.Resources = []Resource{NewResource("service.main", "php", "application/x-httpd-php", []byte(`export function onTimer() {}`))}
	service.Service = &ServiceSpec{
		Runtime: "php", Entry: "service.main", Scope: "user", Start: "automatic", Restart: "on-failure", MemoryMB: 128, CallbackTimeoutMs: 30000,
		Timers:        []ServiceTimer{{ID: "poll", EveryMs: 60000, Handler: "onTimer"}},
		Subscriptions: []ServiceSubscription{{Event: "nelvi.network.online", Handler: "onOnline"}},
	}
	if _, err := Encode(service); err != nil {
		t.Fatal(err)
	}
}

func TestContainerServiceContractRoundTripAndNetworkPolicy(t *testing.T) {
	service := NewDocument(FormatService, "com.example.container.worker", "1.0.0", "Container Worker")
	service.Resources = []Resource{
		NewResource("service.main", "source", "text/x-go", []byte("package main\nfunc main() {}\n")),
		NewResource("service.module", "text", "text/plain", []byte("module example.test/worker\n\ngo 1.23\n")),
	}
	service.Service = &ServiceSpec{
		Execution: "container", Runtime: "go", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always", MemoryMB: 256,
		Container: &ServiceContainerSpec{
			Protocol: "nelvi.service/1", NetworkPolicy: "core-only",
			Files: []ServiceContainerFile{{Resource: "service.main", Path: "main.go"}, {Resource: "service.module", Path: "go.mod"}},
			Args:  []string{"--serve"}, Healthcheck: &ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3},
		},
	}
	raw, err := Encode(service)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Service == nil || decoded.Service.Execution != "container" || decoded.Service.Runtime != "go" || decoded.Service.Container == nil {
		t.Fatalf("container service contract was not preserved: %#v", decoded.Service)
	}
	if decoded.Service.Container.NetworkPolicy != "core-only" || len(decoded.Service.Container.Files) != 2 {
		t.Fatalf("container metadata changed: %#v", decoded.Service.Container)
	}
	entryPathFound := false
	for _, file := range decoded.Service.Container.Files {
		if file.Resource == "service.main" && file.Path == "main.go" {
			entryPathFound = true
		}
	}
	if !entryPathFound {
		t.Fatalf("container entry path was not preserved: %#v", decoded.Service.Container.Files)
	}
	rawAgain, err := Encode(decoded)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, rawAgain) {
		t.Fatal("canonical container service encoding changed after round-trip")
	}

	unsafe := *service
	unsafeSpec := *service.Service
	unsafeContainer := *service.Service.Container
	unsafeContainer.NetworkPolicy = "internet"
	unsafeSpec.Container = &unsafeContainer
	unsafe.Service = &unsafeSpec
	if _, err := Encode(&unsafe); err == nil {
		t.Fatal("container service must reject non-core-only networking")
	}

	networkPermission := *service
	networkPermission.Permissions = []string{"nelvi.network.request"}
	if _, err := Encode(&networkPermission); err == nil {
		t.Fatal("container service must reject network permissions")
	}

	callbackFilePermission := NewDocument(FormatService, "com.example.callback-files", "1.0.0", "Callback File Service")
	callbackFilePermission.Permissions = []string{"nelvi.files.use"}
	callbackFilePermission.Resources = []Resource{NewResource("service.main", "php", "application/javascript", []byte("export default {};"))}
	callbackFilePermission.Service = &ServiceSpec{Execution: "callback", Runtime: "php", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always"}
	if _, err := Encode(callbackFilePermission); err == nil {
		t.Fatal("File Service capability must be restricted to container services")
	}

	traversal := *service
	traversalSpec := *service.Service
	traversalContainer := *service.Service.Container
	traversalContainer.Files = append([]ServiceContainerFile(nil), service.Service.Container.Files...)
	traversalContainer.Files[0].Path = "../escape.go"
	traversalSpec.Container = &traversalContainer
	traversal.Service = &traversalSpec
	if _, err := Encode(&traversal); err == nil {
		t.Fatal("container service must reject path traversal")
	}

	injection := *service
	injectionSpec := *service.Service
	injectionContainer := *service.Service.Container
	injectionContainer.Files = append([]ServiceContainerFile(nil), service.Service.Container.Files...)
	injectionContainer.Files[0].Path = "main.go;touch"
	injectionSpec.Container = &injectionContainer
	injection.Service = &injectionSpec
	if _, err := Encode(&injection); err == nil {
		t.Fatal("container service must reject Dockerfile/shell metacharacters in paths")
	}
}

func TestDecodeRejectsUnknownTopLevelField(t *testing.T) {
	app := sampleApp()
	root := documentMap(app, true)
	root["typoField"] = "nope"
	raw, err := EncodeCanonical(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Decode(raw); err == nil {
		t.Fatal("expected unknown top-level field rejection")
	}
}

func TestBundleRejectsNestedBundleBeforeRecursiveValidation(t *testing.T) {
	inner := NewDocument(FormatBundle, "com.example.inner", "1.0.0", "Inner")
	inner.Bundle = &BundleSpec{}
	raw, err := Encode(inner)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	outer := NewDocument(FormatBundle, "com.example.outer", "1.0.0", "Outer")
	outer.Bundle = &BundleSpec{Components: []EmbeddedComponent{{Kind: "app", ID: "com.example.inner", SHA256: sum[:], Artifact: raw}}}
	if _, err := Encode(outer); err == nil {
		t.Fatal("expected bundle-in-bundle rejection")
	}
}

func TestAddonOperationsRoundTripInNARV1(t *testing.T) {
	doc := NewDocument(FormatAddon, "com.example.ops.addon", "1.0.0", "Ops Addon")
	doc.Resources = []Resource{NewResource("addon.main", "php", "application/x-httpd-php", []byte("<?php"))}
	doc.Addon = &AddonSpec{
		Runtime: "php", Entry: "addon.main", Protocol: "nelvi.naddon/1",
		Commands:      []AddonCommand{{ID: "echo", Handler: "echo", Permission: "example.echo.use"}},
		APIs:          []AddonAPI{{ID: "status", Handler: "status"}},
		Subscriptions: []AddonSubscription{{Event: "example.changed", Handler: "changed"}},
	}
	raw, err := Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Addon == nil || len(decoded.Addon.Commands) != 1 || len(decoded.Addon.APIs) != 1 || len(decoded.Addon.Subscriptions) != 1 {
		t.Fatalf("addon declarations lost in round trip: %#v", decoded.Addon)
	}
	if decoded.Addon.Commands[0].Permission != "example.echo.use" {
		t.Fatalf("permission=%q", decoded.Addon.Commands[0].Permission)
	}
}

func TestAppLaunchPermissionRoundTrip(t *testing.T) {
	app := sampleApp()
	app.App.LaunchPermission = "com.example.notes.read"
	raw, err := Encode(app)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.App == nil || decoded.App.LaunchPermission != "com.example.notes.read" {
		t.Fatalf("launch permission=%q", decoded.App.LaunchPermission)
	}
}

func TestCoreStylePermissionIdentifiersAreValidInNAR(t *testing.T) {
	app := sampleApp()
	app.Permissions = append(app.Permissions, "nelvi.serviceAccounts.manage")
	app.App.LaunchPermission = "nelvi.serviceAccounts.manage"
	if _, err := Encode(app); err != nil {
		t.Fatalf("core permission identifier must be valid in NAR v1: %v", err)
	}
}

// Guest support belongs to signed, canonical NAR bytes. An absent declaration
// is denied by default and cannot be inferred from ordinary permissions.
func TestGuestAccessCanonicalRoundTrip(t *testing.T) {
	doc := sampleApp()
	if doc.App.GuestAccess {
		t.Fatal("guest mode unexpectedly enabled")
	}
	doc.App.GuestAccess = true
	encoded, err := Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(encoded, []byte("guestAccess")) {
		t.Fatal("guest declaration missing from canonical CBOR payload")
	}
	decoded, err := Decode(encoded)
	if err != nil || !decoded.App.GuestAccess {
		t.Fatalf("guest declaration lost: %v", err)
	}
	decoded.App.GuestAccess = false
	encodedOff, err := Encode(decoded)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encodedOff, []byte("guestAccess")) {
		t.Fatal("false value changed legacy canonical encoding")
	}
}

// Explicit app execution targets are signed. Absence preserves the exact
// canonical legacy NAR bytes and pre-existing app compatibility.
func TestSignedAppTargetWorlds(t *testing.T) {
	legacy := sampleApp()
	legacyBytes, err := Encode(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(legacyBytes, []byte("targets")) {
		t.Fatal("legacy NAR suddenly declares targets")
	}
	for _, target := range []string{"workspace", "compose"} {
		app := sampleApp()
		app.App.Targets = []string{target}
		_, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		if err := Sign(app, private, "target-test"); err != nil {
			t.Fatal(err)
		}
		raw, err := Encode(app)
		if err != nil {
			t.Fatal(err)
		}
		loaded, err := Decode(raw)
		if err != nil || len(loaded.App.Targets) != 1 || loaded.App.Targets[0] != target {
			t.Fatalf("signed target lost: %v", err)
		}
		loaded.App.Targets[0] = map[string]string{"workspace": "compose", "compose": "workspace"}[target]
		if err := Verify(loaded); err == nil {
			t.Fatal("signed target was modifiable without resigning")
		}
	}
	for _, bad := range [][]string{{"web"}, {"compose", "compose"}, {"workspace", "compose", "workspace"}} {
		app := sampleApp()
		app.App.Targets = bad
		if _, err := Encode(app); err == nil {
			t.Fatalf("invalid targets %v accepted", bad)
		}
	}
	a := sampleApp()
	a.App.Targets = []string{"compose", "workspace"}
	b := sampleApp()
	b.App.Targets = []string{"workspace", "compose"}
	ar, aerr := Encode(a)
	br, berr := Encode(b)
	if aerr != nil || berr != nil || !bytes.Equal(ar, br) {
		t.Fatal("targets order changes canonical bytes")
	}
}

func TestContainerServiceConfigurationAndSecretsRoundTrip(t *testing.T) {
	service := NewDocument(FormatService, "com.example.mailer", "1.0.0", "Mailer")
	service.Resources = []Resource{NewResource("service.main", "binary", "application/octet-stream", []byte("test-binary"))}
	service.Service = &ServiceSpec{
		Execution: "container", Runtime: "binary", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always",
		Container: &ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", Files: []ServiceContainerFile{{Resource: "service.main", Path: "service", Executable: true}}, Healthcheck: &ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}},
		Configuration: []ServiceConfigField{
			{Key: "smtp.host", Type: "string", Description: "SMTP server", Required: true, MaxLength: 255},
			{Key: "port", Type: "integer", Default: uint64(587)},
			{Key: "encryption", Type: "string", Default: "starttls", Enum: []string{"starttls", "tls"}},
		},
		Secrets: []ServiceSecret{{ID: "smtp.password", Description: "SMTP password", Required: true}},
	}
	raw, err := Encode(service)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded.Service.Configuration) != 3 || len(decoded.Service.Secrets) != 1 || decoded.Service.Secrets[0].ID != "smtp.password" {
		t.Fatalf("unexpected config/secret contract: %#v", decoded.Service)
	}
	canonical, err := Encode(decoded)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, canonical) {
		t.Fatal("service config/secret canonical encoding changed after round-trip")
	}
}

func TestValidateServiceConfiguration(t *testing.T) {
	fields := []ServiceConfigField{
		{Key: "host", Type: "string", Required: true, MaxLength: 128},
		{Key: "port", Type: "integer", Default: uint64(587)},
		{Key: "mode", Type: "string", Default: "starttls", Enum: []string{"starttls", "tls"}},
		{Key: "enabled", Type: "boolean", Default: true},
	}
	got, err := ValidateServiceConfiguration(fields, map[string]any{"host": "smtp.example.test", "port": float64(465)})
	if err != nil {
		t.Fatal(err)
	}
	if got["host"] != "smtp.example.test" || got["port"] != int64(465) || got["mode"] != "starttls" || got["enabled"] != true {
		t.Fatalf("unexpected normalized config: %#v", got)
	}
	for _, input := range []map[string]any{
		{"port": float64(465)},
		{"host": "smtp.example.test", "unknown": true},
		{"host": "smtp.example.test", "port": float64(465.5)},
		{"host": "smtp.example.test", "mode": "plain"},
	} {
		if _, err := ValidateServiceConfiguration(fields, input); err == nil {
			t.Fatalf("invalid config was accepted: %#v", input)
		}
	}
}

func TestServiceManifestRejectsInvalidSecretAndConfigDeclarations(t *testing.T) {
	base := func() *Document {
		doc := NewDocument(FormatService, "com.example.mailer", "1.0.0", "Mailer")
		doc.Resources = []Resource{NewResource("service.main", "binary", "application/octet-stream", []byte("test"))}
		doc.Service = &ServiceSpec{Execution: "container", Runtime: "binary", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always",
			Container: &ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", Files: []ServiceContainerFile{{Resource: "service.main", Path: "service", Executable: true}}, Healthcheck: &ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}}}
		return doc
	}
	invalid := base()
	invalid.Service.Configuration = []ServiceConfigField{{Key: "host", Type: "password"}}
	if _, err := Encode(invalid); err == nil {
		t.Fatal("unsupported configuration type was accepted")
	}
	invalid = base()
	invalid.Service.Configuration = []ServiceConfigField{{Key: "smtp.password", Type: "string"}}
	if _, err := Encode(invalid); err == nil {
		t.Fatal("sensitive configuration key was accepted instead of a secret alias")
	}
	invalid = base()
	invalid.Service.Secrets = []ServiceSecret{{ID: "smtp-password"}, {ID: "smtp-password"}}
	if _, err := Encode(invalid); err == nil {
		t.Fatal("duplicate secret alias was accepted")
	}
	invalid = base()
	invalid.Service.Secrets = []ServiceSecret{{ID: "smtp.password"}}
	invalid.Service.Execution = "callback"
	if _, err := Encode(invalid); err == nil {
		t.Fatal("callback service secret declaration was accepted")
	}
}

func TestBundleValidatesEmbeddedServiceToServiceDependencies(t *testing.T) {
	permission := "com.example.store.invoke"
	caller := NewDocument(FormatService, "com.example.worker", "1.0.0", "Worker")
	caller.Permissions = []string{"nelvi.services.invoke", permission}
	caller.Resources = []Resource{NewResource("service.main", "binary", "application/octet-stream", []byte("worker"))}
	caller.Service = &ServiceSpec{Execution: "container", Runtime: "binary", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always",
		Container:           &ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", APIPort: 7071, Files: []ServiceContainerFile{{Resource: "service.main", Path: "service", Executable: true}}, Healthcheck: &ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}},
		ServiceDependencies: []ServiceDependency{{ServiceID: "com.example.store", Version: "1.0.0", Methods: []string{"put"}}}}
	callerRaw, err := Encode(caller)
	if err != nil {
		t.Fatal(err)
	}
	target := NewDocument(FormatService, "com.example.store", "1.0.0", "Store")
	target.Permissions = []string{permission}
	target.Resources = []Resource{NewResource("service.main", "binary", "application/octet-stream", []byte("store"))}
	target.Service = &ServiceSpec{Execution: "container", Runtime: "binary", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always",
		Container:  &ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", APIPort: 7072, Files: []ServiceContainerFile{{Resource: "service.main", Path: "service", Executable: true}}, Healthcheck: &ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}},
		APIMethods: []ServiceAPIMethod{{ID: "put", Permission: permission}}}
	targetRaw, err := Encode(target)
	if err != nil {
		t.Fatal(err)
	}
	component := func(kind, id string, raw []byte) EmbeddedComponent {
		sum := sha256.Sum256(raw)
		return EmbeddedComponent{Kind: kind, ID: id, SHA256: append([]byte(nil), sum[:]...), Artifact: append([]byte(nil), raw...)}
	}
	bundle := NewDocument(FormatBundle, "com.example.services", "1.0.0", "Services")
	bundle.Bundle = &BundleSpec{Components: []EmbeddedComponent{component("service", caller.ID, callerRaw), component("service", target.ID, targetRaw)}}
	if _, err := Encode(bundle); err != nil {
		t.Fatalf("valid service-to-service dependency rejected: %v", err)
	}

	badCaller := *caller
	badCallerServiceSpec := *caller.Service
	badCaller.Service = &badCallerServiceSpec
	badCaller.Service.ServiceDependencies = []ServiceDependency{{ServiceID: target.ID, Methods: []string{"missing"}}}
	badCallerRaw, err := Encode(&badCaller)
	if err != nil {
		t.Fatal(err)
	}
	bundle.Bundle.Components[0] = component("service", badCaller.ID, badCallerRaw)
	if _, err := Encode(bundle); err == nil {
		t.Fatal("bundle accepted a service dependency method not exposed by target")
	}
}

func TestOAuthIntegrationsUseCanonicalManifest(t *testing.T) {
	app := sampleApp()
	app.Permissions = append(app.Permissions, "nelvi.oauth2.connect")
	app.App.OAuthIntegrations = []OAuthIntegration{{Provider: "example", Scopes: []string{"files.read"}}}
	raw, err := Encode(app)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	item := decoded.App.OAuthIntegrations[0]
	if item.Provider != "example" || len(item.Scopes) != 1 || item.Scopes[0] != "files.read" {
		t.Fatalf("declaration changed: %+v", item)
	}
	app.App.LaunchPermission = "nelvi.oauth2.connect"
	if _, err := Encode(app); err == nil {
		t.Fatal("OAuth permission accepted as launch permission")
	}
	app.App.LaunchPermission = ""
	app.App.OAuthIntegrations[0].Scopes = []string{"read write"}
	if _, err := Encode(app); err == nil {
		t.Fatal("invalid combined scope accepted")
	}
}
