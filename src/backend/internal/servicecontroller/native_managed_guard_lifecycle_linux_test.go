//go:build linux

package servicecontroller

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nelvi/internal/networkgateway"
)

// Real filesystem identity tests, not firewall or Docker Desktop attestation.
func TestManagedNativeGuardGenerationLifecycle(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("root ownership fixture")
	}
	const raw = "nelvi.native-egress-guard/v1\n9.9.9.9\n192.168.0.0/16\n"
	for _, change := range []string{"heartbeat", "stale", "content", "new generation", "socket replaced", "directory replaced", "cancelled"} {
		t.Run(change, func(t *testing.T) {
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			dir, err := os.MkdirTemp("", "nelvi-guard-")
			must(err)
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			must(os.Chmod(dir, 0750))
			private := filepath.Join(dir, "private")
			must(os.Mkdir(private, 0750))
			state, socket := filepath.Join(dir, "guard-state"), filepath.Join(private, "egress.sock")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if _, _, _, _, err = loadManagedEgressAt(ctx, dir); err == nil {
				t.Fatal("missing guard accepted")
			}
			listen := func() {
				l, e := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
				must(e)
				l.SetUnlinkOnClose(false)
				t.Cleanup(func() { _ = l.Close() })
				must(os.Chown(socket, 65532, 65532))
				must(os.Chmod(socket, 0660))
			}
			listen()
			if _, _, _, _, err = loadManagedEgressAt(ctx, dir); err == nil {
				t.Fatal("socket without guard accepted")
			}
			must(os.WriteFile(state, []byte(raw), 0600))
			dns, denied, path, verify, err := loadManagedEgressAt(ctx, dir)
			must(err)
			policy, err := networkgateway.NewHostBoundNativePublicEgress(dns, denied, path, verify)
			must(err)
			must(policy.VerifyHostSocket())
			must(verify(ctx))
			switch change {
			case "heartbeat":
				now := time.Now()
				must(os.Chtimes(state, now, now))
			case "stale":
				old := time.Now().Add(-4 * time.Second)
				must(os.Chtimes(state, old, old))
			case "content":
				must(os.WriteFile(state, []byte(raw+"10.0.0.0/8\n"), 0600))
			case "new generation":
				must(os.Rename(state, state+".old"))
				must(os.WriteFile(state, []byte(raw), 0600))
			case "socket replaced":
				must(os.Rename(socket, socket+".old"))
				listen()
			case "directory replaced":
				must(os.Rename(dir, dir+".old"))
				t.Cleanup(func() { _ = os.RemoveAll(dir + ".old") })
				must(os.Mkdir(dir, 0750))
			case "cancelled":
				cancel()
			}
			guardErr, socketErr := verify(ctx), policy.VerifyHostSocket()
			if change == "heartbeat" {
				must(guardErr)
				must(socketErr)
			} else if guardErr == nil && socketErr == nil {
				t.Fatal("lost or changed authority accepted")
			}
		})
	}
}
