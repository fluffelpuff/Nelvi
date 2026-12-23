package sandbox

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestAPKWorkerOCISharedContractAndCreateCommand(t *testing.T) {
	r, p, w := workerFixture(t)
	p.resolveArgs = []string{"fetch", "--url", "--recursive", "--simulate", "busybox"}
	guest, err := config(r, "254:0")
	if err != nil {
		t.Fatal(err)
	}
	worker, err := apkWorkerConfig(r, p, w, p.resolveArgs, "254:0")
	if err != nil {
		t.Fatal(err)
	}
	var g, a fields
	if json.Unmarshal(guest, &g) != nil || json.Unmarshal(worker, &a) != nil {
		t.Fatal("invalid OCI")
	}
	gl, al := g["linux"].(map[string]any), a["linux"].(map[string]any)
	if _, exists := a["hooks"]; exists {
		t.Fatal("hooks")
	}
	var policy any
	if json.Unmarshal(apkWorkerSeccomp(), &policy) != nil || !reflect.DeepEqual(al["seccomp"], policy) {
		t.Fatal("worker seccomp drift")
	}
	delete(gl, "seccomp")
	delete(al, "seccomp")
	if !reflect.DeepEqual(gl, al) {
		t.Fatal("worker namespace/mapping/resource drift")
	}
	if !reflect.DeepEqual(a["root"], fields{"path": apkWorkerRoot, "readonly": true}) || !reflect.DeepEqual(g["root"], fields{"path": "rootfs", "readonly": false}) {
		t.Fatal("root contract drift")
	}
	proc := a["process"].(map[string]any)
	if proc["noNewPrivileges"] != true || proc["terminal"] != false {
		t.Fatal("process isolation drift")
	}
	var expected []any
	for _, m := range g["mounts"].([]any) {
		if m.(map[string]any)["destination"] != "/sys" {
			expected = append(expected, m)
		}
	}
	input := filepath.Join(p.directory, "input")
	binds := []fields{mount("/install/input", "bind", input, "bind", "ro", "nosuid", "nodev", "noexec"), mount("/install/rootfs", "bind", w.target, "bind", "rw", "nosuid", "nodev"), mount("/install/rootfs/etc/apk/keys", "bind", filepath.Join(input, "keys"), "bind", "ro", "nosuid", "nodev", "noexec")}
	b, _ := json.Marshal(binds)
	var parsed []any
	if json.Unmarshal(b, &parsed) != nil {
		t.Fatal("bind fixture")
	}
	expected = append(expected, parsed...)
	if !reflect.DeepEqual(a["mounts"], expected) {
		t.Fatal("mount drift")
	}
	for _, update := range []func(*Request){func(r *Request) { r.Graphical = true }, func(r *Request) { r.PersistentProfile = true }, func(r *Request) { r.PublicInternet = true }} {
		bad := r
		update(&bad)
		if _, e := apkWorkerConfig(bad, p, w, p.resolveArgs, "254:0"); e == nil {
			t.Fatal("guest option accepted")
		}
	}
	dir := t.TempDir()
	if err = writeAPKWorkerOCI(dir, worker); err != nil {
		t.Fatal(err)
	}
	if err = writeAPKWorkerOCI(dir, worker); err == nil {
		t.Fatal("existing spec overwritten")
	}
	if got, e := os.ReadFile(filepath.Join(dir, "config.json")); e != nil || string(got) != string(worker) {
		t.Fatal("spec readback")
	}
}

