//go:build linux

package sandbox

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// The runtime and its APK workers have no routed network. The P6 gateway is
// a separately owned Unix transport; neither routes nor a veth into a guest
// are needed. Read kernel state before releasing the start barrier and fail closed on ambiguity.
func verifyDisconnectedNetwork(ctx context.Context, pid int) error {
	if pid <= 0 {
		return errors.New("P6_NETWORK_PID_INVALID")
	}
	n, err := openGuestNetwork(pid)
	if err != nil {
		return err
	}
	defer n.close()
	return verifyNetworkInventory(func(command string, args ...string) ([]byte, error) { return n.run(ctx, "", command, args...) }, false)
}

func verifyNetworkInventory(run func(string, ...string) ([]byte, error), transparent bool) error {
	raw, e := run("ip", "-j", "address", "show")
	if e != nil {
		return e
	}
	if e = checkDisconnectedInterfaces(raw); e != nil {
		return e
	}
	for _, family := range []string{"-4", "-6"} {
		raw, e = run("ip", "-j", family, "route", "show", "table", "all")
		if e != nil {
			return e
		}
		if e = checkGuestRoutes(raw, family, transparent && family == "-4"); e != nil {
			return e
		}
	}
	for _, setting := range directForwardingSettings {
		raw, e = run("cat", "/proc/sys/"+setting.path)
		if e != nil {
			return fmt.Errorf("P6_NETWORK_FORWARDING_UNVERIFIED: %w", fmt.Errorf("P6_NETWORK_FORWARDING_%s_UNREADABLE: %w", setting.family, e))
		}
		switch strings.TrimSpace(string(raw)) {
		case "0":
		case "1":
			return fmt.Errorf("P6_NETWORK_FORWARDING_UNVERIFIED: %w", fmt.Errorf("P6_NETWORK_FORWARDING_%s_ENABLED", setting.family))
		default:
			return fmt.Errorf("P6_NETWORK_FORWARDING_UNVERIFIED: %w", fmt.Errorf("P6_NETWORK_FORWARDING_%s_INVALID", setting.family))
		}
	}
	return nil
}

