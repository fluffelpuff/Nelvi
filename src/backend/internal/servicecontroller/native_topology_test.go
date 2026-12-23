package servicecontroller

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

type nativeTopologyRunner struct {
	lists   []string
	inspect []byte
	calls   int
}

func (r *nativeTopologyRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	if len(args) < 2 || args[0] != "network" {
		return nil, errors.New("unexpected command")
	}
	switch args[1] {
	case "ls":
		if r.calls >= len(r.lists) {
			return nil, errors.New("unexpected list")
		}
		v := r.lists[r.calls]
		r.calls++
		return []byte(v), nil
	case "inspect":
		return r.inspect, nil
	default:
		return nil, errors.New("unexpected operation")
	}
}
func nativeTopologyFixture(t *testing.T) (*DockerController, *nativeTopologyRunner) {
	t.Helper()
	a := strings.Repeat("a", 64)
	b := strings.Repeat("b", 64)
	id := strings.Repeat("c", 64)
	inspect, err := json.Marshal([]any{map[string]any{"Id": a, "Driver": "bridge", "IPAM": map[string]any{"Config": []any{map[string]any{"Subnet": "45.1.2.0/24", "Gateway": "45.1.2.1", "AuxiliaryAddresses": map[string]string{"peer": "45.1.2.8"}}}}, "Containers": map[string]any{id: map[string]string{"IPv4Address": "45.1.2.10/24"}}}, map[string]any{"Id": b, "Driver": "null", "IPAM": map[string]any{"Config": []any{}}}})
	if err != nil {
		t.Fatal(err)
	}
	r := &nativeTopologyRunner{lists: []string{a + "\n" + b, b + "\n" + a}, inspect: inspect}
	c := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, r)
	return c, r
}
func TestNativeObservedInventory(t *testing.T) {
	c, _ := nativeTopologyFixture(t)
	got, err := c.nativeObservedInventory(context.Background(), []netip.Prefix{netip.MustParsePrefix("44.1.2.3/32")}, []string{"46.1.2.3/24", "127.0.0.1/8", "::1/128"})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"44.1.2.3/32", "45.1.2.0/24", "45.1.2.1/32", "45.1.2.8/32", "45.1.2.10/32", "46.1.2.3/32", "46.1.2.0/24"} {
		if !slices.Contains(got, netip.MustParsePrefix(raw)) {
			t.Errorf("missing %s", raw)
		}
	}
}
func TestNativeObservedInventoryFailsClosed(t *testing.T) {
	for _, kind := range []string{"missing-ingress", "invalid-ingress", "invalid-local", "missing-local-v4", "changed-list", "duplicate-list", "incomplete-inspection", "unknown-driver", "bad-subnet", "missing-endpoint", "duplicate-inspection"} {
		t.Run(kind, func(t *testing.T) {
			c, r := nativeTopologyFixture(t)
			ingress := []netip.Prefix{netip.MustParsePrefix("44.1.2.3/32")}
			local := []string{"46.1.2.3/24"}
			switch kind {
			case "missing-ingress":
				ingress = nil
			case "invalid-ingress":
				ingress = []netip.Prefix{netip.MustParsePrefix("44.1.2.3/24")}
			case "invalid-local":
				local = []string{"broken"}
			case "missing-local-v4":
				local = []string{"::1/128"}
			case "changed-list":
				r.lists[1] = strings.Repeat("a", 64)
			case "duplicate-list":
				r.lists[0] = strings.Repeat("a", 64) + "\n" + strings.Repeat("a", 64)
			case "incomplete-inspection":
				r.inspect = []byte("[]")
			case "unknown-driver":
				r.inspect = []byte(strings.ReplaceAll(string(r.inspect), `"bridge"`, `"macvlan"`))
			case "bad-subnet":
				r.inspect = []byte(strings.ReplaceAll(string(r.inspect), "45.1.2.0/24", "broken"))
			case "missing-endpoint":
				r.inspect = []byte(strings.ReplaceAll(string(r.inspect), "45.1.2.10/24", ""))
			case "duplicate-inspection":
				r.inspect = []byte(strings.ReplaceAll(string(r.inspect), strings.Repeat("b", 64), strings.Repeat("a", 64)))
			}
			if _, err := c.nativeObservedInventory(context.Background(), ingress, local); err == nil {
				t.Fatal("incomplete inventory accepted")
			}
		})
	}
}
