package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testResourceAllocation(r Request) (Limits, error) {
	l := r.Limits
	l.Memory = 1 << 30
	l.CPUQuota = 100000
	l.CPUPeriod = 100000
	return l, nil
}

func TestAdaptiveAppAllocation(t *testing.T) {
	root := t.TempDir()
	put := func(path, value string) {
		t.Helper()
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put(managerGroup+"/memory.max", "536870912")
	if err := os.Mkdir(filepath.Join(root, appsGroup), 0700); err != nil {
		t.Fatal(err)
	}
	raw := "MemTotal: 8388608 kB\nMemAvailable: 6291456 kB\n"
	read := func(p string) ([]byte, error) {
		if p == "/proc/meminfo" {
			return []byte(raw), nil
		}
		return os.ReadFile(p)
	}
	r := fixture()
	r.Graphical = true
	l, e := allocateAppResourcesWith(r, root, 8, read, os.ReadDir)
	if e != nil || l.Memory != 3072<<20 || l.CPUQuota != 400000 || l.Tasks != r.Limits.Tasks || l.ReadBPS != r.Limits.ReadBPS {
		t.Fatal(l, e)
	}
	peer := appsGroup + "/session-" + strings.Repeat("b", 24)
	put(peer+"/memory.max", "3221225472")
	next, e := allocateAppResourcesWith(r, root, 2, read, os.ReadDir)
	if e != nil || next.Memory >= l.Memory || next.Memory < 1<<30 || next.CPUQuota != 100000 {
		t.Fatal(next, e)
	}
	if e = admitResourcesWith(root, next, read, os.ReadDir); e != nil {
		t.Fatal(e)
	}
	raw = "MemTotal: 8388608 kB\nMemAvailable: 4194304 kB\n"
	if _, e = allocateAppResourcesWith(r, root, 2, read, os.ReadDir); e == nil {
		t.Fatal("overcommitted graphical session accepted")
	}
}

func TestAdaptiveResourceTargets(t *testing.T) {
	limit := uint64(2048) * resourceMiB
	high, weight := resourceTargets(limit, 512*resourceMiB, 128*resourceMiB, false)
	if high != 1536*resourceMiB || weight != 100 {
		t.Fatal(high, weight)
	}
	high, weight = resourceTargets(limit, 1900*resourceMiB, 128*resourceMiB, true)
	if high != limit || weight != 25 {
		t.Fatal(high, weight)
	}
	high, weight = resourceTargets(limit, 512*resourceMiB, 1024*resourceMiB, false)
	if high != limit || weight != 100 {
		t.Fatal(high, weight)
	}
	if !observedOOMKill("oom 4\noom_kill 1\n") || observedOOMKill("oom 4\noom_kill 0\n") || observedOOMKill("oom_kill nope\n") {
		t.Fatal("invalid OOM evidence")
	}
}