func loopbackPrefix(raw string, family string) bool {
	if a, e := netip.ParseAddr(raw); e == nil {
		return a.IsLoopback() && ((family == "-4" && a.Is4()) || (family == "-6" && a.Is6() && !a.Is4In6()))
	}
	p, e := netip.ParsePrefix(raw)
	if e != nil {
		return false
	}
	a := p.Masked().Addr()
	return a.IsLoopback() && ((family == "-4" && a.Is4() && p.Bits() >= 8) || (family == "-6" && a.Is6() && !a.Is4In6() && p.Bits() == 128))
}
func checkDisconnectedInterfaces(raw []byte) error {
	var links []struct {
		Index     int      `json:"ifindex"`
		Name      string   `json:"ifname"`
		Flags     []string `json:"flags"`
		LinkType  string   `json:"link_type"`
		Addresses []struct {
			Family string `json:"family"`
			Local  string `json:"local"`
			Prefix int    `json:"prefixlen"`
		} `json:"addr_info"`
	}
	if json.Unmarshal(raw, &links) != nil || len(links) == 0 {
		return errors.New("P6_NETWORK_INTERFACE_EVIDENCE_INVALID")
	}
	seen := map[string]bool{}
	indexes := map[int]bool{}
	for _, l := range links {
		if l.Index <= 0 || indexes[l.Index] || l.Name == "" || seen[l.Name] || l.Flags == nil || l.Addresses == nil {
			return errors.New("P6_NETWORK_INTERFACE_EVIDENCE_INVALID")
		}
		seen[l.Name] = true
		indexes[l.Index] = true
		if l.Name == "lo" {
			if l.LinkType != "loopback" || !slices.Contains(l.Flags, "LOOPBACK") {
				return errors.New("P6_NETWORK_LOOPBACK_UNVERIFIED")
			}
			for _, a := range l.Addresses {
				family := ""
				switch a.Family {
				case "inet":
					family = "-4"
				case "inet6":
					family = "-6"
				}
				if !loopbackPrefix(fmt.Sprintf("%s/%d", a.Local, a.Prefix), family) {
					return errors.New("P6_NETWORK_NONLOOPBACK_ADDRESS")
				}
			}
			continue
		}
		// P1-derived disconnected DEV exception: inert kernel default devices
		// confer no authorization. Any address, UP state or route still fails.
		switch l.Name {
		case "tunl0", "gre0", "gretap0", "erspan0", "sit0", "ip6tnl0", "ip6gre0", "ip_vti0", "ip6_vti0":
		default:
			return errors.New("P6_NETWORK_UNEXPECTED_INTERFACE")
		}
		if slices.Contains(l.Flags, "UP") || slices.Contains(l.Flags, "LOWER_UP") || len(l.Addresses) != 0 {
			return errors.New("P6_NETWORK_ACTIVE_TUNNEL")
		}
	}
	if !seen["lo"] {
		return errors.New("P6_NETWORK_LOOPBACK_UNVERIFIED")
	}
	return nil
}
func checkDisconnectedRoutes(raw []byte, family string) error {
	return checkGuestRoutes(raw, family, false)
}
func checkGuestRoutes(raw []byte, family string, transparent bool) error {
	var routes []map[string]json.RawMessage
	if json.Unmarshal(raw, &routes) != nil || routes == nil {
		return errors.New("P6_NETWORK_ROUTE_EVIDENCE_INVALID")
	}
	defaults := 0
	for _, r := range routes {
		str := func(k string) string {
			var s string
			if b, ok := r[k]; ok {
				_ = json.Unmarshal(b, &s)
			}
			return s
		}
		if transparent && str("dst") == "default" {
			if str("dev") != "lo" || str("scope") != "link" || str("prefsrc") != "127.0.0.1" || (str("table") != "" && str("table") != "main") || (str("type") != "" && str("type") != "unicast") {
				return errors.New("P6_NETWORK_DEFAULT_ROUTE_INVALID")
			}
			for k := range r {
				switch k {
				case "dst", "dev", "scope", "prefsrc", "table", "type", "flags", "protocol":
				default:
					return errors.New("P6_NETWORK_DEFAULT_ROUTE_INVALID")
				}
			}
			defaults++
			continue
		}
		if str("dev") != "lo" || !loopbackPrefix(str("dst"), family) {
			return errors.New("P6_NETWORK_NONLOOPBACK_ROUTE")
		}
		for _, k := range []string{"gateway", "via", "nexthops", "encap", "newdst", "nhid"} {
			if _, ok := r[k]; ok {
				return errors.New("P6_NETWORK_ROUTED_GATEWAY")
			}
		}
		if typ := str("type"); typ != "" && typ != "local" && typ != "broadcast" && typ != "unicast" {
			return errors.New("P6_NETWORK_ROUTE_TYPE")
		}
		if _, ok := r["prefsrc"]; ok && !loopbackPrefix(str("prefsrc"), family) {
			return errors.New("P6_NETWORK_ROUTE_SOURCE")
		}
	}
	if transparent && defaults != 1 {
		return errors.New("P6_NETWORK_DEFAULT_ROUTE_MISSING")
	}
	return nil
}

// ProviderNetworkEvidence describes the actual mapped process and private
// network namespace, not a permission or a second session record. The
// controller must pin the whole value throughout a gateway lease.
type ProviderNetworkEvidence struct {
	Epoch     string `json:"epoch"`
	Namespace string `json:"namespace"`
	MappedUID uint32 `json:"mappedUid"`
	MappedGID uint32 `json:"mappedGid"`
}

