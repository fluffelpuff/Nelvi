package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
)

// Model kernel cgroup control-file semantics, not an ordinary filesystem.
// This verifies ordering and fail-closed paths, not live delegation.
type simulatedTree struct {
	root   string
	data   map[string]string
	dirs   []string
	writes []string
	fail   string
}

func newTree() *simulatedTree {
	return &simulatedTree{root: "/cgroup", data: map[string]string{"cgroup.controllers": "cpu memory pids io", "cgroup.procs": "1\n", "cgroup.subtree_control": ""}}
}
func (s *simulatedTree) rel(p string) string { return strings.TrimPrefix(p, s.root+"/") }
func (s *simulatedTree) read(p string) ([]byte, error) {
	v, ok := s.data[s.rel(p)]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return []byte(v), nil
}
func (s *simulatedTree) list(p string) ([]os.DirEntry, error) {
	// An actual os.DirEntry is convenient for verifying existing directories.
	d, err := os.MkdirTemp("", "nelvi-cgroup-test-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(d)
	for _, name := range s.dirs {
		if err = os.Mkdir(filepath.Join(d, name), 0700); err != nil {
			return nil, err
		}
	}
	return os.ReadDir(d)
}
func (s *simulatedTree) mkdir(p string, _ os.FileMode) error {
	name := s.rel(p)
	s.writes = append(s.writes, "mkdir "+name)
	if s.fail == name {
		return errors.New("simulated mkdir failure")
	}
	s.dirs = append(s.dirs, name)
	s.data[name+"/cgroup.controllers"] = s.data["cgroup.subtree_control"]
	s.data[name+"/cgroup.procs"] = ""
	s.data[name+"/cgroup.subtree_control"] = ""
	return nil
}
func (s *simulatedTree) write(p string, b []byte, _ os.FileMode) error {
	name := s.rel(p)
	s.writes = append(s.writes, "write "+name)
	if s.fail == name {
		return errors.New("simulated write failure")
	}
	if name == managerGroup+"/cgroup.procs" {
		s.data["cgroup.procs"] = ""
	}
	if strings.HasSuffix(name, "cgroup.subtree_control") {
		s.data[name] = strings.ReplaceAll(string(b), "+", "")
	} else {
		s.data[name] = string(b)
	}
	return nil
}
func (s *simulatedTree) run(pid int) error {
	return bootstrapTree(s.root, pid, s.read, s.list, s.mkdir, s.write)
}
func TestManagerBootstrapOrder(t *testing.T) {
	s := newTree()
	if err := s.run(1); err != nil {
		t.Fatal(err)
	}
	want := []string{"mkdir " + managerGroup, "write " + managerGroup + "/cgroup.procs", "write cgroup.subtree_control", "write " + managerGroup + "/memory.max", "write " + managerGroup + "/memory.swap.max", "write " + managerGroup + "/cpu.max", "write " + managerGroup + "/pids.max", "mkdir " + appsGroup, "write " + appsGroup + "/cgroup.subtree_control"}
	if !reflect.DeepEqual(s.writes, want) {
		t.Fatalf("got %v", s.writes)
	}
	before := len(s.writes)
	if err := s.run(1); err == nil || len(s.writes) != before {
		t.Fatal("existing tree was adopted or altered")
	}
}
func TestManagerBootstrapRejectsUnsafeState(t *testing.T) {
	for name, change := range map[string]func(*simulatedTree){"missing controller": func(s *simulatedTree) { s.data["cgroup.controllers"] = "cpu memory pids" }, "peer process": func(s *simulatedTree) { s.data["cgroup.procs"] = "1\n2\n" }, "existing group": func(s *simulatedTree) { s.dirs = []string{"foreign"} }} {
		t.Run(name, func(t *testing.T) {
			s := newTree()
			change(s)
			if err := s.run(1); err == nil || len(s.writes) != 0 {
				t.Fatal("unsafe tree mutated")
			}
		})
	}
	s := newTree()
	if err := s.run(2); err == nil || len(s.writes) != 0 {
		t.Fatal("non PID1 mutated tree")
	}
}
func TestManagerBootstrapStopsOnFailure(t *testing.T) {
	s := newTree()
	s.fail = "cgroup.subtree_control"
	if err := s.run(1); err == nil || len(s.writes) != 3 || len(s.dirs) != 1 {
		t.Fatalf("unexpected result %v %v", s.writes, s.dirs)
	}
}

func TestManagerCapabilityContract(t *testing.T) {
	var mask uint64
	for _, c := range managerCapabilityBits {
		mask |= uint64(1) << c.bit
	}
	status := fmt.Sprintf("CapEff:\t%x\nCapPrm:\t%x\nCapBnd:\t%x\nCapInh:\t0\nCapAmb:\t0\nNoNewPrivs:\t1\nSeccomp:\t2\nSeccomp_filters:\t1\n", mask, mask, mask)
	if err := checkManagerCapabilityStatus(status); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{strings.Replace(status, fmt.Sprintf("CapEff:\t%x", mask), fmt.Sprintf("CapEff:\t%x", mask|1<<12), 1), strings.Replace(status, "NoNewPrivs:\t1", "NoNewPrivs:\t0", 1), strings.Replace(status, "Seccomp:\t2", "Seccomp:\t0", 1), strings.Replace(status, "CapAmb:\t0\n", "", 1)} {
		if checkManagerCapabilityStatus(bad) == nil {
			t.Fatal("unsafe manager accepted")
		}
	}
}
func TestPrivateCgroupMountEvidence(t *testing.T) {
	valid := "11 10 0:33 / /sys/fs/cgroup ro,nosuid,nodev,noexec - cgroup2 cgroup rw"
	if err := checkPrivateMountInfo(valid); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", strings.Replace(valid, " / /sys", " /foreign /sys", 1), strings.Replace(valid, " - cgroup2", " shared:7 - cgroup2", 1), strings.Replace(valid, " - cgroup2", " master:3 - cgroup2", 1), strings.Replace(valid, " - cgroup2", " - tmpfs", 1), valid + "\n" + valid} {
		if checkPrivateMountInfo(bad) == nil {
			t.Fatal("unsafe mount accepted", bad)
		}
	}
}
func TestUncappedCgroupRoot(t *testing.T) {
	data := map[string]string{"memory.max": "max", "pids.max": "max", "cpu.max": "max 100000", "cgroup.procs": "1\n"}
	read := func(p string) ([]byte, error) {
		v, ok := data[filepath.Base(p)]
		if !ok {
			return nil, fs.ErrNotExist
		}
		return []byte(v), nil
	}
	if err := checkUncappedRoot(read); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"memory.max", "pids.max", "cpu.max", "cgroup.procs"} {
		old := data[name]
		data[name] = "128"
		if checkUncappedRoot(read) == nil {
			t.Fatal("accepted", name)
		}
		data[name] = old
	}
}
func TestManagerCreateVerifiedGate(t *testing.T) {
	r := fixture()
	r.Seccomp = nil
	called := 0
	verified := false
	m := &Manager{allocate: testResourceAllocation, verifyRoot: func(context.Context, Request) error { return nil }, create: func(_ context.Context, req Request, _ []Mapping, _ func(string) error) (Created, error) {
		called++
		if !verified || string(req.Seccomp) != string(sessionSeccomp(false)) {
			t.Fatal("unverified or incorrect policy")
		}
		return Created{ID: req.Session}, nil
	}}
	ctx := context.Background()
	if _, err := testCreateVerified(m, ctx, r, nil, nil); err == nil {
		t.Fatal("missing verifier accepted")
	}
	if _, err := testCreateVerified(m, ctx, r, nil, func(Request) error { return errors.New("unverified") }); err == nil {
		t.Fatal("unverified accepted")
	}
	verify := func(Request) error { verified = true; return nil }
	if _, err := testCreateVerified(m, ctx, r, []Mapping{r.Mapping}, verify); err == nil {
		t.Fatal("overlapping mapping accepted")
	}
	raw := r
	raw.Seccomp = sessionSeccomp(false)
	if _, err := testCreateVerified(m, ctx, raw, nil, verify); err == nil {
		t.Fatal("caller profile accepted")
	}
	if called != 0 || verified {
		t.Fatal("rejected requests reached verifier or engine")
	}
	got, err := testCreateVerified(m, ctx, r, nil, verify)
	if err != nil || got.ID != r.Session || called != 1 {
		t.Fatal(got, err, called)
	}
}

