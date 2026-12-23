package narstore

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"nelvi/internal/nar"
	"strings"
	"testing"
)

func TestNativeImageApprovalAndReferencesPersist(t *testing.T) {
	root := t.TempDir()
	s, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	ref := "registry.example/app@sha256:" + strings.Repeat("a", 64)
	id := "sha256:" + strings.Repeat("b", 64)
	r := NativeImageRecord{Reference: ref, ImageID: id, ArtifactSHA256: strings.Repeat("c", 64), Publisher: "Publisher", RepositoryID: "repo", KeyFingerprint: strings.Repeat("d", 64)}
	if err = s.ApproveNativeImage(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if err = s.SetNativeImageStatus(context.Background(), ref, id, "ready"); err != nil {
		t.Fatal(err)
	}
	s, err = New(root)
	if err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.NativeImageApproval(ref)
	if err != nil || !ok || got.Status != "ready" || got.ImageID != id {
		t.Fatal(got, ok, err)
	}
	conflict := r
	conflict.ImageID = "sha256:" + strings.Repeat("f", 64)
	if err = s.ApproveNativeImage(context.Background(), conflict); err == nil {
		t.Fatal("conflicting identity overwritten")
	}
	d := nar.NewDocument(nar.FormatApp, "org.example.image", "1.0.0", "Image")
	d.Permissions = []string{d.ID + ".launch", "nelvi.runtime.use"}
	d.App = &nar.AppSpec{Type: nar.AppTypeNativeLinux, Native: &nar.NativeAppSpec{Image: ref, ImageID: id, CPUMilli: 1000, MemoryMiB: 1024, PIDs: 256, Network: "none", Persistence: "none"}, Targets: []string{"workspace"}, LaunchPermission: d.Permissions[0], Windows: []nar.WindowDefinition{{ID: "main", Title: "Image", Initial: true}}}
	raw, err := nar.Encode(d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.InstallArtifact("app.napp", raw); err != nil {
		t.Fatal(err)
	}
	d.Version = "1.0.1"
	d.App.Native.Image = "registry.example/app@sha256:" + strings.Repeat("e", 64)
	d.App.Native.ImageID = ""
	raw, err = nar.Encode(d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.InstallArtifact("app.napp", raw); err != nil {
		t.Fatal(err)
	}
	records, refs, err := s.NativeImageInventory()
	if err != nil || len(records) != 1 || len(refs) != 2 {
		t.Fatal(records, refs, err)
	}
	if refs[0].Rollback || !refs[1].Rollback || refs[1].Reference != ref {
		t.Fatal("rollback reference missing", refs)
	}
}

func TestNativeImageGroupsKeepAliasesAndUnknownReferences(t *testing.T) {
	id := "sha256:" + strings.Repeat("a", 64)
	records := []NativeImageRecord{{Reference: "a", ImageID: id}, {Reference: "b", ImageID: id}}
	refs := []NativeImageReference{{Reference: "a", ImageID: id}, {Reference: "b", Rollback: true}, {Reference: "unknown"}, {Reference: "a", Pending: true}}
	groups, unknown, err := GroupNativeImageReferences(records, refs, map[string]uint64{"b": 2, "other": 1})
	if err != nil || len(groups) != 1 || groups[0].PackageReferences != 2 || groups[0].PendingReferences != 1 || groups[0].SessionReferences != 2 || len(groups[0].References) != 2 || strings.Join(unknown, ",") != "other,unknown" {
		t.Fatal(groups, unknown, err)
	}
	refs[1].ImageID = "sha256:" + strings.Repeat("b", 64)
	if _, _, err := GroupNativeImageReferences(records, refs, nil); err == nil {
		t.Fatal("conflicting reference accepted")
	}
}

func TestNativeBuildRefreshPreservesSignedArtifact(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	recipe := nar.NativeBuildRecipe{BaseContract: nar.NativeRuntimeContractV1, Snapshot: "20261126T000000Z", Packages: []string{"firefox-esr"}, Launcher: []byte("#!/bin/bash\nexec firefox-esr\n")}
	res, ref, err := nar.NativeBuildResource(recipe)
	if err != nil {
		t.Fatal(err)
	}
	d := nar.NewDocument(nar.FormatApp, "org.example.refresh", "1.0.0", "Refresh")
	d.Metadata.Publisher = "Publisher"
	d.Permissions = []string{d.ID + ".launch", "nelvi.runtime.use"}
	d.App = &nar.AppSpec{Type: nar.AppTypeNativeLinux, Native: &nar.NativeAppSpec{Image: ref, CPUMilli: 1000, MemoryMiB: 1024, PIDs: 256, Network: "none", Persistence: "none"}, Targets: []string{"workspace"}, LaunchPermission: d.Permissions[0], Windows: []nar.WindowDefinition{{ID: "main", Title: "Refresh", Initial: true}}}
	d.Resources = []nar.Resource{res}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err = nar.Sign(d, key, "key"); err != nil {
		t.Fatal(err)
	}
	raw, err := nar.Encode(d)
	if err != nil {
		t.Fatal(err)
	}
	oldID := "sha256:" + strings.Repeat("a", 64)
	newID := "sha256:" + strings.Repeat("b", 64)
	base := "sha256:" + strings.Repeat("c", 64)
	if err = s.ApproveNativeImage(context.Background(), NativeImageRecord{Reference: ref, ImageID: oldID, ArtifactSHA256: hashHex(raw), Publisher: "Publisher", RepositoryID: "repo", KeyFingerprint: strings.Repeat("d", 64)}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.InstallArtifact("app.napp", raw); err != nil {
		t.Fatal(err)
	}
	old, ok, err := s.NativeImageApproval(ref)
	if err != nil || !ok {
		t.Fatal(old, ok, err)
	}
	p, original, err := s.NativeBuildRefreshArtifact(old)
	if err != nil || !p.Signed || !bytes.Equal(raw, original) {
		t.Fatal(p.Signed, err)
	}
	if err = s.RefreshNativeBuildApproval(context.Background(), old, newID, ""); err == nil {
		t.Fatal("missing base accepted")
	}
	if err = s.RefreshNativeBuildApproval(context.Background(), old, newID, base); err != nil {
		t.Fatal(err)
	}
	if err = s.RefreshNativeBuildApproval(context.Background(), old, oldID, base); err == nil {
		t.Fatal("stale approval overwritten")
	}
	next, ok, err := s.NativeImageApproval(ref)
	if err != nil || !ok || next.ImageID != newID || next.BaseImageID != base || next.ArtifactSHA256 != old.ArtifactSHA256 {
		t.Fatal(next, ok, err)
	}
	_, original, err = s.NativeBuildRefreshArtifact(next)
	if err != nil || !bytes.Equal(raw, original) {
		t.Fatal(err)
	}
}

func TestNativeInstallV2CannotCommitThroughImageStore(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := nar.NewDocument(nar.FormatApp, "org.example.apk", "1.0.0", "APK")
	d.Permissions = []string{d.ID + ".launch", "nelvi.runtime.use"}
	d.App = &nar.AppSpec{Type: nar.AppTypeNativeLinux, Native: &nar.NativeAppSpec{CPUMilli: 500, MemoryMiB: 512, PIDs: 128, Network: "none", Persistence: "none"}, NativeInstall: &nar.NativeInstallSpec{BaseContract: nar.NativeRuntimeContractV2, Distribution: "alpine:3.22", Repositories: []string{"main"}, Packages: []string{"busybox"}, Launcher: []string{"/usr/bin/example"}}, Targets: []string{"workspace"}, LaunchPermission: d.Permissions[0], Windows: []nar.WindowDefinition{{ID: "main", Title: "APK", Initial: true}}}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err = nar.Sign(d, key, "test"); err != nil {
		t.Fatal(err)
	}
	raw, err := nar.Encode(d)
	if err != nil {
		t.Fatal(err)
	}
	p, err := InspectArtifact("app.napp", raw)
	if err != nil || !p.NativeInstallV2 || len(p.NativeImages) != 0 {
		t.Fatal(p, err)
	}
	if len(p.NativeInstallDeclarations) != 1 || p.NativeInstallDeclarations[0].AppID != d.ID || p.NativeInstallDeclarations[0].ArtifactSHA256 != p.SHA256 || p.NativeInstallDeclarations[0].Install.Packages[0] != "busybox" {
		t.Fatal("missing signed APK declaration", p.NativeInstallDeclarations)
	}
	stage := strings.Repeat("a", 64)
	if _, err := s.StageNativeInstallArtifact(context.Background(), stage, raw); err != nil {
		t.Fatal(err)
	}
	if _, got, err := s.ReadNativeInstallArtifact(stage, p.SHA256); err != nil || !bytes.Equal(got, raw) {
		t.Fatal("signed v2 stage changed", err)
	}
	if _, _, err := s.ReadNativeInstallArtifact(stage, strings.Repeat("b", 64)); err == nil {
		t.Fatal("wrong digest accepted")
	}
	if _, refs, err := s.NativeImageInventory(); err != nil || len(refs) != 0 {
		t.Fatal("v2 stage created an image reference", refs, err)
	}
	if _, err = s.InstallArtifact("app.napp", raw); err == nil || !strings.Contains(err.Error(), "v2 revision preparation unavailable") {
		t.Fatal("v2 was not blocked", err)
	}
	receipt := nar.NativeAPKPublication{AppID: d.ID, ArtifactSHA256: p.SHA256, RevisionSHA256: strings.Repeat("c", 64), RootSHA256: strings.Repeat("d", 64), ProviderID: "native-managed-test"}
	var empty string
	wrong := receipt
	wrong.ArtifactSHA256 = strings.Repeat("e", 64)
	for _, receipts := range [][]nar.NativeAPKPublication{{wrong}, {receipt, receipt}} {
		if _, err = s.InstallManualWithNativePublications(context.Background(), "app.napp", raw, false, &empty, nil, receipts); err == nil {
			t.Fatal("mismatched publication accepted")
		}
	}
	if _, err = s.InstallManualWithNativePublications(context.Background(), "app.napp", raw, false, nil, nil, []nar.NativeAPKPublication{receipt}); err == nil {
		t.Fatal("missing current precondition accepted")
	}
	if _, err = s.InstallManualWithNativePublications(context.Background(), "app.napp", raw, false, &empty, func(Installation) error { return errors.New("assignment denied") }, []nar.NativeAPKPublication{receipt}); err == nil {
		t.Fatal("finalization failure ignored")
	}
	if _, present, err := s.Get(d.ID); err != nil || present {
		t.Fatal("failed finalization published a revision", err)
	}
	item, err := s.InstallManualWithNativePublications(context.Background(), "app.napp", raw, false, &empty, nil, []nar.NativeAPKPublication{receipt})
	if err != nil || item.Status == "broken" || len(item.NativeAPKPublications) != 1 || item.NativeAPKPublications[0] != receipt {
		t.Fatal("publication was not committed", item, err)
	}
	ctx := context.Background()
	baseline, present, err := s.Get(item.ID)
	if err != nil || !present {
		t.Fatal(baseline, err)
	}
	declaration, err := s.NativeAPKMigrationDeclaration(item.ID, item.SHA256, receipt)
	if err != nil || declaration.AppID != receipt.AppID || declaration.ArtifactSHA256 != receipt.ArtifactSHA256 {
		t.Fatal(declaration, err)
	}
	updated := receipt
	updated.RevisionSHA256 = strings.Repeat("f", 64)
	updated.RootSHA256 = strings.Repeat("1", 64)
	if err = s.MigrateNativeAPKPublication(ctx, item.ID, strings.Repeat("2", 64), receipt, updated); err == nil {
		t.Fatal("wrong installation accepted")
	}
	wrong = updated
	wrong.ProviderID = "foreign"
	if err = s.MigrateNativeAPKPublication(ctx, item.ID, item.SHA256, receipt, wrong); err == nil {
		t.Fatal("foreign provider accepted")
	}
	if err = s.MigrateNativeAPKPublication(ctx, item.ID, item.SHA256, receipt, updated); err != nil {
		t.Fatal(err)
	}
	if err = s.MigrateNativeAPKPublication(ctx, item.ID, item.SHA256, receipt, updated); err != nil {
		t.Fatal("replay failed", err)
	}
	got, ok, err := s.Get(item.ID)
	if err != nil || !ok || len(got.NativeAPKPublications) != 1 || got.NativeAPKPublications[0] != updated {
		t.Fatal(got, err)
	}
	if got.SHA256 != baseline.SHA256 || !got.InstalledAt.Equal(baseline.InstalledAt) || !got.UpdatedAt.Equal(baseline.UpdatedAt) || got.Enabled != baseline.Enabled {
		t.Fatal("migration changed installation metadata")
	}
	if _, err = s.NativeAPKMigrationDeclaration(item.ID, item.SHA256, receipt); err == nil {
		t.Fatal("obsolete receipt authorized")
	}
	if _, err = s.NativeAPKMigrationDeclaration(item.ID, item.SHA256, updated); err != nil {
		t.Fatal(err)
	}
	if err = s.VerifyRuntimeIntegrity(); err != nil {
		t.Fatal(err)
	}
	if err := s.ReleaseNativeInstallArtifact(context.Background(), stage); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ReadNativeInstallArtifact(stage, p.SHA256); err == nil {
		t.Fatal("released stage was still available")
	}
}