func workerFixture(t *testing.T) (Request, apkInstallPreparation, apkWorkspace) {
	t.Helper()
	r := fixture()
	v, initDB, s, i, e := apkNativeCommands(planFixture())
	if e != nil {
		t.Fatal(e)
	}
	p := apkInstallPreparation{directory: filepath.Join(managedRoot, "cache", "apk-staging", r.Session), revision: r.Revision, verifyArgs: v, initArgs: initDB, solveArgs: s, installArgs: i}
	w := apkWorkspace{stage: p.directory, target: filepath.Join(p.directory, "rootfs"), mountID: "123", mapping: r.Mapping}
	return r, p, w
}
func TestAPKWorkerConfig(t *testing.T) {
	r, p, w := workerFixture(t)
	for _, args := range [][]string{p.verifyArgs, p.initArgs, p.solveArgs, p.installArgs} {
		b, e := apkWorkerConfig(r, p, w, args, "254:0")
		if e != nil {
			t.Fatal(e)
		}
		var c fields
		if e = json.Unmarshal(b, &c); e != nil {
			t.Fatal(e)
		}
		root := c["root"].(map[string]any)
		if root["path"] != apkWorkerRoot || root["readonly"] != true {
			t.Fatal(root)
		}
		proc := c["process"].(map[string]any)
		if proc["noNewPrivileges"] != true || proc["user"].(map[string]any)["uid"] != float64(0) {
			t.Fatal(proc)
		}
		av := proc["args"].([]any)
		if av[0] != "/sbin/apk" || len(av) != len(args)+1 {
			t.Fatal(av)
		}
		caps := proc["capabilities"].(map[string]any)["bounding"].([]any)
		for _, cap := range caps {
			if cap == "CAP_SYS_ADMIN" || cap == "CAP_NET_ADMIN" || cap == "CAP_MKNOD" {
				t.Fatal(caps)
			}
		}
		linux := c["linux"].(map[string]any)
		if len(linux["namespaces"].([]any)) != 7 || linux["rootfsPropagation"] != "private" {
			t.Fatal(linux)
		}
		binds := 0
		for _, v := range c["mounts"].([]any) {
			m := v.(map[string]any)
			if m["destination"] == "/sys" {
				t.Fatal("sysfs exposed")
			}
			if m["type"] != "bind" {
				continue
			}
			binds++
			options := m["options"].([]any)
			ro := false
			for _, o := range options {
				if o == "ro" {
					ro = true
				}
			}
			switch m["destination"] {
			case "/install/input", "/install/rootfs/etc/apk/keys":
				if !ro {
					t.Fatal(m)
				}
			case "/install/rootfs":
				if ro || m["source"] != w.target {
					t.Fatal(m)
				}
			default:
				t.Fatal(m)
			}
		}
		if binds != 3 {
			t.Fatal(binds)
		}
	}
	if _, e := apkWorkerConfig(r, p, w, []string{"--allow-untrusted", "add"}, "254:0"); e == nil {
		t.Fatal("arbitrary command accepted")
	}
	w.mapping.Base++
	if _, e := apkWorkerConfig(r, p, w, p.installArgs, "254:0"); e == nil {
		t.Fatal("foreign mapping accepted")
	}
}
func TestAPKWorkerPolicy(t *testing.T) {
	var p struct {
		DefaultAction string `json:"defaultAction"`
		Syscalls      []struct {
			Names    []string         `json:"names"`
			Action   string           `json:"action"`
			ErrnoRet int              `json:"errnoRet"`
			Args     []map[string]any `json:"args"`
		} `json:"syscalls"`
	}
	if e := json.Unmarshal(apkWorkerSeccomp(), &p); e != nil || p.DefaultAction != "SCMP_ACT_ERRNO" {
		t.Fatal(p, e)
	}
	for _, s := range p.Syscalls {
		for _, n := range s.Names {
			switch n {
			case "socket", "mount", "unshare", "setns", "mknod", "mknodat", "ptrace", "bpf":
				t.Fatal("unsafe syscall", n)
			case "clone3":
				if s.Action != "SCMP_ACT_ERRNO" || s.ErrnoRet != 38 {
					t.Fatal(s)
				}
			case "clone":
				if len(s.Args) != 1 || s.Args[0]["op"] != "SCMP_CMP_MASKED_EQ" || s.Args[0]["value"] != float64(0x7e82a000) {
					t.Fatal(s)
				}
			}
		}
	}
}
func TestAPKWorkerEmptyEvidence(t *testing.T) {
	if e := checkAPKWorkerEmpty("populated 0\nfrozen 0\n", ""); e != nil {
		t.Fatal(e)
	}
	for _, v := range [][2]string{{"populated 1", ""}, {"populated 0", "123"}, {"frozen 0", ""}, {"populated 0\npopulated 0", ""}} {
		if checkAPKWorkerEmpty(v[0], v[1]) == nil {
			t.Fatal(v)
		}
	}
}
func TestAPKWorkerInputModes(t *testing.T) {
	root := cacheFixture(t)
	input := filepath.Join(root, "input")
	if e := os.Mkdir(input, 0700); e != nil {
		t.Fatal(e)
	}
	f := filepath.Join(input, "blob")
	if e := os.WriteFile(f, []byte("apk"), 0400); e != nil {
		t.Fatal(e)
	}
	if e := exposeAPKInputs(input); e != nil {
		t.Fatal(e)
	}
	for path, want := range map[string]os.FileMode{input: 0555, f: 0444} {
		s, e := os.Stat(path)
		if e != nil || s.Mode().Perm() != want {
			t.Fatal(path, s, e)
		}
	}
	if e := os.Symlink(f, filepath.Join(input, "link")); e != nil {
		t.Fatal(e)
	}
	if exposeAPKInputs(input) == nil {
		t.Fatal("symlink accepted")
	}
}
func TestAPKWorkerManagerGates(t *testing.T) {
	r := fixture()
	r.Args = nil
	r.Seccomp = nil
	m := &Manager{create: (&sessionLedger{}).create}
	if _, e := m.runAPKInstall(context.Background(), r, nil, planFixture(), apkTrust{}, 1024, 1024, apkWorkspaceBudget{}, nil); e == nil || !strings.Contains(e.Error(), "BUDGET") {
		t.Fatal(e)
	}
}

