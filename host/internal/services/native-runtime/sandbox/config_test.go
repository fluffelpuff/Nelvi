package sandbox

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture() Request {
	return Request{Session: "session-aaaaaaaaaaaaaaaaaaaaaaaa", App: "firefox", Revision: strings.Repeat("a", 64), Mapping: Mapping{100000}, Limits: Limits{134217728, 50000, 100000, 16, 1048576, 1048576}, Args: []string{"/bin/busybox", "true"}, Seccomp: sessionSeccomp(false)}
}
func TestConfig(t *testing.T) {
	r := fixture()
	b, e := config(r, "254:0")
	if e != nil {
		t.Fatal(e)
	}
	var c map[string]any
	if json.Unmarshal(b, &c) != nil {
		t.Fatal("bad json")
	}
	p := c["process"].(map[string]any)
	if p["noNewPrivileges"] != true || p["user"].(map[string]any)["uid"] != float64(65532) {
		t.Fatal(p)
	}
	for _, v := range p["capabilities"].(map[string]any) {
		if len(v.([]any)) != 0 {
			t.Fatal("capabilities")
		}
	}
	l := c["linux"].(map[string]any)
	if len(l["namespaces"].([]any)) != 7 || l["rootfsPropagation"] != "private" || l["cgroupsPath"] != "/nelvi-native-apps/session-aaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatal(l)
	}
	for _, v := range l["namespaces"].([]any) {
		if len(v.(map[string]any)) != 1 {
			t.Fatal("namespace path")
		}
	}
	if _, ok := c["hooks"]; ok {
		t.Fatal("hooks")
	}
	for _, v := range c["mounts"].([]any) {
		m := v.(map[string]any)
		if m["type"] == "bind" {
			t.Fatal("host bind")
		}
		if m["destination"] == "/dev" && m["type"] != "tmpfs" {
			t.Fatal("dev")
		}
	}
	res := l["resources"].(map[string]any)
	dev := res["devices"].([]any)
	if dev[0].(map[string]any)["allow"] != false {
		t.Fatal("device default")
	}
	for _, v := range dev[1:] {
		if v.(map[string]any)["access"] != "rw" {
			t.Fatal("mknod")
		}
	}
	if !r.Mapping.Overlaps(Mapping{165535}) || r.Mapping.Overlaps(Mapping{165536}) {
		t.Fatal("mapping overlap")
	}
}
func TestRejectInvalid(t *testing.T) {
	for name, change := range map[string]func(*Request){"traversal": func(r *Request) { r.Session = "../a" }, "root map": func(r *Request) { r.Mapping.Base = 0 }, "overflow": func(r *Request) { r.Mapping.Base = 4294967295 }, "negative limit": func(r *Request) { r.Limits.ReadBPS = -1 }, "lab policy": func(r *Request) { r.Seccomp = json.RawMessage(`{"defaultAction":"SCMP_ACT_ALLOW"}`) }, "relative command": func(r *Request) { r.Args = []string{"sh"} }} {
		t.Run(name, func(t *testing.T) {
			r := fixture()
			change(&r)
			if _, e := config(r, "254:0"); e == nil {
				t.Fatal("accepted")
			}
		})
	}
	if _, e := config(fixture(), "0:1"); e == nil {
		t.Fatal("virtual device")
	}
}
func TestLimitsReadback(t *testing.T) {
	root := t.TempDir()
	r := fixture()
	dir := filepath.Join(root, "nelvi-native-apps", r.Session)
	if e := os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	for n, v := range map[string]string{"memory.max": "134217728\n", "memory.swap.max": "0", "pids.max": "16", "cpu.max": "50000 100000", "io.max": "254:0 rbps=1048576 wbps=1048576 riops=max wiops=max\n"} {
		if e := os.WriteFile(filepath.Join(dir, n), []byte(v), 0600); e != nil {
			t.Fatal(e)
		}
	}
	if e := verifyLimits(root, r, "254:0"); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, "io.max"), []byte("254:0 rbps=max wbps=1048576"), 0600); e != nil {
		t.Fatal(e)
	}
	if verifyLimits(root, r, "254:0") == nil {
		t.Fatal("accepted missing limit")
	}
}

func TestMappingReservations(t *testing.T) {
	if err := checkMapping(Mapping{100000}, []Mapping{{165536}, {231072}}); err != nil {
		t.Fatal(err)
	}
	for _, peer := range []Mapping{{100000}, {165535}, {65536}, {0}} {
		if checkMapping(Mapping{100000}, []Mapping{peer}) == nil {
			t.Fatalf("accepted conflicting mapping: %+v", peer)
		}
	}
}

