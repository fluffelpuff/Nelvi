//go:build linux

package sandbox

import (
	"crypto/sha256"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestP6DisconnectedInterfaceEvidence(t *testing.T) {
	lo := `{"ifindex":1,"ifname":"lo","flags":["LOOPBACK","UP"],"link_type":"loopback","addr_info":[{"family":"inet","local":"127.0.0.1","prefixlen":8},{"family":"inet6","local":"::1","prefixlen":128}]}`
	tun := `{"ifindex":2,"ifname":"tunl0","flags":["NOARP"],"link_type":"ipip","addr_info":[]}`
	if e := checkDisconnectedInterfaces([]byte("[" + lo + "," + tun + "]")); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{`null`, `[]`, `[` + tun + `]`, `[` + lo + `,` + lo + `]`, `[` + lo + `,{"ifindex":2,"ifname":"eth0","flags":[],"addr_info":[]}]`, `[` + lo + `,{"ifindex":2,"ifname":"tunl0","flags":["UP"],"addr_info":[]}]`, `[` + lo + `,{"ifindex":2,"ifname":"ip_vti0","flags":[],"addr_info":[{"family":"inet","local":"10.0.0.1","prefixlen":24}]}]`, `[{"ifindex":1,"ifname":"lo","flags":["LOOPBACK"],"link_type":"loopback","addr_info":[{"family":"inet","local":"127.0.0.1","prefixlen":0}]}]`} {
		if checkDisconnectedInterfaces([]byte(bad)) == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}
func TestP6DisconnectedRouteEvidence(t *testing.T) {
	for _, tc := range []struct {
		raw, family string
		ok          bool
	}{
		{`[]`, "-4", true}, {`[{"type":"local","dst":"127.0.0.0/8","dev":"lo","prefsrc":"127.0.0.1"}]`, "-4", true}, {`[{"type":"local","dst":"::1","dev":"lo"}]`, "-6", true},
		{`null`, "-4", false}, {`[{"dst":"default","dev":"lo"}]`, "-4", false}, {`[{"dst":"127.0.0.1/0","dev":"lo"}]`, "-4", false}, {`[{"dst":"127.0.0.1","dev":"eth0"}]`, "-4", false}, {`[{"dst":"::1","dev":"lo","gateway":"fe80::1"}]`, "-6", false}, {`[{"dst":"::ffff:127.0.0.1","dev":"lo"}]`, "-6", false}, {`[{"dst":"127.0.0.1","dev":"lo","nexthops":[]}]`, "-4", false}, {`[{"dst":"127.0.0.1","dev":"lo","prefsrc":"10.0.0.1"}]`, "-4", false},
	} {
		if e := checkDisconnectedRoutes([]byte(tc.raw), tc.family); (e == nil) != tc.ok {
			t.Fatal(tc, e)
		}
	}
}

func TestP6ProcessCredentials(t *testing.T) {
	raw := "Uid:\t131068\t131068\t131068\t131068\nGid:\t131068\t131068\t131068\t131068\n"
	if err := checkProviderNetworkCredentials([]byte(raw), 131068, 131068); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{raw + "Uid: 131068 131068 131068 131068\n", "Uid: 131068 0 131068 131068\nGid: 131068 131068 131068 131068\n", "Uid: 131068 131068 131068 131068\n", "Uid: 131068 131068 131068 131068\nGid: 131068 131068 131068 0\n"} {
		if checkProviderNetworkCredentials([]byte(bad), 131068, 131068) == nil {
			t.Fatal("accepted foreign credentials", bad)
		}
	}
}

func TestP6GatewayAttachmentSource(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("mapped ownership requires root")
	}
	dir := t.TempDir()
	id := "session-aaaaaaaaaaaaaaaaaaaaaaaa"
	uid := uint32(131068)
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	hash := sha256.Sum256([]byte("session\x00" + id))
	path := filepath.Join(dir, fmt.Sprintf("s-%x.sock", hash[:16]))
	if proof, e := readProviderGatewaySocket(dir, id, uid); e != nil || proof != nil {
		t.Fatal(proof, e)
	}
	l, e := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	if e = os.Chmod(path, 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.Chown(path, int(uid), int(uid)); e != nil {
		t.Fatal(e)
	}
	proof, e := readProviderGatewaySocket(dir, id, uid)
	if e != nil || proof == nil {
		t.Fatal(proof, e)
	}
	st, e := os.Lstat(path)
	if e != nil {
		t.Fatal(e)
	}
	sys := st.Sys().(*syscall.Stat_t)
	if proof.Inode != sys.Ino || proof.Device != uint64(sys.Dev) {
		t.Fatal(proof, sys)
	}
	if _, e = readProviderGatewaySocket(dir, id, uid+65536); e == nil {
		t.Fatal("foreign UID accepted")
	}
	if e = os.Chmod(path, 0666); e != nil {
		t.Fatal(e)
	}
	if _, e = readProviderGatewaySocket(dir, id, uid); e == nil {
		t.Fatal("world writable socket accepted")
	}
	if e = l.Close(); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink("control.sock", path); e != nil {
		t.Fatal(e)
	}
	if _, e = readProviderGatewaySocket(dir, id, uid); e == nil {
		t.Fatal("symlink accepted")
	}
}

func TestTransparentGuestRouteEvidence(t *testing.T) {
	good := `[{"dst":"default","dev":"lo","scope":"link","prefsrc":"127.0.0.1","flags":[]},{"type":"local","dst":"127.0.0.1","dev":"lo"}]`
	if e := checkGuestRoutes([]byte(good), "-4", true); e != nil {
		t.Fatal(e)
	}
	if checkDisconnectedRoutes([]byte(good), "-4") == nil {
		t.Fatal("offline route allowed")
	}
	for _, bad := range []string{`[]`, strings.Replace(good, `"dev":"lo"`, `"dev":"eth0"`, 1), strings.Replace(good, `"prefsrc":"127.0.0.1"`, `"prefsrc":"10.0.0.1"`, 1), strings.Replace(good, `"flags":[]`, `"gateway":"127.0.0.1"`, 1), strings.Replace(good, `"scope":"link"`, `"scope":"global"`, 1)} {
		if checkGuestRoutes([]byte(bad), "-4", true) == nil {
			t.Fatal("unsafe route accepted", bad)
		}
	}
}
func TestGuestRulesProof(t *testing.T) {
	empty := `{"nftables":[{"metainfo":{"version":"1"}}]}`
	if _, e := guestRulesProof([]byte(empty), true); e != nil {
		t.Fatal(e)
	}
	raw := `{"nftables":[{"metainfo":{"version":"1"}},{"table":{"family":"ip","name":"nelvi_guest","handle":1}},`
	for _, chain := range []struct {
		name, typ, hook, policy string
		prio, count             int
	}{{"redirect_out", "nat", "output", "accept", -100, 3}, {"filter_out", "filter", "output", "drop", 0, 1}, {"filter_in", "filter", "input", "drop", 0, 1}, {"forward_guard", "filter", "forward", "drop", 0, 0}} {
		raw += fmt.Sprintf(`{"chain":{"family":"ip","table":"nelvi_guest","name":%q,"type":%q,"hook":%q,"policy":%q,"prio":%d}},`, chain.name, chain.typ, chain.hook, chain.policy, chain.prio)
		for i := 0; i < chain.count; i++ {
			raw += fmt.Sprintf(`{"rule":{"family":"ip","table":"nelvi_guest","chain":%q,"expr":[{"accept":null}]}},`, chain.name)
		}
	}
	raw = strings.TrimSuffix(raw, ",") + "]}"
	a, e := guestRulesProof([]byte(raw), false)
	if e != nil || !digest.MatchString(a) {
		t.Fatal(a, e)
	}
	b, e := guestRulesProof([]byte(strings.Replace(raw, `"version":"1"`, `"version":"2"`, 1)), false)
	if e != nil || a != b {
		t.Fatal("metainfo changed proof", e)
	}
	b, e = guestRulesProof([]byte(strings.Replace(raw, `{"accept":null}`, `{"drop":null}`, 1)), false)
	if e != nil || a == b {
		t.Fatal("rule expression not pinned", e)
	}
	for _, bad := range []string{empty, strings.Replace(raw, `"policy":"drop"`, `"policy":"accept"`, 1), strings.Replace(raw, `"name":"nelvi_guest"`, `"name":"other"`, 1), strings.Replace(raw, `"family":"ip"`, `"family":"ip6"`, 1)} {
		if _, e = guestRulesProof([]byte(bad), false); e == nil {
			t.Fatal("bad rules accepted")
		}
	}
	if _, e = guestRulesProof([]byte(raw), true); e == nil {
		t.Fatal("adopted existing firewall")
	}
}

func TestDirectForwardingNormalization(t *testing.T) {
	for _, tc := range []struct {
		name, ipv4, ipv6, problem, want string
		writes                          int
	}{
		{"already-disabled", "0", "0", "", "", 0},
		{"inherited-forwarding", "1", "1", "", "", 2},
		{"invalid", "0", "2", "", "IPV6_INVALID", 0},
		{"unreadable", "0", "1", "read", "IPV6_READ", 0},
		{"write-denied", "0", "1", "write", "IPV6_WRITE", 1},
		{"readback-not-zero", "0", "1", "readback", "IPV6_READBACK", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := map[string]string{"net/ipv4/ip_forward": tc.ipv4, "net/ipv6/conf/all/forwarding": tc.ipv6}
			writes := 0
			err := normalizeForwardingSettings(func(path string) (string, error) {
				v, ok := values[path]
				if !ok {
					t.Fatalf("unexpected setting: %s", path)
				}
				if tc.problem == "read" && strings.Contains(path, "ipv6") {
					return "", syscall.EACCES
				}
				return v, nil
			}, func(path string) error {
				writes++
				if tc.problem == "write" {
					return syscall.EROFS
				}
				if tc.problem != "readback" {
					values[path] = "0"
				}
				return nil
			})
			if (tc.want == "" && err != nil) || (tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want))) || writes != tc.writes {
				t.Fatalf("error=%v writes=%d", err, writes)
			}
		})
	}
}