func networkEvidenceFor(r sessionRecord, epoch string) (ProviderNetworkEvidence, error) {
	if r.Epoch != epoch || !digest.MatchString(epoch) || !r.Mapping.valid() || uint64(r.Mapping.Base)%mappingSize != 0 || r.Provider == nil || !r.Provider.matches(r.Status.Binding) || r.PID <= 0 || !r.Status.ProcessStarted || !r.Status.GraphicsReady || r.Status.Phase != "graphics-ready" || r.Status.Exit != nil || r.Status.CleanupComplete || r.Namespaces["net"] == "" {
		return ProviderNetworkEvidence{}, errors.New("P6_GATEWAY_RUNTIME_IDENTITY_UNVERIFIED")
	}
	uid := r.Mapping.Base + 65532
	return ProviderNetworkEvidence{Epoch: epoch, Namespace: r.Namespaces["net"], MappedUID: uid, MappedGID: uid}, nil
}

func checkProviderNetworkCredentials(raw []byte, uid, gid uint32) error {
	seen := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		var expected uint32
		switch fields[0] {
		case "Uid:":
			expected = uid
		case "Gid:":
			expected = gid
		default:
			continue
		}
		if seen[fields[0]] || len(fields) != 5 {
			return errors.New("P6_GATEWAY_PROCESS_CREDENTIALS_UNVERIFIED")
		}
		seen[fields[0]] = true
		for _, field := range fields[1:] {
			n, e := strconv.ParseUint(field, 10, 32)
			if e != nil || uint32(n) != expected {
				return errors.New("P6_GATEWAY_PROCESS_CREDENTIALS_UNVERIFIED")
			}
		}
	}
	if !seen["Uid:"] || !seen["Gid:"] {
		return errors.New("P6_GATEWAY_PROCESS_CREDENTIALS_UNVERIFIED")
	}
	return nil
}

