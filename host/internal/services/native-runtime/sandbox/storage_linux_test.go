package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestPartitionResolution(t *testing.T) {
	root := t.TempDir()
	disk := filepath.Join(root, "vda")
	part := filepath.Join(disk, "vda1")
	for _, p := range []string{part, filepath.Join(disk, "slaves")} {
		if e := os.MkdirAll(p, 0700); e != nil {
			t.Fatal(e)
		}
	}
	for p, v := range map[string]string{filepath.Join(disk, "dev"): "254:0\n", filepath.Join(part, "dev"): "254:1\n", filepath.Join(part, "partition"): "1\n"} {
		if e := os.WriteFile(p, []byte(v), 0600); e != nil {
			t.Fatal(e)
		}
	}
	for id, p := range map[string]string{"254:0": disk, "254:1": part} {
		if e := os.Symlink(p, filepath.Join(root, id)); e != nil {
			t.Fatal(e)
		}
	}
	if got, e := resolveDevice("254:1", root); e != nil || got != "254:0" {
		t.Fatal(got, e)
	}
	if e := os.Mkdir(filepath.Join(disk, "slaves", "other"), 0700); e != nil {
		t.Fatal(e)
	}
	if _, e := resolveDevice("254:1", root); e == nil {
		t.Fatal("stacked accepted")
	}
}

func TestDelegation(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"cgroup.controllers", "cgroup.subtree_control"} {
		if e := os.WriteFile(filepath.Join(root, n), []byte("cpu memory pids io\n"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	if e := checkDelegation(root); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(root, "cgroup.subtree_control"), []byte("cpu memory pids"), 0600); e != nil {
		t.Fatal(e)
	}
	if checkDelegation(root) == nil {
		t.Fatal("missing io delegation accepted")
	}
}

func TestDirectGuestRootTargets(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "proc"), 0711); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(root, "proc"), 0711); err != nil {
		t.Fatal(err)
	}
	if err := prepareDirectGuestRootTargets(root); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"proc", "dev", "tmp", "sys"} {
		st, err := os.Lstat(filepath.Join(root, name))
		want := os.FileMode(0755)
		if name == "proc" {
			want = 0711
		}
		if err != nil || !st.IsDir() || st.Mode().Perm() != want {
			t.Fatalf("%s: %v %v", name, st, err)
		}
	}
	if err := prepareDirectGuestRootTargets(root); err != nil {
		t.Fatal(err)
	}
	if err := validateDirectRootTargets(root, false); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "sys")); err != nil {
		t.Fatal(err)
	}
	if err := validateDirectRootTargets(root, true); err != nil {
		t.Fatal(err)
	}
	if err := validateDirectRootTargets(root, false); err == nil || !strings.Contains(err.Error(), "NATIVE_DIRECT_ROOT_TARGET_SYS") {
		t.Fatalf("missing sys: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "sys")); !os.IsNotExist(err) {
		t.Fatalf("validation mutated root: %v", err)
	}
	if err := os.Remove(filepath.Join(root, "dev")); err != nil {
		t.Fatal(err)
	}
	if err := validateDirectRootTargets(root, true); err == nil {
		t.Fatal("worker accepted absent dev")
	}
	if _, err := os.Lstat(filepath.Join(root, "dev")); !os.IsNotExist(err) {
		t.Fatal("worker validation created dev")
	}
}

func TestDirectGuestRootTargetConflicts(t *testing.T) {
	for _, target := range []string{"proc", "dev", "tmp", "sys"} {
		for _, kind := range []string{"file", "symlink", "dangling", "fifo"} {
			t.Run(target+"/"+kind, func(t *testing.T) {
				root, outside := t.TempDir(), t.TempDir()
				p := filepath.Join(root, target)
				var err error
				switch kind {
				case "file":
					err = os.WriteFile(p, []byte("unchanged"), 0600)
				case "symlink":
					err = os.Symlink(outside, p)
				case "dangling":
					err = os.Symlink(filepath.Join(outside, "absent"), p)
				case "fifo":
					err = syscall.Mkfifo(p, 0600)
				}
				if err != nil {
					t.Fatal(err)
				}
				before, err := os.Lstat(p)
				if err != nil {
					t.Fatal(err)
				}
				err = prepareDirectGuestRootTargets(root)
				if err == nil || !strings.Contains(err.Error(), "NATIVE_DIRECT_ROOT_TARGET_"+strings.ToUpper(target)) {
					t.Fatalf("accepted conflict: %v", err)
				}
				after, err := os.Lstat(p)
				if err != nil || !os.SameFile(before, after) || before.Mode() != after.Mode() {
					t.Fatalf("replaced conflicting entry: %v", err)
				}
				if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
					t.Fatal("wrote outside overlay")
				}
			})
		}
	}
	outside := t.TempDir()
	root := filepath.Join(t.TempDir(), "root")
	if err := os.Symlink(outside, root); err != nil {
		t.Fatal(err)
	}
	if err := prepareDirectGuestRootTargets(root); err == nil {
		t.Fatal("accepted symlink root")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatal("wrote through root symlink")
	}
}
