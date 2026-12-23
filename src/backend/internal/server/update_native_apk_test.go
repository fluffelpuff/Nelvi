package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"strings"
	"testing"
	"time"

	"nelvi/internal/buildinfo"
	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/store"
)

func TestFinalizingAPKMigrationAuthority(t *testing.T) {
	ctx := context.Background()
	s, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), EventReplayCapacity: 32, NativeInstalledProviderEnabled: true}, testStore(t))
	if err != nil {
		t.Fatal(err)
	}
	doc := nar.NewDocument(nar.FormatApp, "org.example.apk", "1.0.0", "APK")
	doc.Metadata.Publisher = "Publisher"
	doc.Permissions = []string{doc.ID + ".launch", "nelvi.runtime.use"}
	doc.App = &nar.AppSpec{Type: nar.AppTypeNativeLinux, Native: &nar.NativeAppSpec{CPUMilli: 500, MemoryMiB: 512, PIDs: 128, Network: "none", Persistence: "none"}, NativeInstall: &nar.NativeInstallSpec{BaseContract: nar.NativeRuntimeContractV2, Distribution: "alpine:3.22", Repositories: []string{"main"}, Packages: []string{"busybox"}, Launcher: []string{"/usr/bin/example"}}, Targets: []string{"workspace"}, LaunchPermission: doc.Permissions[0], Windows: []nar.WindowDefinition{{ID: "main", Title: "APK", Initial: true}}}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err = nar.Sign(doc, key, "key"); err != nil {
		t.Fatal(err)
	}
	raw, err := nar.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := narstore.InspectArtifact("native.napp", raw)
	if err != nil {
		t.Fatal(err)
	}
	plan := []byte(fmt.Sprintf(`{"schema":"nelvi.host-runtime-plan/v1","instance":"test","release":%q,"nativeRuntimeContract":"nelvi.native-runtime/v2"}`, runningReleaseArtifact()))
	providerID := selectedNativeV2Provider(plan)
	receipt := nar.NativeAPKPublication{AppID: doc.ID, ArtifactSHA256: preview.SHA256, RevisionSHA256: strings.Repeat("a", 64), RootSHA256: strings.Repeat("b", 64), ProviderID: providerID}
	empty := ""
	inst, err := s.narStore.InstallManualWithNativePublications(ctx, "native.napp", raw, false, &empty, nil, []nar.NativeAPKPublication{receipt})
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := s.finalizingAPKTargetsForPlan(plan)
	if err != nil || len(tasks) != 1 || *tasks[0].APK != receipt || tasks[0].InstallationSHA256 != inst.SHA256 {
		t.Fatal(tasks, err)
	}
	if got, err := s.finalizingAPKTargetsForPlan([]byte(`{"schema":"nelvi.host-runtime-plan/v1","instance":"test","nativeRuntimeDisabled":true}`)); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	s.runtime = runtimeprovider.NewLocal()
	provider, err := s.runtime.RegisterProvider(ctx, runtimeprovider.Provider{ID: providerID, NodeID: "test-node", Kind: "native-linux", Version: buildinfo.Version, Endpoint: runtimeprovider.ManagedNativeEndpoint, Capabilities: installedNativeCapabilities(), State: runtimeprovider.ProviderOnline, Metadata: map[string]any{"managedNative": true, "nativeRuntimeContract": runtimeprovider.NativeRuntimeV2Contract, "nativeBootId": "11111111-1111-1111-1111-111111111111", "nativeControllerId": "controller-" + strings.Repeat("a", 24)}})
	if err != nil {
		t.Fatal(err)
	}
	const op = "12345678-1234-4234-8234-123456789abc"
	intent := finalizingIntent{OperationID: op, Reference: tasks[0].Reference, ProviderID: providerID, APK: true}
	job, _, err := s.jobs.Enqueue(ctx, store.EnqueueJobInput{OrganizationID: store.DefaultOrganizationID, Type: finalizingJobType, OwnerID: finalizingOwner, CommandID: "update.native.refresh", Payload: intent, MaxAttempts: 3, TimeoutMs: 900000}, store.MutationMeta{OrganizationID: store.DefaultOrganizationID, Scope: finalizingOwner, Key: "native-migration-test", Operation: "update.native.refresh", Fingerprint: "test", IdempotencyTTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	job, ok, err := s.jobs.ClaimID(ctx, job.ID, time.Now().UTC(), "worker-test", time.Minute)
	if err != nil || !ok {
		t.Fatal(job, err)
	}
	proof := runtimeprovider.NativeAPKInstallProof{JobID: job.ID, Attempt: job.Attempts, LeaseOwner: job.LeaseOwner, ProviderID: providerID, Generation: runtimeprovider.NativeProviderLifecycle(provider), AppID: doc.ID, ArtifactSHA256: preview.SHA256, Migration: &receipt}
	if _, err = s.nativeAPKMigrationDeclarationForPlan(ctx, proof, plan); err == nil {
		t.Fatal("unbound job authorized")
	}
	tasks[0].JobID = job.ID
	marker := pendingCoreUpdate{ID: op, TargetRelease: runningReleaseArtifact(), Finalization: &updateFinalization{Release: buildinfo.Version, Planned: true, Tasks: tasks}}
	if err = s.writePendingUpdate(marker); err != nil {
		t.Fatal(err)
	}
	d, err := s.nativeAPKMigrationDeclarationForPlan(ctx, proof, plan)
	if err != nil || d.AppID != doc.ID || d.ArtifactSHA256 != preview.SHA256 {
		t.Fatal(d, err)
	}
	for _, mutate := range []func(*runtimeprovider.NativeAPKInstallProof){func(p *runtimeprovider.NativeAPKInstallProof) { p.Attempt++ }, func(p *runtimeprovider.NativeAPKInstallProof) { p.LeaseOwner = "other" }, func(p *runtimeprovider.NativeAPKInstallProof) {
		r := *p.Migration
		r.RootSHA256 = strings.Repeat("c", 64)
		p.Migration = &r
	}, func(p *runtimeprovider.NativeAPKInstallProof) {
		p.Generation.ControllerID = "controller-" + strings.Repeat("b", 24)
	}} {
		bad := proof
		mutate(&bad)
		if _, err = s.nativeAPKMigrationDeclarationForPlan(ctx, bad, plan); err == nil {
			t.Fatal("invalid migration authorization accepted")
		}
	}
	marker.Completed = true
	if err = s.writePendingUpdate(marker); err != nil {
		t.Fatal(err)
	}
	if _, err = s.nativeAPKMigrationDeclarationForPlan(ctx, proof, plan); err == nil {
		t.Fatal("completed update authorized migration")
	}
}
