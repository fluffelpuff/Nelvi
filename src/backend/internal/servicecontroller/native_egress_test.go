package servicecontroller

import (
	"context"
	"errors"
	"io"
	"nelvi/internal/nar"
	"nelvi/internal/runtimeprovider"
	"net"
	"net/netip"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNativeEgressFailureBackoffAndBound(t *testing.T) {
	for i, want := range []time.Duration{250 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second, 30 * time.Second} {
		if got := nativeEgressRetryDelay(i); got != want {
			t.Fatalf("failure %d: %s != %s", i, got, want)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan int, 16)
	done := make(chan struct{})
	go func() {
		runNativeEgressPool(ctx, 8, func(slot int) error { started <- slot; return errors.New("test worker crash") })
		close(done)
	}()
	seen := map[int]bool{}
	deadline := time.After(950 * time.Millisecond)
	for len(seen) < 8 {
		select {
		case slot := <-started:
			if seen[slot] {
				t.Fatalf("slot %d restarted before backoff", slot)
			}
			seen[slot] = true
		case <-deadline:
			t.Fatal("initial pool did not start")
		}
	}
	select {
	case slot := <-started:
		t.Fatalf("slot %d restarted too soon", slot)
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("backoff did not cancel")
	}
}

func TestNativeEgressExecWaitAllowsEOFBeforeKill(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", "cat >/dev/null")
	cmd.WaitDelay = time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = in.Close()
	if err = waitNativeEgressExec(cmd, cancel); err != nil {
		t.Fatalf("graceful EOF failed: %v", err)
	}
	if ctx.Err() != nil {
		t.Fatal("killed CLI instead of waiting for EOF")
	}
}

func TestNativeEgressIdleWorkerAndRevocation(t *testing.T) {
	for _, send := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		a, b := net.Pipe()
		called := make(chan string, 1)
		done := make(chan error, 1)
		go func() {
			done <- serveNativeEgressWorker(ctx, &nativeEgressPipe{Reader: a, Writer: a, closeFn: func() { _ = a.Close() }}, func(stream io.ReadWriteCloser) error {
				var buf [3]byte
				_, err := io.ReadFull(stream, buf[:])
				called <- string(buf[:])
				return err
			})
		}()
		select {
		case <-called:
			t.Fatal("idle worker used a SOCKS attempt")
		case <-time.After(20 * time.Millisecond):
		}
		if send {
			_ = b.SetWriteDeadline(time.Now().Add(time.Second))
			if _, err := b.Write([]byte{5, 1, 0}); err != nil {
				t.Fatal(err)
			}
			select {
			case got := <-called:
				if got != string([]byte{5, 1, 0}) {
					t.Fatalf("unexpected bytes %v", []byte(got))
				}
			case <-time.After(time.Second):
				t.Fatal("worker did not forward greeting")
			}
		}
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("worker not drained")
		}
		_ = b.Close()
	}
}

func TestNativeEgressPoolAndActionCancellation(t *testing.T) {
	c := &DockerController{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	id := "session-" + strings.Repeat("b", 24)
	if !c.claimNativeEgress(id, cancel) {
		t.Fatal("claim failed")
	}
	started := make(chan struct{}, 8)
	done := make(chan struct{})
	go func() {
		runNativeEgressPool(ctx, 8, func(_ int) error { started <- struct{}{}; <-ctx.Done(); return ctx.Err() })
		close(done)
	}()
	for i := 0; i < 8; i++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("worker not started")
		}
	}
	// Revocation must stop the workers even before Docker confirms termination.
	if _, err := c.NativeFixtureAction(context.Background(), id, runtimeprovider.ActionRequest{Action: "terminate"}); err == nil {
		t.Fatal("unconfigured daemon should reject terminate")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("pool not drained")
	}
	if c.claimNativeEgress(id, nil) {
		t.Fatal("claim released before owner drains")
	}
	c.releaseNativeEgress(id)
	if !c.claimNativeEgress(id, nil) {
		t.Fatal("claim not available")
	}
}

