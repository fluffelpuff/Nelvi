//go:build linux

package sandbox

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// No external device or gateway is installed. Only local output can reach the
// existing session relay. The application cannot administer these rules.
const guestNetworkRules = `table ip nelvi_guest {
 chain redirect_out {
  type nat hook output priority -100; policy accept;
  ip daddr 127.0.0.1 udp dport 53 redirect to :1053
  ip daddr 127.0.0.1 tcp dport 53 redirect to :1053
  ip daddr != 127.0.0.0/8 tcp dport { 80, 443 } redirect to :1080
 }
 chain filter_out {
  type filter hook output priority 0; policy drop;
  oifname "lo" ip daddr 127.0.0.0/8 accept
 }
 chain filter_in {
  type filter hook input priority 0; policy drop;
  iifname "lo" accept
 }
 chain forward_guard {
  type filter hook forward priority 0; policy drop;
 }
}`

type guestNetworkNamespace struct{ user, net *os.File }

func (n guestNetworkNamespace) close() { n.user.Close(); n.net.Close() }
func openGuestNetwork(pid int) (guestNetworkNamespace, error) {
	var n guestNetworkNamespace
	if pid <= 0 {
		return n, errors.New("P6_NETWORK_PID_INVALID")
	}
	base := fmt.Sprintf("/proc/%d/ns/", pid)
	var e error
	n.user, e = os.Open(base + "user")
	if e != nil {
		return n, e
	}
	n.net, e = os.Open(base + "net")
	if e != nil {
		n.user.Close()
		return n, e
	}
	ok := false
	defer func() {
		if !ok {
			n.close()
		}
	}()
	for name, f := range map[string]*os.File{"user": n.user, "net": n.net} {
		st, e := f.Stat()
		if e != nil {
			return n, e
		}
		own, e := os.Stat("/proc/self/ns/" + name)
		if e != nil || os.SameFile(st, own) {
			return n, errors.New("P6_NETWORK_NAMESPACE_SHARED")
		}
		current, e := os.Stat(base + name)
		if e != nil || !os.SameFile(st, current) {
			return n, errors.New("P6_NETWORK_NAMESPACE_CHANGED")
		}
	}
	// NS_GET_USERNS: the network namespace must belong to this child's user
	// namespace, never the outer manager or a sibling. No outer NET_ADMIN.
	fd, _, errno := syscall.Syscall(syscall.SYS_IOCTL, n.net.Fd(), 0xb701, 0)
	if errno != 0 {
		return n, errno
	}
	owner := os.NewFile(fd, "net-owner")
	defer owner.Close()
	a, e := owner.Stat()
	if e != nil {
		return n, e
	}
	b, e := n.user.Stat()
	if e != nil || !os.SameFile(a, b) {
		return n, errors.New("P6_NETWORK_NAMESPACE_OWNER")
	}
	ok = true
	return n, nil
}
func (n guestNetworkNamespace) run(ctx context.Context, input, command string, args ...string) ([]byte, error) {
	argv := append([]string{"--user=/proc/self/fd/3", "--net=/proc/self/fd/4", "--setuid=0", "--setgid=0", command}, args...)
	cmd := exec.CommandContext(ctx, "nsenter", argv...)
	cmd.ExtraFiles = []*os.File{n.user, n.net}
	cmd.Stdin = strings.NewReader(input)
	raw, e := cmd.Output()
	if e != nil || len(raw) > 1<<20 {
		return nil, fmt.Errorf("P6_NETWORK_NAMESPACE_COMMAND: %s: %w", command, errors.Join(e, ctx.Err()))
	}
	return raw, nil
}