// Only the already authenticated manager control transport can request this
// evidence. Recheck the process and disconnected namespace both before and
// after the kernel inventory read; a terminal or paused session cannot renew.
func (m *Manager) ProviderNetwork(ctx context.Context, p ProviderIdentity) (ProviderObservation, error) {
	var out ProviderObservation
	if m == nil || !p.valid() {
		return out, errors.New("P6_GATEWAY_RUNTIME_IDENTITY_UNVERIFIED")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.lifecycle
	if l == nil || l.blocked || m.closing || m.installBlocked {
		return out, errors.New("P6_GATEWAY_RUNTIME_UNAVAILABLE")
	}
	r, ok := l.records[p.SessionID]
	if !ok || r.Provider == nil || *r.Provider != p || !r.PublicInternet {
		return out, errors.New("P6_GATEWAY_RUNTIME_OWNER_MISMATCH")
	}
	evidence, err := networkEvidenceFor(r, l.epoch)
	if err != nil {
		return out, err
	}
	verify := func() error {
		state, e := l.ownedState(ctx, r)
		if e != nil || state.Status != "running" || state.PID != r.PID {
			return errors.New("P6_GATEWAY_RUNTIME_NOT_RUNNING")
		}
		if e = l.checkPeers(r); e != nil {
			return e
		}
		raw, e := os.ReadFile("/proc/" + strconv.Itoa(r.PID) + "/status")
		if e != nil || len(raw) > 1<<20 {
			return errors.New("P6_GATEWAY_PROCESS_CREDENTIALS_UNVERIFIED")
		}
		if e = checkProviderNetworkCredentials(raw, evidence.MappedUID, evidence.MappedGID); e != nil {
			return e
		}
		return ctx.Err()
	}
	if err = verify(); err != nil {
		return out, err
	}
	if err = verifyGuestNetwork(ctx, r.PID, r.NetworkProof); err != nil {
		return out, err
	}
	if err = verify(); err != nil {
		return out, err
	}
	socket, err := providerGatewaySocket(p.SessionID, evidence.MappedUID)
	if err != nil {
		return out, err
	}
	if err = verify(); err != nil {
		return out, err
	}
	return ProviderObservation{Found: true, Identity: p, Status: r.copyStatus(), Network: &evidence, GatewaySocket: socket, GatewayAttached: socket != nil && l.gatewayRelays[p.SessionID].live() && l.gatewayRelays[p.SessionID].proof == *socket}, nil
}

// The runtime reads the exact session socket from the existing private,
// read-only gateway volume. This is attachment source evidence, not proof
// that the socket has been handed to the guest or that the relay is running.
type ProviderGatewaySocketEvidence struct {
	Device uint64 `json:"device"`
	Inode  uint64 `json:"inode"`
}

const providerGatewayDir = "/run/nelvi-native-gateway"

func openProviderGatewaySocket(dir, id string, uid uint32) (*os.File, *ProviderGatewaySocketEvidence, error) {
	if !sessionID.MatchString(id) || uid < 65536+65532 || uid%65536 != 65532 || uid == ^uint32(0) {
		return nil, nil, errors.New("P6_GATEWAY_SOCKET_BINDING_INVALID")
	}
	const oPath = 0x200000
	d, e := syscall.Open(dir, oPath|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if e != nil {
		return nil, nil, e
	}
	defer syscall.Close(d)
	var ds syscall.Stat_t
	if e = syscall.Fstat(d, &ds); e != nil || ds.Uid != 0 || ds.Gid != 0 || ds.Mode&07777 != 0700 {
		return nil, nil, errors.New("P6_GATEWAY_SOCKET_DIRECTORY_INVALID")
	}
	hash := sha256.Sum256([]byte("session\x00" + id))
	name := fmt.Sprintf("s-%x.sock", hash[:16])
	fd, e := syscall.Openat(d, name, oPath|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if errors.Is(e, syscall.ENOENT) {
		return nil, nil, nil
	}
	if e != nil {
		return nil, nil, e
	}
	f := os.NewFile(uintptr(fd), "scope-socket")
	var st syscall.Stat_t
	if e = syscall.Fstat(fd, &st); e != nil || st.Mode&syscall.S_IFMT != syscall.S_IFSOCK || st.Mode&07777 != 0600 || st.Uid != uid || st.Gid != uid || st.Ino == 0 {
		f.Close()
		return nil, nil, errors.New("P6_GATEWAY_SOCKET_IDENTITY_INVALID")
	}
	return f, &ProviderGatewaySocketEvidence{Device: uint64(st.Dev), Inode: st.Ino}, nil
}
func readProviderGatewaySocket(dir, id string, uid uint32) (*ProviderGatewaySocketEvidence, error) {
	f, first, e := openProviderGatewaySocket(dir, id, uid)
	if e != nil {
		return nil, e
	}
	if f != nil {
		defer f.Close()
	}
	g, again, e := openProviderGatewaySocket(dir, id, uid)
	if e != nil {
		return nil, e
	}
	if g != nil {
		defer g.Close()
	}
	if (first == nil) != (again == nil) || (first != nil && *first != *again) {
		return nil, errors.New("P6_GATEWAY_SOCKET_CHANGED")
	}
	return first, nil
}
func providerGatewaySocket(id string, uid uint32) (*ProviderGatewaySocketEvidence, error) {
	mount := func() (string, error) {
		raw, e := os.ReadFile("/proc/self/mountinfo")
		if e != nil {
			return "", e
		}
		return verifyPrivateReadOnlyMount(string(raw), providerGatewayDir)
	}
	original, e := mount()
	if e != nil {
		return nil, errors.New("P6_GATEWAY_READER_MOUNT_INVALID")
	}
	socket, e := readProviderGatewaySocket(providerGatewayDir, id, uid)
	if e != nil {
		return nil, e
	}
	again, e := mount()
	if e != nil || again != original {
		return nil, errors.New("P6_GATEWAY_READER_MOUNT_CHANGED")
	}
	return socket, nil
}

var directForwardingSettings = []struct{ family, path string }{
	{"IPV4", "net/ipv4/ip_forward"},
	{"IPV6", "net/ipv6/conf/all/forwarding"},
}

// This is called only by the mapped, trusted bootstrap before its final
// credentials and seccomp filter are applied. Verify ownership of its own net
// namespace and the original procfs handle before touching the two fixed
// namespaced tunables. No runtime/host sysctl or application input is used.
func normalizeDirectNetwork(dir *os.File, mapping Mapping) error {
	if dir == nil || os.Geteuid() != 0 || !mapping.valid() {
		return errors.New("NATIVE_DIRECT_NETWORK_SYSCTL_IDENTITY")
	}
	for _, name := range []string{"uid_map", "gid_map"} {
		raw, e := os.ReadFile("/proc/self/" + name)
		if e != nil || strings.Join(strings.Fields(string(raw)), " ") != fmt.Sprintf("0 %d %d", mapping.Base, mappingSize) {
			return errors.New("NATIVE_DIRECT_NETWORK_SYSCTL_MAPPING")
		}
	}
	var fs syscall.Statfs_t
	var st syscall.Stat_t
	if e := syscall.Fstatfs(int(dir.Fd()), &fs); e != nil || fs.Type != 0x9fa0 { // PROC_SUPER_MAGIC
		return errors.New("NATIVE_DIRECT_NETWORK_SYSCTL_FILESYSTEM")
	}
	if e := syscall.Fstat(int(dir.Fd()), &st); e != nil || st.Mode&syscall.S_IFMT != syscall.S_IFDIR {
		return errors.New("NATIVE_DIRECT_NETWORK_SYSCTL_HANDLE")
	}
	user, e := os.Open("/proc/self/ns/user")
	if e != nil {
		return fmt.Errorf("NATIVE_DIRECT_NETWORK_USERNS: %w", e)
	}
	defer user.Close()
	net, e := os.Open("/proc/self/ns/net")
	if e != nil {
		return fmt.Errorf("NATIVE_DIRECT_NETWORK_NETNS: %w", e)
	}
	defer net.Close()
	fd, _, errno := syscall.Syscall(syscall.SYS_IOCTL, net.Fd(), 0xb701, 0) // NS_GET_USERNS
	if errno != 0 {
		return fmt.Errorf("NATIVE_DIRECT_NETWORK_NETNS_OWNER: %w", errno)
	}
	owner := os.NewFile(fd, "net-owner")
	defer owner.Close()
	a, e := owner.Stat()
	if e != nil {
		return fmt.Errorf("NATIVE_DIRECT_NETWORK_NETNS_OWNER: %w", e)
	}
	b, e := user.Stat()
	if e != nil || !os.SameFile(a, b) {
		return errors.New("NATIVE_DIRECT_NETWORK_NETNS_OWNER")
	}
	return normalizeForwardingSettings(func(path string) (string, error) {
		fd, e := syscall.Openat(int(dir.Fd()), path, syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
		if e != nil {
			return "", e
		}
		f := os.NewFile(uintptr(fd), "forwarding")
		defer f.Close()
		raw, e := io.ReadAll(io.LimitReader(f, 32))
		return strings.TrimSpace(string(raw)), e
	}, func(path string) error {
		fd, e := syscall.Openat(int(dir.Fd()), path, syscall.O_WRONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
		if e != nil {
			return e
		}
		f := os.NewFile(uintptr(fd), "forwarding")
		n, e := f.WriteString("0\n")
		ce := f.Close()
		if e == nil && n != 2 {
			e = io.ErrShortWrite
		}
		return errors.Join(e, ce)
	})
}

func normalizeForwardingSettings(read func(string) (string, error), disable func(string) error) error {
	for _, setting := range directForwardingSettings {
		code := "NATIVE_DIRECT_NETWORK_FORWARDING_" + setting.family
		value, e := read(setting.path)
		if e != nil {
			return fmt.Errorf("%s_READ: %w", code, e)
		}
		switch value {
		case "0":
			continue
		case "1":
		default:
			return fmt.Errorf("%s_INVALID", code)
		}
		if e = disable(setting.path); e != nil {
			return fmt.Errorf("%s_WRITE: %w", code, e)
		}
		value, e = read(setting.path)
		if e != nil {
			return fmt.Errorf("%s_READBACK: %w", code, e)
		}
		if value != "0" {
			return fmt.Errorf("%s_READBACK", code)
		}
	}
	return nil
}