func TestAPKWorkerKeyTargets(t *testing.T) {
	root := cacheFixture(t)
	mapping := Mapping{Base: 100000}
	for _, name := range []string{"etc", "etc/apk", "etc/apk/keys"} {
		p := filepath.Join(root, name)
		if e := os.Mkdir(p, 0755); e != nil {
			t.Fatal(e)
		}
		if e := os.Chown(p, int(mapping.Base), int(mapping.Base)); e != nil {
			t.Skipf("mapped ownership unavailable: %v", e)
		}
	}
	if e := checkAPKWorkerTargets(root, mapping); e != nil {
		t.Fatal(e)
	}
	key := filepath.Join(root, "etc/apk/keys")
	if e := os.Rename(key, key+"-old"); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(key+"-old", key); e != nil {
		t.Fatal(e)
	}
	if checkAPKWorkerTargets(root, mapping) == nil {
		t.Fatal("redirected keys accepted")
	}
}

// Exercise the exact pretty-printed production contract through the direct
// bootstrap conversion, rather than only testing the OCI document in isolation.
func TestDirectAPKWorkerInitContract(t *testing.T) {
	r, p, w := workerFixture(t)
	p.resolveArgs = []string{"--version"}
	for _, args := range [][]string{p.resolveArgs, p.verifyArgs, p.initArgs, p.solveArgs, p.installArgs} {
		t.Run(apkWorkerPhase(p, args), func(t *testing.T) {
			raw, err := apkWorkerConfig(r, p, w, args, "254:0")
			if err != nil {
				t.Fatal(err)
			}
			var original struct {
				Linux struct{ Seccomp json.RawMessage }
			}
			if err = json.Unmarshal(raw, &original); err != nil {
				t.Fatal(err)
			}
			if string(original.Linux.Seccomp) == string(apkWorkerSeccomp()) {
				t.Fatal("fixture did not reproduce indented policy")
			}
			spec, err := directAPKInitSpec(r, raw)
			if err != nil {
				t.Fatal(err)
			}
			if !spec.Worker || spec.Session != r.Session || spec.Mapping != r.Mapping || string(spec.Policy) != string(apkWorkerSeccomp()) {
				t.Fatal("worker contract changed")
			}
			wantArgs := append([]string{"/sbin/apk"}, args...)
			if equalAPKArgs(args, p.resolveArgs) {
				wantArgs = append([]string{"/bin/sh", "-c", `exec /sbin/apk "$@" > /install/rootfs/selected`, "nelvi-apk-resolve"}, args...)
			}
			if !reflect.DeepEqual(spec.Args, wantArgs) {
				t.Fatal("worker argv drift")
			}
			wire, err := json.Marshal(spec)
			if err != nil {
				t.Fatal(err)
			}
			var decoded directInitSpec
			if err = json.Unmarshal(wire, &decoded); err != nil {
				t.Fatal(err)
			}
			if err = decoded.validate(); err != nil {
				t.Fatal(err)
			}
			if _, err = directCompileFilter(decoded.Policy); err != nil {
				t.Fatal(err)
			}
			for _, policy := range []string{string(sessionSeccomp(false)), `null`, `{}`, strings.Replace(string(apkWorkerSeccomp()), `"defaultErrnoRet":1`, `"defaultErrnoRet":2`, 1), strings.Replace(string(apkWorkerSeccomp()), `"defaultErrnoRet":1`, `"defaultErrnoRet":1,"defaultErrnoRet":1`, 1)} {
				altered := strings.Replace(string(raw), string(original.Linux.Seccomp), policy, 1)
				if altered == string(raw) {
					t.Fatal("fixture mutation not applied")
				}
				if _, err = directAPKInitSpec(r, []byte(altered)); err == nil {
					t.Fatal("noncanonical worker policy accepted")
				}
			}
		})
	}
}

