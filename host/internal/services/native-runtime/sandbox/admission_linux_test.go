package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResourceAdmissionUsesFiniteSiblingBudgets(t *testing.T) {
	root := t.TempDir()
	put := func(name, value string) {
		t.Helper()
		p := filepath.Join(root, name)
		if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(p, []byte(value), 0600); e != nil {
			t.Fatal(e)
		}
	}
	put(managerGroup+"/memory.max", fmt.Sprint(managerMemoryBudget))
	peer := appsGroup + "/session-" + strings.Repeat("a", 24)
	put(peer+"/memory.max", fmt.Sprint(1<<30))
	raw := "MemTotal: 4194304 kB\nMemAvailable: 3145728 kB\n"
	read := func(p string) ([]byte, error) {
		if p == "/proc/meminfo" {
			return []byte(raw), nil
		}
		return os.ReadFile(p)
	}
	l := fixture().Limits
	l.Memory = 1 << 30
	if e := admitResourcesWith(root, l, read, os.ReadDir); e != nil {
		t.Fatal(e)
	}
	raw = "MemTotal: 4194304 kB\nMemAvailable: 2097152 kB\n"
	if e := admitResourcesWith(root, l, read, os.ReadDir); e == nil || e.Error() != "P3_RESOURCE_MEMORY_ADMISSION" {
		t.Fatal(e)
	}
	raw = "MemTotal: 4194304 kB\nMemAvailable: 3145728 kB\n"
	put(peer+"/memory.max", "max")
	if e := admitResourcesWith(root, l, read, os.ReadDir); e != nil {
		t.Fatal("unlimited Native App Container blocked worker admission", e)
	}
	put(peer+"/memory.max", fmt.Sprint(1<<30))
	raw += "MemAvailable: 3145728 kB\n"
	if e := admitResourcesWith(root, l, read, os.ReadDir); e == nil {
		t.Fatal("ambiguous memory evidence accepted")
	}
}
func TestAPKPhaseMemoryBudgets(t *testing.T) {
	r := fixture()
	r.Limits.Memory = 1 << 30
	p := apkInstallPreparation{resolveArgs: []string{"resolve"}, verifyArgs: []string{"verify"}, initArgs: []string{"init"}, solveArgs: []string{"solve"}, installArgs: []string{"install"}}
	for _, a := range [][]string{p.resolveArgs, p.verifyArgs, p.initArgs, p.solveArgs, p.installArgs} {
		want := int64(256 << 20)
		if a[0] == "install" {
			want = 1 << 30
		}
		got := apkPhaseResources(r, p, a)
		if got.Limits.Memory != want || got.Limits.CPUQuota != r.Limits.CPUQuota || got.Limits.Tasks != r.Limits.Tasks {
			t.Fatal(a, got.Limits)
		}
	}
	r.Limits.Memory = 128 << 20
	if got := apkPhaseResources(r, p, p.installArgs); got.Limits.Memory != r.Limits.Memory {
		t.Fatal("smaller approved limit widened")
	}
}

func TestNativeAppContainerNoMemoryAdmission(t *testing.T) {
	read := func(string) ([]byte, error) { t.Fatal("unexpected memory budget read"); return nil, nil }
	list := func(string) ([]os.DirEntry, error) { t.Fatal("unexpected sibling budget read"); return nil, nil }
	if err := admitResourcesWith("unused", Limits{Tasks: 256}, read, list); err != nil {
		t.Fatal(err)
	}
}