// Hash the complete kernel-returned ruleset, including rule expressions, not
// just chain names. Metainfo is not part of the rules. No counters are used.
func guestRulesProof(raw []byte, empty bool) (string, error) {
	var doc struct {
		NFT []map[string]json.RawMessage `json:"nftables"`
	}
	if json.Unmarshal(raw, &doc) != nil || doc.NFT == nil {
		return "", errors.New("P6_NETWORK_RULES_INVALID")
	}
	chains := map[string]struct {
		Type, Hook, Policy string
		Prio               int
		Rules              int
	}{"redirect_out": {"nat", "output", "accept", -100, 3}, "filter_out": {"filter", "output", "drop", 0, 1}, "filter_in": {"filter", "input", "drop", 0, 1}, "forward_guard": {"filter", "forward", "drop", 0, 0}}
	seen := map[string]bool{}
	counts := map[string]int{}
	tables := 0
	normalized := []map[string]any{}
	for _, item := range doc.NFT {
		if len(item) != 1 {
			return "", errors.New("P6_NETWORK_RULES_INVALID")
		}
		for kind, body := range item {
			if kind == "metainfo" {
				continue
			}
			if empty {
				return "", errors.New("P6_NETWORK_RULES_EXIST")
			}
			var v map[string]any
			if json.Unmarshal(body, &v) != nil || v["family"] != "ip" {
				return "", errors.New("P6_NETWORK_RULES_INVALID")
			}
			switch kind {
			case "table":
				if v["name"] != "nelvi_guest" {
					return "", errors.New("P6_NETWORK_RULES_TABLE")
				}
				tables++
			case "chain":
				name, _ := v["name"].(string)
				want, ok := chains[name]
				if !ok || seen[name] || v["table"] != "nelvi_guest" || v["type"] != want.Type || v["hook"] != want.Hook || v["policy"] != want.Policy || v["prio"] != float64(want.Prio) {
					return "", errors.New("P6_NETWORK_RULES_CHAIN")
				}
				seen[name] = true
			case "rule":
				name, _ := v["chain"].(string)
				_, ok := chains[name]
				expressions, valid := v["expr"].([]any)
				if !ok || !valid || len(expressions) == 0 || v["table"] != "nelvi_guest" {
					return "", errors.New("P6_NETWORK_RULES_RULE")
				}
				counts[name]++
			default:
				return "", errors.New("P6_NETWORK_RULES_UNEXPECTED")
			}
			normalized = append(normalized, map[string]any{kind: v})
		}
	}
	if !empty {
		if tables != 1 || len(seen) != len(chains) {
			return "", errors.New("P6_NETWORK_RULES_MISSING")
		}
		for name, want := range chains {
			if counts[name] != want.Rules {
				return "", errors.New("P6_NETWORK_RULES_COUNT")
			}
		}
	}
	canonical, e := json.Marshal(normalized)
	if e != nil {
		return "", e
	}
	return fmt.Sprintf("%x", sha256.Sum256(canonical)), nil
}
func configureGuestNetwork(ctx context.Context, pid int) (string, error) {
	n, e := openGuestNetwork(pid)
	if e != nil {
		return "", e
	}
	defer n.close()
	raw, e := n.run(ctx, "", "nft", "-j", "list", "ruleset")
	if e != nil {
		return "", e
	}
	if _, e = guestRulesProof(raw, true); e != nil {
		return "", e
	}
	if _, e = n.run(ctx, guestNetworkRules, "nft", "-f", "-"); e != nil {
		return "", e
	}
	if _, e = n.run(ctx, "", "ip", "-4", "route", "add", "default", "dev", "lo", "scope", "link", "src", "127.0.0.1"); e != nil {
		return "", e
	}
	raw, e = n.run(ctx, "", "nft", "-j", "list", "ruleset")
	if e != nil {
		return "", e
	}
	proof, e := guestRulesProof(raw, false)
	if e != nil {
		return "", e
	}
	if e = verifyGuestNetwork(ctx, pid, proof); e != nil {
		return "", e
	}
	return proof, nil
}
func verifyGuestNetwork(ctx context.Context, pid int, proof string) error {
	if !digest.MatchString(proof) {
		return errors.New("P6_NETWORK_RULES_PROOF_MISSING")
	}
	n, e := openGuestNetwork(pid)
	if e != nil {
		return e
	}
	defer n.close()
	if e = verifyNetworkInventory(func(command string, args ...string) ([]byte, error) { return n.run(ctx, "", command, args...) }, true); e != nil {
		return e
	}
	raw, e := n.run(ctx, "", "nft", "-j", "list", "ruleset")
	if e != nil {
		return e
	}
	actual, e := guestRulesProof(raw, false)
	if e != nil || actual != proof {
		return errors.New("P6_NETWORK_RULES_CHANGED")
	}
	return ctx.Err()
}