func TestNativeEgressBinding(t *testing.T) {
	pin := "sha256:" + strings.Repeat("a", 64)
	s := runtimeprovider.Session{ID: "session-" + strings.Repeat("b", 24), AppID: "org.example.app", UserID: "user1", OrganizationID: "org1", State: runtimeprovider.SessionRunning, Native: &runtimeprovider.NativeAppBinding{ArtifactSHA256: strings.Repeat("c", 64), Spec: nar.NativeAppSpec{Image: "registry.example/app@" + pin, Network: "public-internet", CPUMilli: 1000, MemoryMiB: 1024, PIDs: 256}}}
	n := &nativeInspection{Image: pin}
	n.State.Running = true
	n.HostConfig.NetworkMode = "none"
	n.Config.Labels = map[string]string{nativeNetworkLabel: "public-internet", componentLabel: nativeInstalledComponent, instanceIDLabel: s.ID, serviceIDLabel: s.AppID, userIDLabel: s.UserID, organizationIDLabel: s.OrganizationID, nativeArtifactLabel: s.Native.ArtifactSHA256, nativeImageLabel: s.Native.Spec.Image, nativeCPUlabel: "1000", nativeMemoryLabel: "1024", nativePIDsLabel: "256"}
	if !nativeEgressMatches(s, n, pin) {
		t.Fatal("valid binding rejected")
	}
	for _, label := range []string{nativeNetworkLabel, componentLabel, instanceIDLabel, serviceIDLabel, userIDLabel, organizationIDLabel, nativeArtifactLabel, nativeImageLabel, nativeCPUlabel, nativeMemoryLabel, nativePIDsLabel} {
		old := n.Config.Labels[label]
		n.Config.Labels[label] = "wrong"
		if nativeEgressMatches(s, n, pin) {
			t.Fatalf("accepted wrong %s", label)
		}
		n.Config.Labels[label] = old
	}
	n.State.Paused = true
	if nativeEgressMatches(s, n, pin) {
		t.Fatal("paused accepted")
	}
	n.State.Paused = false
	n.HostConfig.NetworkMode = "bridge"
	if nativeEgressMatches(s, n, pin) {
		t.Fatal("bridge accepted")
	}
	n.HostConfig.NetworkMode = "none"
	s.Native.Spec.Network = "none"
	if nativeEgressMatches(s, n, pin) {
		t.Fatal("offline app accepted")
	}
}

func TestNativeEgressExclusiveClaimAndDrain(t *testing.T) {
	c := &DockerController{}
	id := "session-" + strings.Repeat("b", 24)
	var count atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if c.claimNativeEgress(id, nil) {
				count.Add(1)
			}
		}()
	}
	wg.Wait()
	if count.Load() != 1 {
		t.Fatalf("claims=%d", count.Load())
	}
	ctx, cancel := context.WithCancel(context.Background())
	tr := &nativeEgressTransport{ctx: ctx}
	if !tr.admitWorker() {
		t.Fatal("worker not admitted")
	}
	cancel()
	if tr.admitWorker() {
		t.Fatal("worker admitted after cancel")
	}
	done := make(chan struct{})
	go func() { tr.drainWorkers(); c.releaseNativeEgress(id); close(done) }()
	if c.claimNativeEgress(id, nil) {
		t.Fatal("claim released while worker still active")
	}
	tr.workerWG.Done()
	<-done
	if !c.claimNativeEgress(id, nil) {
		t.Fatal("claim not released after drain")
	}
}

func TestNativeEgressFailedConstructionReleasesClaim(t *testing.T) {
	c, _ := nativeTopologyFixture(t)
	item := runtimeprovider.Session{ID: "session-" + strings.Repeat("a", 24), ProviderID: "provider", RuntimeKind: "native-linux", OrganizationID: "org", UserID: "user", AppID: "org.example.app", State: runtimeprovider.SessionRunning, Native: &runtimeprovider.NativeAppBinding{BundleID: "bundle", ArtifactSHA256: strings.Repeat("b", 64), AuthSessionSHA256: strings.Repeat("c", 64), AppInstanceID: "instance", WindowID: "window", WindowType: "main", Spec: nar.NativeAppSpec{Image: "registry.example/app@sha256:" + strings.Repeat("d", 64), CPUMilli: 1000, MemoryMiB: 1024, PIDs: 256, Network: "public-internet", Persistence: "none"}}}
	// No pinned daemon/image: constructor must fail before any network call.
	if tr, err := c.newNativeEgressTransport(context.Background(), item, netip.MustParseAddrPort("1.1.1.1:53"), []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")}, func(context.Context, runtimeprovider.Session) error { return nil }); err == nil || tr != nil {
		t.Fatal("unverified daemon accepted")
	}
	if !c.claimNativeEgress(item.ID, nil) {
		t.Fatal("failed constructor leaked lease claim")
	}
	c.releaseNativeEgress(item.ID)
}
