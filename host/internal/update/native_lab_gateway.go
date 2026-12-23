//go:build nelvi_native_lab

package update

// The DEV Lab uses the existing Native Gateway image and the existing DinD
// Egress guard. Its transport volume is isolated from production authority.
import (
	"encoding/json"
	"errors"
	"fmt"
	"nelvi.host/internal/services/native-runtime/sandbox"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"
)

const labGatewayRole = "native-gateway-lab"
const labEgressLabel = "org.nelvi.native.lab-egress"
const labGatewayPeer = "/usr/local/bin/nelvi-native-lab-gateway-peer"

func (l *nativeLab) gatewayName() string   { return l.name + "-gateway" }
func (l *nativeLab) gatewayVolume() string { return l.name + "-gateway-control" }

func (l *nativeLab) guardAvailable() error {
	if e := CheckNativeEgressHost(l.ctx, l.cli, "", "", dinDEgressGID); e != nil {
		return e
	}
	o, e := getDinDOuter(l.ctx, l.cli, l.cli.InnerContainer)
	if e != nil || o.ID != l.outer || !dinDHasManagedGuard(o) {
		return errors.New("existing DinD Egress guard not installed")
	}
	_, e = l.cli.RunHost(l.ctx, "exec", l.outer, "/usr/local/lib/nelvi-native-egress/supervise", "--wait-ready")
	if e != nil {
		return errors.New("existing DinD Egress guard not ready")
	}
	return l.check()
}
func (l *nativeLab) gatewayImage(raw string) (labImage, error) {
	im, e := labDecodeOne[labImage](raw)
	if e != nil {
		return im, e
	}
	p := NativeV2Candidate{Component: "native-gateway-system", SourceSHA256: im.Config.Labels["org.nelvi.native.v2-source"]}
	got, e := parseNativeV2Candidate(raw, im.Config.Labels["org.nelvi.version"], l.arch, p)
	if e != nil || got != im.ID || (im.Config.Labels[labLabel] != "" && !l.labelsOK(im.Config.Labels)) {
		return im, errors.New("lab Gateway image ownership invalid")
	}
	return im, nil
}
func (l *nativeLab) gatewayContainer() (labContainer, labImage, error) {
	var c labContainer
	var im labImage
	id, e := l.run("ps", "-a", "--no-trunc", "--filter", "name=^/"+l.gatewayName()+"$", "--format", "{{.ID}}")
	if e != nil || id == "" {
		return c, im, e
	}
	if !labHash.MatchString(id) {
		return c, im, errors.New("ambiguous lab Gateway")
	}
	raw, e := l.run("inspect", id)
	if e != nil {
		return c, im, e
	}
	c, e = labDecodeOne[labContainer](raw)
	if e != nil || c.ID != id || !l.labelsOK(c.Config.Labels) {
		return c, im, errors.New("lab Gateway owner invalid")
	}
	image, e := l.run("image", "inspect", c.Image)
	if e != nil {
		return c, im, e
	}
	im, e = l.gatewayImage(image)
	if e != nil {
		return c, im, e
	}
	raw, e = l.policyEvidence(raw, labGatewayRole, "native-gateway-system", false)
	if e != nil {
		return c, im, e
	}
	got, e := verifyNativeV2GatewayPolicyAt(raw, l.owner, l.gatewayName(), l.gatewayVolume(), im.ID, im.Config.Env, true, true, l.guardPath())
	if e == nil {
		c.labGuard = true
	} else {
		// Exact legacy Lab policy is accepted only to retire its old mount.
		got, e = verifyNativeV2GatewayPolicy(raw, l.owner, l.gatewayName(), l.gatewayVolume(), im.ID, im.Config.Env, true, true)
	}
	if e != nil || got != id {
		return c, im, errors.New("lab Gateway policy invalid")
	}
	return c, im, nil
}
func (l *nativeLab) buildGateway() (string, error) {
	if e := l.check(); e != nil {
		return "", e
	}
	stage, hash, e := prepareNativeGatewayContext(l.ctx, l.root)
	if e != nil {
		return "", e
	}
	defer os.RemoveAll(stage)
	p := NativeV2Candidate{Component: "native-gateway-system", SourceSHA256: hash}
	tag, id, e := ensureCanonicalNativeImage(l.ctx, l.cli, l.daemon, l.release, l.arch, p, stage, nil, l.dir, nil)
	if e != nil {
		return "", e
	}
	if e = l.check(); e != nil {
		return "", e
	}
	raw, e := l.cli.Run(l.ctx, "image", "inspect", tag)
	if e != nil {
		return "", e
	}
	verified, e := parseNativeV2Candidate(raw, l.release, l.arch, p)
	if e != nil || verified != id {
		return "", errors.New("lab Gateway image changed")
	}

	return id, l.check()
}
func (l *nativeLab) removeGateway(c labContainer, users []string) error {
	if c.ID == "" {
		return nil
	}
	cur, _, e := l.gatewayContainer()
	if e != nil || cur.ID != c.ID {
		return errors.New("lab Gateway changed")
	}
	if e = l.volume(l.gatewayVolume(), "native-gateway-control", false, append(slices.Clone(users), cur.ID)); e != nil {
		return e
	}
	if cur.State.Running {
		if _, e = l.run("stop", "--time", "15", cur.ID); e != nil {
			return e
		}
	}
	cur, _, e = l.gatewayContainer()
	if e != nil || cur.ID != c.ID || cur.State.Running {
		return errors.New("lab Gateway stop unverified")
	}
	_, e = l.run("rm", cur.ID)
	return e
}
func (l *nativeLab) setupGateway(runtime labContainer) error {
	var users []string
	if runtime.ID != "" && runtime.gatewayEnabled {
		users = append(users, runtime.ID)
	}
	c, im, e := l.gatewayContainer()
	if e != nil {
		return e
	}
	id, e := l.buildGateway()
	if e != nil {
		return e
	}
	if c.ID != "" && (!c.labGuard || im.ID != id || (c.State.Running && l.verifyGatewayMount(c) != nil)) {
		if e = l.removeGateway(c, users); e != nil {
			return e
		}
		c = labContainer{}
	}
	if c.ID == "" {
		if e = l.volume(l.gatewayVolume(), "native-gateway-control", len(users) == 0, users); e != nil {
			return e
		}
		args := nativeV2GatewayArgsAt(l.owner, l.gatewayName(), l.gatewayVolume(), id, l.guardPath())
		for i := range args {
			if args[i] == "org.nelvi.component=native-gateway-system" {
				args[i] = "org.nelvi.component=" + labGatewayRole
			}
		}
		args = append(args[:len(args)-1], l.labelArgs()...)
		args = append(args, id)
		got, e := l.run(args...)
		if e != nil || !labHash.MatchString(got) {
			return errors.New("lab Gateway creation failed")
		}
		c, _, e = l.gatewayContainer()
		if e != nil || c.ID != got || c.State.Running {
			return errors.New("lab Gateway create unverified")
		}
	}
	if e = l.volume(l.gatewayVolume(), "native-gateway-control", false, append(slices.Clone(users), c.ID)); e != nil {
		return e
	}
	if !c.State.Running {
		if _, e = l.run("start", c.ID); e != nil {
			return e
		}
	}
	if e = l.verifyGatewayMount(c); e != nil {
		return e
	}
	// The control socket is served by the same Gateway used in production.
	// Lease creation performs its independent peer/socket and guard checks.
	return nil
}

