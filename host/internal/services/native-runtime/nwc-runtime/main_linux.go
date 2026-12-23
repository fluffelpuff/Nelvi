//go:build linux && cgo && nelvi_xkb && nelvi_nwc_runtime

// The executable is built from the canonical NWC package and upstream XML
// catalog, and launched only by the mapped trusted bootstrap inside its app
// namespaces. The manager remains CGO-free.
package main

import (
	"context"
	"fmt"
	"io"
	"nelvi.host/internal/services/native-runtime/common"
	"nelvi.host/internal/services/native-runtime/ngs"
	"nelvi.host/internal/services/native-runtime/nms"
	"nelvi.host/internal/services/native-runtime/nwc"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"
)

func run() error {
	if os.Getuid() != 65532 || os.Getgid() != 65532 {
		return fmt.Errorf("NWC_BOOTSTRAP_IDENTITY")
	}
	// Prevent the same-UID Linux application from opening the manager control
	// descriptor through proc or attaching a debugger to this component.
	if _, _, e := syscall.Syscall6(syscall.SYS_PRCTL, 4, 0, 0, 0, 0, 0); e != 0 {
		return e
	}
	if len(os.Args) == 2 && (os.Args[1] == "--preflight" || os.Args[1] == "--self-test") {
		// Linux/musl have already loaded the exact binary and its complete
		// required ELF dependency closure. No control descriptors or sockets
		// are accepted in this fixed read-only diagnostic mode.
		if _, e := nwc.UpstreamCatalog(); e != nil {
			return fmt.Errorf("NWC_PREFLIGHT_CATALOG: %w", e)
		}
		if e := nwc.ProbeKeyboard(); e != nil {
			return fmt.Errorf("NWC_PREFLIGHT_XKB: %w", e)
		}
		if os.Args[1] == "--self-test" {
			if e := ngs.ProbeMotionEncoder(); e != nil {
				return fmt.Errorf("NWC_SELFTEST_VP8: %w", e)
			}
			if e := nms.ProbeOpusEncoder(); e != nil {
				return fmt.Errorf("NWC_SELFTEST_OPUS: %w", e)
			}
			if e := smokeManagedBootstrap(); e != nil {
				return fmt.Errorf("NWC_SELFTEST_BOOTSTRAP: %w", e)
			}
			fmt.Println("NWC_TARGET_IMAGE_SELFTEST_PASS")
		} else {
			fmt.Println("NWC_GUEST_PREFLIGHT_PASS")
		}
		return nil
	}
	if len(os.Args) != 1 {
		return fmt.Errorf("NWC_BOOTSTRAP_ARGUMENT")
	}
	// Codec failure is not a failure of the required software compositor.
	// Omit the motion capability and use the existing RGBA/Zlib flow.
	if e := ngs.ProbeMotionEncoder(); e != nil {
		ngs.DisableMotion()
		fmt.Fprintf(os.Stderr, "NGS_VP8_UNAVAILABLE lossless_fallback=true error=%v\n", e)
	}
	f := os.NewFile(3, "nwc-control")
	ready := os.NewFile(4, "nwc-ready")
	defer ready.Close()
	c, e := net.FileConn(f)
	_ = f.Close()
	if e != nil {
		return e
	}
	defer c.Close()
	u, ok := c.(*net.UnixConn)
	if !ok || u.LocalAddr().Network() != "unixpacket" {
		return fmt.Errorf("NWC_CONTROL_IDENTITY")
	}
	catalog, e := nwc.UpstreamCatalog()
	if e != nil {
		return e
	}
	listener, e := nwc.ManagedListener()
	if e != nil {
		return e
	}
	defer listener.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	return nwc.ServeManaged(ctx, listener, catalog, 65532, 65532, "us", u, ready, func() { fmt.Fprintln(os.Stderr, "NGA_RENDER_WATCHDOG"); os.Exit(1) })
}
func main() {
	if e := run(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}

// The clean image build runs this fixed fixture as UID/GID 65532. Start the
// exact binary through its normal no-argument entrypoint, and prove register,
// launch and ready over the existing manager protocol. No caller path or
// external descriptor can be supplied; the fixture owns and reaps its child.
func smokeManagedBootstrap() error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	fds, e := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_CLOEXEC, 0)
	if e != nil {
		return e
	}
	managerFile := os.NewFile(uintptr(fds[0]), "selftest-manager")
	childFile := os.NewFile(uintptr(fds[1]), "selftest-child")
	defer managerFile.Close()
	defer childFile.Close()
	if e = syscall.SetsockoptInt(fds[0], syscall.SOL_SOCKET, syscall.SO_PASSCRED, 1); e != nil {
		return e
	}
	conn, e := net.FileConn(managerFile)
	if e != nil {
		return e
	}
	defer conn.Close()
	manager, ok := conn.(*net.UnixConn)
	if !ok {
		return common.ErrNWCControl
	}
	deadline, _ := ctx.Deadline()
	if e = manager.SetDeadline(deadline); e != nil {
		return e
	}
	readyR, readyW, e := os.Pipe()
	if e != nil {
		return e
	}
	defer readyR.Close()
	defer readyW.Close()
	if e = readyR.SetReadDeadline(deadline); e != nil {
		return e
	}
	cmd := exec.CommandContext(ctx, "/proc/self/exe")
	cmd.Env = []string{"PATH=/bin:/usr/bin", "HOME=/tmp", "GOMAXPROCS=2", "LC_ALL=C"}
	cmd.ExtraFiles = []*os.File{childFile, readyW}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if e = cmd.Start(); e != nil {
		return e
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	_ = childFile.Close()
	_ = readyW.Close()
	for _, op := range []byte{common.NWCRegister, common.NWCLaunch} {
		if e = common.SendNWCRequest(manager, op, 0, nil); e != nil {
			return e
		}
		accepted, cred, exe, err := common.ReadNWCReply(manager, op == common.NWCRegister)
		if exe != nil {
			st, statErr := exe.Stat()
			own, ownErr := os.Stat("/proc/self/exe")
			_ = exe.Close()
			if statErr != nil || ownErr != nil || !os.SameFile(st, own) {
				return common.ErrNWCControl
			}
		}
		if err != nil {
			return err
		}
		if !accepted || cred == nil || cred.Pid != int32(cmd.Process.Pid) || cred.Uid != 65532 || cred.Gid != 65532 {
			return common.ErrNWCControl
		}
	}
	var ready [1]byte
	if _, e = io.ReadFull(readyR, ready[:]); e != nil || ready[0] != 1 {
		return fmt.Errorf("NWC_SELFTEST_READY: %v", e)
	}
	return nil
}
