package sandbox

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"nelvi.host/internal/services/native-runtime/nms"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"
)

// The manager and the mapped trusted supervisor own the ends of this private
// socketpair. The guest application and its children never inherit either end.
// A request transfers only the existing pinned gateway socket, readiness,
// lifetime and completion descriptors. There is no command/path input.
func directRelayPair() (*os.File, *os.File, error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	return os.NewFile(uintptr(fds[0]), "native-manager-relay"), os.NewFile(uintptr(fds[1]), "native-guest-relay"), nil
}

func (p *directProcess) attachRelay(ctx context.Context, socket, ready, life, done *os.File) error {
	if p == nil || p.control == nil || !p.request.PublicInternet || !p.started {
		return errors.New("NATIVE_DIRECT_RELAY_STATE")
	}
	if err := p.liveIdentity(); err != nil {
		return err
	}
	rights := syscall.UnixRights(int(socket.Fd()), int(ready.Fd()), int(life.Fd()), int(done.Fd()))
	for {
		n, e := syscall.SendmsgN(int(p.control.Fd()), []byte{'R'}, rights, nil, syscall.MSG_DONTWAIT|syscall.MSG_NOSIGNAL)
		if e == nil && n == 1 {
			return nil
		}
		if e != syscall.EAGAIN && e != syscall.EINTR {
			return errors.Join(errors.New("NATIVE_DIRECT_RELAY_SEND"), e)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.done:
			return errors.New("NATIVE_DIRECT_RELAY_EXITED")
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func directRelayReceive(control *os.File) error {
	data := make([]byte, 1)
	ancillary := make([]byte, syscall.CmsgSpace(4*4))
	for {
		n, oob, flags, _, err := syscall.Recvmsg(int(control.Fd()), data, ancillary, syscall.MSG_CMSG_CLOEXEC)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.EOF
		}
		messages, e := syscall.ParseSocketControlMessage(ancillary[:oob])
		if e != nil {
			return e
		}
		var fds []int
		for _, message := range messages {
			got, e := syscall.ParseUnixRights(&message)
			if e != nil {
				for _, fd := range fds {
					_ = syscall.Close(fd)
				}
				return e
			}
			fds = append(fds, got...)
		}
		if n != 1 || data[0] != 'R' || flags&(syscall.MSG_TRUNC|syscall.MSG_CTRUNC) != 0 || len(messages) != 1 || len(fds) != 4 {
			for _, fd := range fds {
				_ = syscall.Close(fd)
			}
			return errors.New("NATIVE_DIRECT_RELAY_MESSAGE")
		}
		files := make([]*os.File, 4)
		for i, fd := range fds {
			files[i] = os.NewFile(uintptr(fd), "native-relay-descriptor")
		}
		// Only the release-owned, read-only relay binary, under the same mapped
		// identity and inherited stacked seccomp. No extra namespaces or caps.
		cmd := exec.Command("/opt/nelvi-native-relay")
		cmd.Env = []string{"PATH=/bin:/usr/bin", "GOMAXPROCS=1"}
		cmd.ExtraFiles = files[:3]
		err = cmd.Start()
		for _, f := range files[:3] {
			_ = f.Close()
		}
		if err != nil {
			_ = files[3].Close()
			continue
		}
		// One attachment at a time: the manager closes its lifetime writer and
		// waits for completion before issuing a replacement lease.
		_ = cmd.Wait()
		_ = files[3].Close()
	}
}

// Report the actual child wait status, not an inferred shell exit code.
// The status writer is CLOEXEC and inaccessible to the application.
func directReportExit(status *os.File, wait syscall.WaitStatus) error {
	var raw [4]byte
	binary.LittleEndian.PutUint32(raw[:], uint32(wait))
	n, e := status.Write(raw[:])
	if n != len(raw) && e == nil {
		e = io.ErrShortWrite
	}
	return errors.Join(e, status.Close())
}
func directCommandStatus(cmd *exec.Cmd) (syscall.WaitStatus, error) {
	if cmd.ProcessState == nil {
		return 0, errors.New("NATIVE_DIRECT_EXIT_UNVERIFIED")
	}
	st, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if !ok || (!st.Exited() && !st.Signaled()) {
		return 0, errors.New("NATIVE_DIRECT_EXIT_UNVERIFIED")
	}
	return st, nil
}

// For internet-enabled sessions only, the mapped supervisor keeps the
// manager's private FD channel. Make it non-dumpable before spawning app code
// so a same-UID guest cannot duplicate the channel through /proc or ptrace.
func directRunSupervised(spec directInitSpec, control, status, graphics *os.File) error {
	defer control.Close()
	defer status.Close()
	defer graphics.Close()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(signals)
	var nwc *exec.Cmd
	var nwcDone chan error
	if spec.GraphicsProtocol == "nelvi-ngs-v1" {
		readyR, readyW, e := os.Pipe()
		if e != nil {
			return e
		}
		defer readyR.Close()
		defer readyW.Close()
		nwc = exec.Command("/opt/nelvi-nwc")
		nwc.Env = []string{"PATH=/bin:/usr/bin", "HOME=/tmp", "GOMAXPROCS=2"}
		nwc.ExtraFiles = []*os.File{graphics, readyW}
		nwc.Stdout = os.Stdout
		nwc.Stderr = os.Stderr
		if e = nwc.Start(); e != nil {
			return e
		}
		_ = graphics.Close()
		_ = readyW.Close()
		nwcDone = make(chan error, 1)
		go func() { nwcDone <- nwc.Wait() }()
		defer func() {
			if nwcDone != nil {
				_ = nwc.Process.Kill()
				<-nwcDone
			}
		}()
		_ = readyR.SetReadDeadline(time.Now().Add(20 * time.Second))
		var b [1]byte
		if _, e = io.ReadFull(readyR, b[:]); e != nil || b[0] != 1 {
			return errors.Join(errors.New("NWC_BOOTSTRAP_NOT_READY"), e)
		}
	}
	var pulse *exec.Cmd
	if spec.GraphicsProtocol == "nelvi-ngs-v1" {
		var e error
		pulse, e = nms.StartPulse(context.Background())
		if e != nil {
			fmt.Fprintf(os.Stderr, "NMS unavailable: %v\n", e)
		} else {
			defer func() {
				if pulse != nil {
					_ = pulse.Process.Kill()
					_ = pulse.Wait()
				}
			}()
			spec.Env = append(spec.Env, "PULSE_SERVER="+nms.PulseServer, "PULSE_SINK=nelvi_output")
		}
	}
	app := exec.Command(spec.Args[0], spec.Args[1:]...)
	app.Env = spec.Env
	app.Stdout = os.Stdout
	app.Stderr = os.Stderr
	if e := app.Start(); e != nil {
		return e
	}
	finished := make(chan error, 1)
	go func() { finished <- app.Wait() }()
	var relayErr chan error
	if spec.PublicInternet {
		relayErr = make(chan error, 1)
		go func() { relayErr <- directRelayReceive(control) }()
	}
	for {
		select {
		case <-finished:
			if pulse != nil {
				_ = pulse.Process.Kill()
				_ = pulse.Wait()
				pulse = nil
			}
			if st, e := directCommandStatus(app); e == nil {
				fmt.Fprintf(os.Stderr, "NELVI_NATIVE_CHILD_EXIT component=application wait_status=%d\n", uint32(st))
			}
			if nwcDone != nil {
				_ = nwc.Process.Kill()
				<-nwcDone
				nwcDone = nil
			}
			st, e := directCommandStatus(app)
			if e != nil {
				return e
			}
			if e = directReportExit(status, st); e != nil {
				return e
			}
			if st.Signaled() {
				os.Exit(128 + int(st.Signal()))
			}
			os.Exit(st.ExitStatus())
		case sig := <-signals:
			_ = app.Process.Signal(sig)
		case e := <-relayErr:
			fmt.Fprintf(os.Stderr, "NELVI_NATIVE_SUPERVISOR_STOP reason=relay_control_lost error=%v\n", e)
			_ = app.Process.Kill()
			<-finished
			if st, x := directCommandStatus(app); x == nil {
				_ = directReportExit(status, st)
			}
			return errors.Join(errors.New("NATIVE_DIRECT_RELAY_CONTROL_LOST"), e)
		case e := <-nwcDone:
			fmt.Fprintf(os.Stderr, "NELVI_NATIVE_SUPERVISOR_STOP reason=nwc_exit error=%v\n", e)
			nwcDone = nil
			_ = app.Process.Kill()
			<-finished
			if st, x := directCommandStatus(app); x == nil {
				_ = directReportExit(status, st)
			}
			return errors.Join(errors.New("NWC_RUNTIME_EXITED"), e)
		}
	}
}
