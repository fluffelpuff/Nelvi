package sandbox

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestNativeAPKMigrationPinnedPlan(t *testing.T) {
	p := providerInstallFixture(t)
	for _, name := range apkRuntimeRoots(p.Plan.RequestedPackages) {
		found := false
		for _, pkg := range p.Plan.Packages {
			if pkg.Name == name {
				found = true
				break
			}
		}
		if !found {
			p.Plan.Packages = append(p.Plan.Packages, APKPackage{Name: name, Version: "1.0-r0", Repository: "main", Digest: strings.Repeat("a", 64)})
		}
	}
	id, err := p.Plan.RevisionID()
	if err != nil {
		t.Fatal(err)
	}
	rec := apkPublicationRecord{apkPublication: apkPublication{Version: 1, Revision: id, RootDigest: strings.Repeat("b", 64), Budget: p.Budget}, Plan: p.Plan}
	in := nativeAPKMigrationRequest{Receipt: nativeAPKMigrationReceipt{AppID: p.App, ArtifactSHA256: p.Artifact, RevisionSHA256: id, RootSHA256: rec.RootDigest, ProviderID: "native-managed-test"}, Job: p.Job, Base: p.Base, ApprovedKeys: p.ApprovedKeys, Limits: p.Limits, MaxInput: p.MaxInput, MaxDB: p.MaxDB, Budget: p.Budget}
	current, unchanged, err := nativeAPKMigrationPlan(rec, in)
	if err != nil || !unchanged || current.Revision != id {
		t.Fatal(current, unchanged, err)
	}
	in.Base = strings.Repeat("c", 64)
	next, unchanged, err := nativeAPKMigrationPlan(rec, in)
	if err != nil || unchanged || next.Revision == id {
		t.Fatal(next, unchanged, err)
	}
	want := p.Plan
	want.RuntimeBaseDigest = in.Base
	if !reflect.DeepEqual(want, next.Plan) || rec.Plan.RuntimeBaseDigest != p.Base {
		t.Fatal("migration changed pinned inputs or original plan")
	}
	for _, mutate := range []func(*nativeAPKMigrationRequest){
		func(v *nativeAPKMigrationRequest) { v.ApprovedKeys = nil },
		func(v *nativeAPKMigrationRequest) { v.Receipt.ArtifactSHA256 = strings.Repeat("d", 64) },
		func(v *nativeAPKMigrationRequest) { v.Receipt.RevisionSHA256 = strings.Repeat("d", 64) },
		func(v *nativeAPKMigrationRequest) { v.Receipt.RootSHA256 = strings.Repeat("d", 64) },
		func(v *nativeAPKMigrationRequest) { v.MaxInput = 0 },
	} {
		bad := in
		mutate(&bad)
		if _, _, err = nativeAPKMigrationPlan(rec, bad); err == nil {
			t.Fatal("untrusted migration accepted")
		}
	}
	// An incomplete target runtime package closure is never silently relabelled.
	rec.Plan.Packages = p.Plan.Packages[:2]
	if _, _, err = nativeAPKMigrationPlan(rec, in); err == nil {
		t.Fatal("incomplete target closure accepted")
	}
	var manager *Manager
	if _, err = manager.migrateNativeAPK(context.Background(), in); err == nil {
		t.Fatal("absent manager accepted")
	}
}