func TestP6NetworkScopeOCIContract(t *testing.T) {
	r := fixture()
	r.Graphical = true
	r.Mapping = Mapping{Base: 65536}
	r.Provider = &ProviderIdentity{ProviderID: "provider-1", SessionID: r.Session, OrganizationID: "org-1", UserID: "user-1", AppID: r.App, ArtifactSHA256: strings.Repeat("a", 64), RevisionSHA256: r.Revision}
	r.Seccomp = sessionSeccomp(true)
	off, e := config(r, "254:0")
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(string(off), "nelvi-native-relay") || strings.Contains(string(off), "socks5h:") {
		t.Fatal("offline guest received network plumbing")
	}
	r.PublicInternet = true
	if _, e = config(r, "254:0"); e == nil {
		t.Fatal("network guest accepted offline seccomp")
	}
	r.Seccomp = sessionSeccomp(true, true)
	raw, e := config(r, "254:0")
	if e != nil {
		t.Fatal(e)
	}
	var c map[string]any
	if json.Unmarshal(raw, &c) != nil {
		t.Fatal("config")
	}
	for _, s := range []string{"/opt/nelvi-native-relay", "/etc/resolv.conf", "SCMP_CMP_MASKED_EQ"} {
		if !strings.Contains(string(raw), s) {
			t.Fatal("missing " + s)
		}
	}
	for _, s := range []string{"/run/nelvi-native-gateway", "/run/nelvi-native-control", "docker.sock", "ALL_PROXY", "all_proxy"} {
		if strings.Contains(string(raw), s) {
			t.Fatal("shared infrastructure exposed: " + s)
		}
	}
	r.Provider = nil
	if _, e = config(r, "254:0"); e == nil {
		t.Fatal("network without provider authority")
	}
}

// Model the declared equality and masked-equality conditions. These tests
// verify the generated JSON contract, not a loaded kernel BPF program.
type testSeccompRule struct {
	Names    []string `json:"names"`
	Action   string   `json:"action"`
	ErrnoRet int      `json:"errnoRet"`
	Args     []struct {
		Index    int    `json:"index"`
		Value    uint64 `json:"value"`
		ValueTwo uint64 `json:"valueTwo"`
		Op       string `json:"op"`
	} `json:"args"`
}