func TestDirectForwardingVerification(t *testing.T) {
	for _, tc := range []struct{ ipv4, ipv6, want string }{
		{"0\n", "0\n", ""}, {"1\n", "0\n", "IPV4_ENABLED"}, {"0\n", "1\n", "IPV6_ENABLED"}, {"0", "invalid", "IPV6_INVALID"}, {"missing", "0", "IPV4_UNREADABLE"}, {"0", "missing", "IPV6_UNREADABLE"},
	} {
		err := verifyNetworkInventory(func(command string, args ...string) ([]byte, error) {
			if command == "ip" {
				if args[1] == "address" {
					return []byte(`[{"ifindex":1,"ifname":"lo","flags":["LOOPBACK"],"link_type":"loopback","addr_info":[]}]`), nil
				}
				return []byte(`[]`), nil
			}
			if command != "cat" || len(args) != 1 {
				t.Fatalf("unexpected command %s %v", command, args)
			}
			value := tc.ipv4
			if args[0] == "/proc/sys/net/ipv6/conf/all/forwarding" {
				value = tc.ipv6
			} else if args[0] != "/proc/sys/net/ipv4/ip_forward" {
				t.Fatal(args)
			}
			if value == "missing" {
				return nil, syscall.ENOENT
			}
			return []byte(value), nil
		}, false)
		if (tc.want == "" && err != nil) || (tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "P6_NETWORK_FORWARDING_UNVERIFIED"))) {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
}

func TestDirectForwardingRejectsUnmappedCaller(t *testing.T) {
	if err := normalizeDirectNetwork(nil, Mapping{}); err == nil {
		t.Fatal("invalid caller accepted")
	}
}