// Collect the Inner Docker network deny inventory. The existing Egress guard
// independently denies its DinD interfaces/routes and invalidates leases on
// topology or firewall changes; this snapshot never replaces those checks.
func (l *nativeLab) gatewayDenied() ([]netip.Prefix, error) {
	list := func() ([]string, error) {
		raw, e := l.run("network", "ls", "--no-trunc", "--quiet")
		if e != nil {
			return nil, e
		}
		ids := strings.Fields(raw)
		slices.Sort(ids)
		if len(ids) == 0 || len(ids) > 256 {
			return nil, errors.New("lab Gateway inventory unavailable")
		}
		for i, id := range ids {
			if !labHash.MatchString(id) || i > 0 && ids[i-1] == id {
				return nil, errors.New("lab Gateway inventory invalid")
			}
		}
		return ids, nil
	}
	ids, e := list()
	if e != nil {
		return nil, e
	}
	raw, e := l.run(append([]string{"network", "inspect"}, ids...)...)
	if e != nil || len(raw) > 8<<20 {
		return nil, errors.New("lab Gateway network inspection failed")
	}
	var rows []struct {
		ID     string `json:"Id"`
		Driver string
		IPAM   struct {
			Config []struct {
				Subnet, Gateway    string
				AuxiliaryAddresses map[string]string
			}
		}
		Containers map[string]struct{ IPv4Address string }
	}
	if json.Unmarshal([]byte(raw), &rows) != nil || len(rows) != len(ids) {
		return nil, errors.New("lab Gateway network inventory incomplete")
	}
	denied := map[netip.Prefix]bool{netip.MustParsePrefix("127.0.0.0/8"): true}
	add := func(raw string, host bool) error {
		if raw == "" {
			return errors.New("missing network address")
		}
		p, e := netip.ParsePrefix(raw)
		if host {
			if a, ae := netip.ParseAddr(raw); ae == nil {
				p = netip.PrefixFrom(a, a.BitLen())
				e = nil
			}
		}
		if e != nil || p.Addr().Is4In6() || p.Bits() == 0 {
			return errors.New("invalid network address")
		}
		if p.Addr().Is4() {
			denied[p.Masked()] = true
			if host {
				denied[netip.PrefixFrom(p.Addr(), 32)] = true
			}
		}
		if len(denied) > 4096 {
			return errors.New("network inventory too large")
		}
		return nil
	}
	var observed []string
	bridge := false
	for _, n := range rows {
		observed = append(observed, n.ID)
		switch n.Driver {
		case "bridge":
			bridge = true
			if len(n.IPAM.Config) == 0 {
				return nil, errors.New("bridge inventory missing")
			}
		case "host", "null":
			if len(n.IPAM.Config) != 0 {
				return nil, errors.New("unexpected network inventory")
			}
		default:
			return nil, errors.New("unsupported Inner Docker network driver")
		}
		for _, p := range n.IPAM.Config {
			if e = add(p.Subnet, false); e != nil {
				return nil, e
			}
			if p.Gateway != "" {
				if e = add(p.Gateway, true); e != nil {
					return nil, e
				}
			}
			for _, a := range p.AuxiliaryAddresses {
				if e = add(a, true); e != nil {
					return nil, e
				}
			}
		}
		for id, p := range n.Containers {
			if !labHash.MatchString(id) {
				return nil, errors.New("invalid network endpoint")
			}
			if p.IPv4Address == "" {
				if n.Driver == "bridge" {
					return nil, errors.New("bridge address missing")
				}
				continue
			}
			if e = add(p.IPv4Address, true); e != nil {
				return nil, e
			}
		}
	}
	slices.Sort(observed)
	after, e := list()
	if e != nil || !bridge || !slices.Equal(ids, observed) || !slices.Equal(ids, after) {
		return nil, errors.New("Inner Docker network inventory changed")
	}
	out := make([]netip.Prefix, 0, len(denied))
	for p := range denied {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b netip.Prefix) int { return strings.Compare(a.String(), b.String()) })
	return out, nil
}
func (l *nativeLab) attachGateway(c labContainer, id sandbox.ProviderIdentity) error {
	if !c.gatewayEnabled {
		return errors.New("lab Gateway not configured; rebuild with existing DinD Egress guard")
	}
	gateway, _, e := l.gatewayContainer()
	if e != nil || gateway.ID == "" || !gateway.State.Running {
		return errors.New("lab Gateway not running")
	}
	if e = l.verifyGatewayMount(gateway); e != nil {
		return e
	}
	var obs labObservation
	if e = l.action(c, id, "native-gateway-network", &obs); e != nil {
		return e
	}
	if obs.Found && obs.Identity == id && obs.GatewayAttached && obs.GatewaySocket != nil {
		return nil
	}
	if obs.GatewaySocket != nil {
		return errors.New("previous lab Gateway lease draining; retry start")
	}
	denied, e := l.gatewayDenied()
	if e != nil {
		return e
	}
	raw, e := json.Marshal(struct {
		Identity sandbox.ProviderIdentity
		Denied   []netip.Prefix
	}{id, denied})
	if e != nil || len(raw) > 65536 {
		return errors.New("lab Gateway request too large")
	}
	// No socket or network authority is added to the application. The root-only
	// peer holds the existing renewable Gateway lease within the Native Runtime.
	if _, e = l.run("exec", "-d", c.ID, labGatewayPeer, string(raw)); e != nil {
		return e
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if e = l.action(c, id, "native-gateway-network", &obs); e != nil {
			return e
		}
		if obs.Found && obs.Identity == id && obs.GatewayAttached && obs.GatewaySocket != nil {
			return nil
		}
		select {
		case <-l.ctx.Done():
			return l.ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	// Peer failure is recorded in the root-owned runtime directory.
	diagnostic, _ := l.run("exec", c.ID, "cat", "/run/nelvi-lab-egress-"+id.SessionID+".log")
	return fmt.Errorf("lab Gateway lease not attached: %s", strings.TrimSpace(diagnostic))
}

func (l *nativeLab) reportGateway(c labContainer, id sandbox.ProviderIdentity) {
	var obs labObservation
	if c.gatewayEnabled && l.action(c, id, "native-gateway-network", &obs) == nil && obs.Found && obs.Identity == id && obs.GatewayAttached && obs.GatewaySocket != nil {
		fmt.Println("NATIVE_LAB_EGRESS_ATTACHED")
		return
	}
	fmt.Println("NATIVE_LAB_EGRESS_OFFLINE")
}
func labGraphicsProtocol(mode string) string {
	if mode == "nelvi-ngs-v1" {
		return mode
	}
	return "nelvi-rfb"
}
func (l *nativeLab) firefoxReady(c labContainer, id sandbox.ProviderIdentity, protocol string) error {
	if c.gatewayEnabled {
		if e := l.attachGateway(c, id); e != nil {
			fmt.Fprintf(os.Stderr, "NATIVE_LAB_EGRESS_OFFLINE: %v\n", e)
			fmt.Printf("NATIVE_LAB_FIREFOX_READY session=%s protocol=%s (offline; Gateway attachment failed)\n", id.SessionID, labGraphicsProtocol(protocol))
			return nil
		}
		fmt.Println("NATIVE_LAB_EGRESS_ATTACHED")
	} else {
		fmt.Println("NATIVE_LAB_EGRESS_OFFLINE: existing DinD Egress guard unavailable")
	}
	fmt.Printf("NATIVE_LAB_FIREFOX_READY session=%s protocol=%s (window and graphics ready; interactive acceptance separate)\n", id.SessionID, labGraphicsProtocol(protocol))
	return nil
}