// Probe and resolution requests deliberately contain no guest command or
// policy. The direct cgroup constructor and both limit readbacks must see
// the same manager-owned base request as the worker configuration.
func TestAPKWorkerRequestLimitContract(t *testing.T) {
	r, p, w := workerFixture(t)
	r.Args, r.Seccomp = nil, nil
	p.resolveArgs = []string{"--version"}
	root := t.TempDir()
	dir := filepath.Join(root, appsGroup, r.Session)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	settings, err := directLimitSettings(r.Limits, "254:0")
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range settings {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := verifyLimits(root, r, "254:0"); err == nil || err.Error() != "P3_INVALID_EXECUTABLE" {
		t.Fatalf("original incomplete request did not reproduce defect: %v", err)
	}
	for _, args := range [][]string{p.resolveArgs, p.verifyArgs, p.initArgs, p.solveArgs, p.installArgs} {
		t.Run(apkWorkerPhase(p, args), func(t *testing.T) {
			worker, err := canonicalAPKWorkerRequest(r)
			if err != nil {
				t.Fatal(err)
			}
			if worker.Session != r.Session || worker.App != r.App || worker.Revision != r.Revision || worker.Mapping != r.Mapping || worker.Limits != r.Limits || worker.Provider != r.Provider {
				t.Fatal("worker identity/resource binding changed")
			}
			if !reflect.DeepEqual(worker.Args, []string{"/sbin/apk"}) || string(worker.Seccomp) != string(sessionSeccomp(false)) {
				t.Fatal("worker base contract changed")
			}
			if err := verifyLimits(root, worker, "254:0"); err != nil {
				t.Fatal(err)
			}
			raw, err := apkWorkerConfig(worker, p, w, args, "254:0")
			if err != nil {
				t.Fatal(err)
			}
			spec, err := directAPKInitSpec(worker, raw)
			if err != nil || !spec.Worker || string(spec.Policy) != string(apkWorkerSeccomp()) {
				t.Fatalf("actual worker policy changed: %v", err)
			}
			if err := verifyLimits(root, worker, "254:0"); err != nil {
				t.Fatal(err)
			}
			if len(r.Args) != 0 || len(r.Seccomp) != 0 {
				t.Fatal("caller request mutated")
			}
		})
	}
	for _, mutate := range []func(*Request){
		func(r *Request) { r.Graphical = true },
		func(r *Request) { r.PersistentProfile = true },
		func(r *Request) { r.PublicInternet = true },
		func(r *Request) { r.Session = "../foreign" },
		func(r *Request) { r.Mapping.Base = 0 },
		func(r *Request) { r.Limits.Tasks = 0 },
	} {
		invalid := r
		mutate(&invalid)
		if _, err := canonicalAPKWorkerRequest(invalid); err == nil {
			t.Fatal("invalid worker accepted")
		}
	}
	worker, err := canonicalAPKWorkerRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pids.max"), []byte("max"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyLimits(root, worker, "254:0"); err == nil {
		t.Fatal("unbounded cgroup accepted")
	}
}