func TestManagerRejectsUnpublishedRevision(t *testing.T) {
	r := fixture()
	r.Seccomp = nil
	m := &Manager{allocate: testResourceAllocation, verifyRoot: func(context.Context, Request) error { return errors.New("not published") }, create: func(context.Context, Request, []Mapping, func(string) error) (Created, error) {
		t.Fatal("unpublished revision reached engine")
		return Created{}, nil
	}}
	if _, err := testCreateVerified(m, context.Background(), r, nil, func(Request) error { return nil }); err == nil {
		t.Fatal("unpublished revision accepted")
	}
}

func testCreateVerified(m *Manager, ctx context.Context, r Request, reserved []Mapping, verify func(Request) error) (Created, error) {
	return m.createVerifiedLocked(ctx, r, reserved, verify, func(Request) error { return nil }, func(string) error { return nil })
}

func TestNestedSeccompEvidence(t *testing.T) {
	valid := "NoNewPrivs:\t1\nSeccomp:\t2\nSeccomp_filters:\t2\n"
	if count, err := nestedSeccompCount(valid); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	for _, bad := range []string{"", strings.Replace(valid, "Seccomp_filters:\t2\n", "", 1), strings.Replace(valid, "Seccomp:\t2", "Seccomp:\t0", 1), strings.Replace(valid, "NoNewPrivs:\t1", "NoNewPrivs:\t0", 1), valid + "Seccomp_filters:\t2\n"} {
		if _, err := nestedSeccompCount(bad); err == nil {
			t.Fatal("accepted missing or ambiguous evidence", bad)
		}
	}
}

