package instances

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrepareCanonicalLayoutAndNoReuse(t *testing.T) {
	root := t.TempDir()
	reg := Registry{Home: filepath.Join(root, "nelvi")}
	v, err := reg.Prepare("example", "dind")
	if err != nil {
		t.Fatal(err)
	}
	if v.Schema != "nelvi.host-instance/v1" || v.Status != "prepared" || v.Engine != "dind" || v.ActiveRelease != nil {
		t.Fatalf("invalid initial record: %+v", v)
	}
	if _, err := reg.Prepare("example", "dind"); err == nil {
		t.Fatal("duplicate instance accepted")
	}
	data, err := os.ReadFile(filepath.Join(reg.Home, "instances", "example", "config", "instance.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 {
		t.Fatal("empty record")
	}
	st, err := os.Stat(filepath.Join(reg.Home, "instances", "example", "config", "instance.json"))
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("instance metadata not private: %v %v", st, err)
	}
	for _, rel := range []string{"data", "maintenance", "runtime", "artifacts/napp", "inbox/apps"} {
		if st, err := os.Stat(filepath.Join(reg.Home, "instances", "example", rel)); err != nil || !st.IsDir() {
			t.Fatalf("missing %s: %v", rel, err)
		}
	}
}

func TestPrepareRejectsUnsafePathsAndEngine(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(root, "outside")
	if err := os.Mkdir(outside, 0700); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	if err := os.Symlink(outside, home); err != nil {
		t.Fatal(err)
	}
	if _, err := (Registry{Home: home}).Prepare("safe", "dind"); err == nil {
		t.Fatal("symlink path accepted")
	}
	if _, err := (Registry{Home: outside}).Prepare("safe", "arbitrary"); err == nil {
		t.Fatal("unknown engine accepted")
	}
	if _, err := (Registry{Home: outside}).Prepare("../escape", "dind"); err == nil {
		t.Fatal("path traversal accepted")
	}
}

func TestPrepareConcurrentRequestsPreserveOneCanonicalRecord(t *testing.T) {
	home := filepath.Join(t.TempDir(), "nelvi")
	reg := Registry{Home: home}
	results := make(chan error, 12)
	for n := 0; n < 12; n++ {
		go func() { _, err := reg.Prepare("simultaneous", "dind"); results <- err }()
	}
	success := 0
	for n := 0; n < 12; n++ {
		if err := <-results; err == nil {
			success++
		}
	}
	if success != 1 {
		t.Fatalf("expected exactly one successful registration, got %d", success)
	}
	if _, err := reg.Read("simultaneous"); err != nil {
		t.Fatalf("canonical record corrupted: %v", err)
	}
}

func TestDirectRegistryRejectedWithoutCreatingHome(t *testing.T) {
	home := filepath.Join(t.TempDir(), "nelvi")
	if _, err := (Registry{Home: home}).Prepare("direct", "docker"); err == nil {
		t.Fatal("direct instance accepted")
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatal("rejected mode created home")
	}
}
