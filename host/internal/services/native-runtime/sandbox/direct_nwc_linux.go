package sandbox

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"nelvi.host/internal/services/native-runtime/common"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func nwcSocketPair(kind int, credentials bool) (*net.UnixConn, *os.File, error) {
	fds, e := syscall.Socketpair(syscall.AF_UNIX, kind|syscall.SOCK_CLOEXEC, 0)
	if e != nil {
		return nil, nil, e
	}
	f := os.NewFile(uintptr(fds[0]), "nwc-manager")
	defer f.Close()
	peer := os.NewFile(uintptr(fds[1]), "nwc-peer")
	if credentials {
		if e = syscall.SetsockoptInt(fds[0], syscall.SOL_SOCKET, syscall.SO_PASSCRED, 1); e != nil {
			peer.Close()
			return nil, nil, e
		}
	}
	c, e := net.FileConn(f)
	if e != nil {
		peer.Close()
		return nil, nil, e
	}
	u, ok := c.(*net.UnixConn)
	if !ok {
		c.Close()
		peer.Close()
		return nil, nil, common.ErrNWCControl
	}
	return u, peer, nil
}
func makeDirectNWCControl(enabled bool) (*net.UnixConn, *os.File, error) {
	if !enabled {
		f, e := os.Open("/dev/null")
		return nil, f, e
	}
	return nwcSocketPair(syscall.SOCK_SEQPACKET, true)
}

// Only the compositor has the private inherited peer. Verify its kernel
// credentials and exact process incarnation on every reply, under the manager lock.
func (p *directProcess) nwcCommand(ctx context.Context, r sessionRecord, op byte, epoch uint64, fd *os.File, proof ...common.RenderNodeIdentity) (bool, error) {
	if p == nil || p.nwcControl == nil || p.request.GraphicsProtocol != "nelvi-ngs-v1" || r.Status.GraphicsProtocol != "nelvi-ngs-v1" || !p.started || p.request.Session != r.Status.Binding.Session {
		return false, common.ErrNWCControl
	}
	if e := p.liveIdentity(); e != nil {
		return false, e
	}
	budget := 2 * time.Second
	if op == common.NWCRegister || op == common.NWCRenderNode {
		budget = 15 * time.Second
	}
	deadline := time.Now().Add(budget)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if e := ctx.Err(); e != nil {
		return false, e
	}
	c := p.nwcControl
	valid := false
	defer func() {
		if !valid {
			_ = c.Close()
			p.nwcControl = nil
		} else {
			_ = c.SetDeadline(time.Time{})
		}
	}()
	if e := c.SetDeadline(deadline); e != nil {
		return false, e
	}
	if e := common.SendNWCRequest(c, op, epoch, fd, proof...); e != nil {
		return false, e
	}
	ok, cred, exe, e := common.ReadNWCReply(c, op == common.NWCRegister)
	if e != nil {
		return false, e
	}
	if exe != nil {
		defer exe.Close()
		actual, err := exe.Stat()
		expected, x := os.Lstat("/usr/local/bin/nelvi-nwc")
		if err != nil || x != nil || !expected.Mode().IsRegular() || expected.Mode().Perm() != 0555 || !os.SameFile(actual, expected) {
			return false, common.ErrNWCControl
		}
	}
	if (op == common.NWCRegister) != (p.nwcPeer.PID == 0) {
		return false, common.ErrNWCControl
	}
	uid := r.Mapping.Base + 65532
	pid := int(cred.Pid)
	if cred.Uid != uid || cred.Gid != uid {
		return false, common.ErrNWCControl
	}
	start, e := processStart(pid)
	if e != nil {
		return false, e
	}
	raw, e := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if e != nil {
		return false, e
	}
	parent := false
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "PPid:") {
			parent = strings.TrimSpace(strings.TrimPrefix(line, "PPid:")) == strconv.Itoa(p.guestPID)
		}
	}
	ns, e := namespaces(pid)
	if e != nil || !parent || !sameNamespaces(ns, r.Namespaces) {
		return false, common.ErrNWCControl
	}
	if e = p.group.verifyMember(pid); e != nil {
		return false, e
	}
	if e = p.liveIdentity(); e != nil {
		return false, e
	}
	if after, e := processStart(pid); e != nil || after != start {
		return false, common.ErrNWCControl
	}
	identity := graphicsPeerIdentity{PID: pid, StartTime: start}
	if p.nwcPeer.PID != 0 && p.nwcPeer != identity {
		return false, common.ErrNWCControl
	}
	p.nwcPeer = identity
	valid = true
	return ok, nil
}
func (p *directProcess) attachNWC(ctx context.Context, r sessionRecord) (*net.UnixConn, error) {
	return p.attachNWCStream(ctx, r, common.NWCAttach)
}

func (p *directProcess) attachNWCStream(ctx context.Context, r sessionRecord, op byte) (*net.UnixConn, error) {
	if op != common.NWCAttach && op != common.NWCAttachAudio {
		return nil, common.ErrNWCControl
	}
	if p == nil {
		return nil, common.ErrNWCControl
	}
	if p.nwcEpoch == 0 {
		var raw [8]byte
		if _, e := rand.Read(raw[:]); e != nil {
			return nil, e
		}
		p.nwcEpoch = binary.LittleEndian.Uint64(raw[:]) & 0x7fffffffffffffff
	}
	if p.nwcEpoch == ^uint64(0) {
		return nil, common.ErrNWCControl
	}
	p.nwcEpoch++
	c, peer, e := nwcSocketPair(syscall.SOCK_STREAM, false)
	if e != nil {
		return nil, e
	}
	defer peer.Close()
	ok, e := p.nwcCommand(ctx, r, op, p.nwcEpoch, peer)
	if e != nil || !ok {
		c.Close()
		return nil, errors.Join(common.ErrNWCControl, e)
	}
	return c, nil
}