func TestPrepareDelegatedMountReusesPrivateCgroup(t *testing.T) {
	const ro = "11 10 0:33 / /sys/fs/cgroup ro,nosuid,nodev,noexec - cgroup2 cgroup rw"
	const rw = "11 10 0:33 / /sys/fs/cgroup rw,nosuid,nodev,noexec - cgroup2 cgroup rw"
	for _, tc := range []struct {
		name, initial, after string
		mountErr             error
		calls                int
		fail                 bool
	}{
		{"existing writable", rw, rw, nil, 0, false},
		{"readonly VFS remount", ro, rw, nil, 1, false},
		{"busy no fallback", ro, ro, syscall.EBUSY, 1, true},
		{"changed mount", ro, strings.Replace(rw, "11 10", "12 10", 1), nil, 1, true},
		{"lost security flags", ro, strings.Replace(rw, ",noexec", "", 1), nil, 1, true},
		{"readonly superblock", strings.TrimSuffix(ro, "rw") + "ro", rw, nil, 0, true},
		{"shared", strings.Replace(ro, " - ", " shared:5 - ", 1), rw, nil, 0, true},
		{"nested mount", ro + "\n12 11 0:33 / /sys/fs/cgroup/foreign rw,nosuid,nodev,noexec - cgroup2 cgroup rw", rw, nil, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := tc.initial
			calls := 0
			read := func(p string) ([]byte, error) {
				if p == "/proc/self/mountinfo" {
					return []byte(info), nil
				}
				switch filepath.Base(p) {
				case "memory.max":
					return []byte("max"), nil
				case "pids.max":
					return []byte("max"), nil
				case "cpu.max":
					return []byte("max 100000"), nil
				case "cgroup.procs":
					return []byte("1\n"), nil
				}
				return nil, os.ErrNotExist
			}
			stat := func(p string, s *syscall.Statfs_t) error {
				s.Type = 0x63677270
				s.Flags = 0
				if strings.Contains(info, " ro,") {
					s.Flags = 1
				}
				return nil
			}
			mount := func(source, target, typ string, flags uintptr, data string) error {
				calls++
				if source != "" || target != cgroupRoot || typ != "" || data != "" || flags != syscall.MS_REMOUNT|syscall.MS_BIND|syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOEXEC {
					t.Fatal("not a mount-local VFS remount", flags)
				}
				if tc.mountErr == nil {
					info = tc.after
				}
				return tc.mountErr
			}
			e := prepareDelegatedMountWith(read, stat, mount)
			if (e != nil) != tc.fail || calls != tc.calls {
				t.Fatalf("err=%v calls=%d", e, calls)
			}
		})
	}
}
