package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestP8ProfileIdentityAndMapping(t *testing.T) {
	l, r := lifecycleFixture(t)
	r.Mapping = Mapping{Base: 65536}
	p := profileOwner{"org-a", "user-a", "firefox"}
	if err := prepareProfile(l.root, p, r.Mapping); err != nil {
		t.Fatal(err)
	}
	rec, err := readProfile(l.root, p.key())
	if err != nil || rec.Mapping != r.Mapping || rec.Owner != p {
		t.Fatal(rec, err)
	}
	data := filepath.Join(profileDir(l.root, p), "data", "saved")
	if err = os.WriteFile(data, []byte("persistent"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = prepareProfile(l.root, p, r.Mapping); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(data); err != nil || string(b) != "persistent" {
		t.Fatal(string(b), err)
	}
	if err = prepareProfile(l.root, p, Mapping{Base: r.Mapping.Base + 65536}); err == nil {
		t.Fatal("changed mapping accepted")
	}
	m := Manager{lifecycle: l}
	reserved, err := m.sessionReservations(r.Status.Binding.Session, nil)
	if err != nil || checkMapping(r.Mapping, reserved) == nil {
		t.Fatal("persistent mapping reused", err)
	}
	reserved, err = m.sessionReservations(r.Status.Binding.Session, nil, p.key())
	if err != nil || checkMapping(r.Mapping, reserved) != nil {
		t.Fatal("own mapping not reusable", err)
	}
	r.Provider = &ProviderIdentity{OrganizationID: p.Organization, UserID: p.User, AppID: p.App}
	r.PersistentProfile = true
	if err = l.flushProfile(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(filepath.Dir(data), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err = profileInventory(l.root); err == nil {
		t.Fatal("tampered profile accepted")
	}
}

func TestP8InterruptedEmptyProfileStage(t *testing.T) {
	l, r := lifecycleFixture(t)
	r.Mapping = Mapping{Base: 65536}
	r.Provider = &ProviderIdentity{OrganizationID: "org-a", UserID: "user-a", AppID: "firefox"}
	r.PersistentProfile = true
	stage := filepath.Join(l.root, "profiles", ".pending-"+profileOwnerFor(r.Provider).key())
	if err := os.MkdirAll(filepath.Join(stage, "data"), 0700); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(stage, "data", "unexpected")
	if err := os.WriteFile(f, []byte("retain"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.flushProfile(context.Background(), r); err == nil {
		t.Fatal("unknown data removed")
	}
	if _, err := os.Stat(f); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(f); err != nil {
		t.Fatal(err)
	}
	if err := l.flushProfile(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Fatal("empty stage not reconciled", err)
	}
}

func TestOfflineProfileEvidencePreservesCanonicalIdentity(t *testing.T) {
	l, _ := lifecycleFixture(t)
	if err := os.Chmod(l.root, 0700); err != nil {
		t.Fatal(err)
	}
	first, err := offlineProfileEvidence(l.root)
	if err != nil || first.Count != 0 || !digest.MatchString(first.Digest) {
		t.Fatal(first, err)
	}
	p := profileOwner{"org-a", "user-a", "firefox"}
	if err = prepareProfile(l.root, p, Mapping{Base: 65536}); err != nil {
		t.Fatal(err)
	}
	second, err := offlineProfileEvidence(l.root)
	if err != nil || second.Count != 1 || second.Digest == first.Digest {
		t.Fatal(second, err)
	}
	data := filepath.Join(profileDir(l.root, p), "data")
	if err = os.WriteFile(filepath.Join(data, "saved"), []byte("user data"), 0600); err != nil {
		t.Fatal(err)
	}
	third, err := offlineProfileEvidence(l.root)
	if err != nil || second != third {
		t.Fatal(third, err)
	}
	if err = os.Rename(data, data+".original"); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(data, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Chown(data, 65536+65532, 65536+65532); err != nil {
		t.Fatal(err)
	}
	if _, err = offlineProfileEvidence(l.root); err == nil {
		t.Fatal("replaced data inode accepted")
	}
	if b, err := os.ReadFile(filepath.Join(data+".original", "saved")); err != nil || string(b) != "user data" {
		t.Fatal(string(b), err)
	}
}

func TestOfflineProfileEvidenceFreshAndUnknownData(t *testing.T) {
	if os.Geteuid() != 0 || os.Getegid() != 0 {
		t.Skip("manager-owned filesystem tests require root")
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	p, err := offlineProfileEvidence(root)
	if err != nil || p.Count != 0 {
		t.Fatal(p, err)
	}
	if err := os.Mkdir(filepath.Join(root, "unknown"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := offlineProfileEvidence(root); err == nil {
		t.Fatal("unknown nonempty storage treated as fresh")
	}
}