func testRules(t *testing.T, raw json.RawMessage) []testSeccompRule {
	t.Helper()
	var p struct {
		DefaultAction   string            `json:"defaultAction"`
		DefaultErrnoRet int               `json:"defaultErrnoRet"`
		Syscalls        []testSeccompRule `json:"syscalls"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.DefaultAction != "SCMP_ACT_ERRNO" || p.DefaultErrnoRet != 1 || len(p.Syscalls) == 0 {
		t.Fatalf("bad profile: %v", err)
	}
	for _, r := range p.Syscalls {
		if len(r.Names) == 0 || (r.Action != "SCMP_ACT_ALLOW" && (r.Action != "SCMP_ACT_ERRNO" || (r.ErrnoRet != 38 && r.ErrnoRet != 22))) {
			t.Fatal(r)
		}
		for _, a := range r.Args {
			if a.Index < 0 || a.Index > 5 || (a.Op != "SCMP_CMP_EQ" && a.Op != "SCMP_CMP_MASKED_EQ") {
				t.Fatal(a)
			}
		}
	}
	return p.Syscalls
}
func testPermits(rules []testSeccompRule, name string, args ...uint64) bool {
	var a [6]uint64
	copy(a[:], args)
	for _, r := range rules {
		if r.Action != "SCMP_ACT_ALLOW" {
			continue
		}
		for _, n := range r.Names {
			if n != name {
				continue
			}
			match := true
			for _, v := range r.Args {
				if v.Op == "SCMP_CMP_EQ" && a[v.Index] != v.Value || v.Op == "SCMP_CMP_MASKED_EQ" && a[v.Index]&v.Value != v.ValueTwo {
					match = false
				}
			}
			if match {
				return true
			}
		}
	}
	return false
}
func TestCanonicalSeccompProfiles(t *testing.T) {
	manager := testRules(t, ManagerSeccomp())
	gateway := testRules(t, GatewaySeccomp())
	headless := testRules(t, sessionSeccomp(false))
	offline := testRules(t, sessionSeccomp(true))
	online := testRules(t, sessionSeccomp(true, true))
	apk := testRules(t, apkWorkerSeccomp())
	for _, rules := range [][]testSeccompRule{headless, offline, online, apk, gateway} {
		for _, n := range strings.Fields("mount umount2 pivot_root unshare setns bpf ptrace mknod mknodat io_uring_setup init_module finit_module delete_module reboot kexec_load keyctl perf_event_open process_vm_readv userfaultfd quotactl quotactl_fd") {
			if testPermits(rules, n) {
				t.Fatalf("privileged syscall allowed: %s", n)
			}
		}
		for _, flag := range []uint64{0x00002000, 0x00008000, 0x00020000, 0x00800000, 0x02000000, 0x04000000, 0x08000000, 0x10000000, 0x20000000, 0x40000000} {
			if testPermits(rules, "clone", flag|17) {
				t.Fatalf("unsafe clone flags allowed: %#x", flag)
			}
		}
		if !testPermits(rules, "clone", 17) || !testPermits(rules, "clone", 0x003d0f00) || testPermits(rules, "clone3") {
			t.Fatal("ordinary process contract")
		}
		if testPermits(rules, "ioctl", 0, 0x5412) || testPermits(rules, "ioctl", 0, 0x541c) || testPermits(rules, "ioctl", 0, 0x100005412) || !testPermits(rules, "ioctl", 0, 0x5421) {
			t.Fatal("unsafe ioctl contract")
		}
		if testPermits(rules, "seccomp", 1, 8) || !testPermits(rules, "seccomp", 1, 1) {
			t.Fatal("unsafe self-filter operation")
		}
		if testPermits(rules, "socket", 17, 3, 0) || testPermits(rules, "socket", 16, 3, 0) || testPermits(rules, "socket", 2, 3, 0) {
			t.Fatal("raw network authority")
		}
		for _, r := range rules {
			if r.Action != "SCMP_ACT_ALLOW" {
				continue
			}
			var args [6]uint64
			for _, a := range r.Args {
				if a.Op == "SCMP_CMP_EQ" {
					args[a.Index] = a.Value
				} else {
					args[a.Index] = a.ValueTwo
				}
			}
			for _, n := range r.Names {
				if !testPermits(manager, n, args[:]...) {
					t.Fatalf("outer manager blocks nested call %s", n)
				}
			}
		}
	}
	for _, rules := range [][]testSeccompRule{headless, offline, online, apk, gateway} {
		for _, cmd := range []uint64{0x80000702, 0x80000802} {
			if testPermits(rules, "quotactl_fd", 3, cmd) {
				t.Fatal("nested quota authority")
			}
		}
		if testPermits(rules, "ioctl", 3, 0x401c5820) {
			t.Fatal("nested project mutation")
		}
	}
	if !testPermits(manager, "quotactl_fd", 3, 0x80000702) || !testPermits(manager, "quotactl_fd", 3, 0x80000802) || testPermits(manager, "quotactl_fd", 3, 0x80000202) || testPermits(manager, "quotactl_fd", 3, 0x80000800) || testPermits(manager, "quotactl") {
		t.Fatal("manager quota authority drift")
	}
	for _, n := range strings.Fields("mount umount2 pivot_root unshare setns mknodat capset sethostname") {
		if !testPermits(manager, n) {
			t.Fatal("manager missing", n)
		}
	}
	if !testPermits(manager, "bpf", 5) || testPermits(manager, "bpf", 0) || testPermits(manager, "init_module") {
		t.Fatal("manager BPF/kernel policy")
	}
	for _, rules := range [][]testSeccompRule{headless, apk, gateway, offline} {
		if testPermits(rules, "socket", 2, 1, 6) {
			t.Fatal("offline TCP socket")
		}
	}
	if !testPermits(online, "socket", 2, 0x80001, 6) || !testPermits(online, "socket", 2, 2, 17) || testPermits(online, "socket", 16, 3, 12) || !testPermits(manager, "socket", 16, 3, 12) || testPermits(online, "socket", 10, 1, 6) {
		t.Fatal("relay policy")
	}
	for _, rules := range [][]testSeccompRule{offline, online, gateway} {
		if !testPermits(rules, "socket", 1, 1, 0) {
			t.Fatal("Unix transport missing")
		}
	}
	if testPermits(headless, "socket", 1, 1, 0) || testPermits(apk, "socket", 1, 1, 0) || !testPermits(apk, "chroot") || testPermits(offline, "chroot") {
		t.Fatal("APK boundary")
	}
	r := fixture()
	r.Seccomp = json.RawMessage(`{"defaultAction":"SCMP_ACT_ERRNO","syscalls":[{"names":["mount"],"action":"SCMP_ACT_ALLOW"}]}`)
	if _, err := config(r, "254:0"); err == nil {
		t.Fatal("caller-defined policy accepted")
	}
}

func TestNGSDecorationEnvironment(t *testing.T) {
	r := fixture()
	r.Graphical = true
	r.Args = []string{"/usr/bin/firefox"}
	r.Provider = &ProviderIdentity{ProviderID: "provider-1", SessionID: r.Session, OrganizationID: "org-1", UserID: "user-1", AppID: r.App, ArtifactSHA256: strings.Repeat("a", 64), RevisionSHA256: r.Revision}
	r.Seccomp = sessionSeccomp(true)
	for _, protocol := range []string{"", "nelvi-ngs-v1"} {
		r.GraphicsProtocol = protocol
		raw, err := config(r, "254:0")
		if err != nil {
			t.Fatal(err)
		}
		var c struct {
			Process struct {
				Env             []string
				NoNewPrivileges bool
			}
		}
		if err = json.Unmarshal(raw, &c); err != nil {
			t.Fatal(err)
		}
		env := strings.Join(c.Process.Env, "\n")
		for _, value := range []string{"GTK_CSD=1", "MOZ_GTK_TITLEBAR_DECORATION=client", "GTK_THEME=NelviNative"} {
			if strings.Contains(env, value) != (protocol != "") {
				t.Fatalf("unexpected %s in %q", value, env)
			}
		}
		if !c.Process.NoNewPrivileges {
			t.Fatal("privilege policy changed")
		}
	}
}
