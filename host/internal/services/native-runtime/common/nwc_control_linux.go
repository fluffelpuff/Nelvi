//go:build linux

package common

import (
	"encoding/binary"
	"errors"
	"net"
	"os"
	"syscall"
)

// The existing mapped bootstrap passes a private SOCK_SEQPACKET channel to
// the compositor. Neither the application nor the browser owns this channel.
// A probe does not establish an input lease; an attachment transfers exactly
// one stream descriptor and the manager-assigned epoch.
const NWCProbe byte = 'P'
const NWCAttach byte = 'A'
const NWCAttachAudio byte = 'M'
const NWCRegister byte = 'R'
const NWCLaunch byte = 'L'
const NWCRenderNode byte = 'G' // pre-launch exact manager FD handoff

var ErrNWCControl = errors.New("NWC_CONTROL_INVALID")

func SendNWCRequest(c *net.UnixConn, op byte, epoch uint64, stream *os.File, proof ...RenderNodeIdentity) error {
	var b [33]byte
	length := 9
	if op != NWCRenderNode && len(proof) != 0 {
		return ErrNWCControl
	}
	b[0] = op
	binary.LittleEndian.PutUint64(b[1:], epoch)
	var rights []byte
	switch op {
	case NWCProbe, NWCRegister, NWCLaunch:
		if epoch != 0 || stream != nil {
			return ErrNWCControl
		}
	case NWCRenderNode:
		if epoch != 0 || len(proof) != 1 || VerifyRenderFile(stream, proof[0]) != nil {
			return ErrNWCControl
		}
		binary.LittleEndian.PutUint64(b[9:17], proof[0].Device)
		binary.LittleEndian.PutUint64(b[17:25], proof[0].Inode)
		binary.LittleEndian.PutUint64(b[25:33], proof[0].Rdev)
		rights = syscall.UnixRights(int(stream.Fd()))
		length = 33
	case NWCAttach, NWCAttachAudio:
		if epoch == 0 || stream == nil {
			return ErrNWCControl
		}
		rights = syscall.UnixRights(int(stream.Fd()))
	default:
		return ErrNWCControl
	}
	n, o, e := c.WriteMsgUnix(b[:length], rights, nil)
	if e != nil {
		return e
	}
	if n != length || o != len(rights) {
		return ErrNWCControl
	}
	return nil
}
func ReadNWCRequest(c *net.UnixConn, proof ...*RenderNodeIdentity) (byte, uint64, *os.File, error) {
	var b [33]byte
	if len(proof) > 1 || (len(proof) == 1 && proof[0] == nil) {
		return 0, 0, nil, ErrNWCControl
	}
	if len(proof) == 1 {
		*proof[0] = RenderNodeIdentity{}
	}
	ancillary := make([]byte, syscall.CmsgSpace(4)*4)
	n, o, flags, e := readNWCMsg(c, b[:], ancillary)
	if e != nil {
		return 0, 0, nil, e
	}
	var fds []int
	msgs, err := syscall.ParseSocketControlMessage(ancillary[:o])
	valid := err == nil
	for _, m := range msgs {
		if m.Header.Level != syscall.SOL_SOCKET || m.Header.Type != syscall.SCM_RIGHTS {
			valid = false
			continue
		}
		v, x := syscall.ParseUnixRights(&m)
		if x != nil {
			valid = false
		}
		fds = append(fds, v...)
	}
	for _, fd := range fds {
		syscall.CloseOnExec(fd)
	}
	epoch := binary.LittleEndian.Uint64(b[1:])
	valid = valid && flags&(syscall.MSG_TRUNC|syscall.MSG_CTRUNC) == 0
	if valid && n == 9 && (b[0] == NWCProbe || b[0] == NWCRegister || b[0] == NWCLaunch) && epoch == 0 && len(fds) == 0 {
		return b[0], epoch, nil, nil
	}
	if valid && n == 9 && (b[0] == NWCAttach || b[0] == NWCAttachAudio) && epoch != 0 && len(fds) == 1 {
		return b[0], epoch, os.NewFile(uintptr(fds[0]), "nwc-private-stream"), nil
	}
	if valid && n == 33 && b[0] == NWCRenderNode && epoch == 0 && len(proof) == 1 && len(fds) == 1 {
		id := RenderNodeIdentity{Device: binary.LittleEndian.Uint64(b[9:17]), Inode: binary.LittleEndian.Uint64(b[17:25]), Rdev: binary.LittleEndian.Uint64(b[25:33])}
		if VerifyRenderFD(fds[0], id) == nil {
			*proof[0] = id
			return b[0], 0, os.NewFile(uintptr(fds[0]), "nwc-private-render-node"), nil
		}
	}
	for _, fd := range fds {
		_ = syscall.Close(fd)
	}
	return 0, 0, nil, ErrNWCControl
}

// Credentials are provided by the kernel on the receiving manager socket
// (SO_PASSCRED), not copied from an application-supplied PID or UID.
func ReadNWCReply(c *net.UnixConn, registration bool) (bool, *syscall.Ucred, *os.File, error) {
	var b [1]byte
	ancillary := make([]byte, syscall.CmsgSpace(syscall.SizeofUcred)+syscall.CmsgSpace(4)*4)
	n, o, flags, e := readNWCMsg(c, b[:], ancillary)
	if e != nil {
		return false, nil, nil, e
	}
	msgs, err := syscall.ParseSocketControlMessage(ancillary[:o])
	valid := err == nil
	var cred *syscall.Ucred
	var fds []int
	for _, m := range msgs {
		if m.Header.Level != syscall.SOL_SOCKET {
			valid = false
			continue
		}
		switch m.Header.Type {
		case syscall.SCM_CREDENTIALS:
			if cred != nil {
				valid = false
			}
			v, x := syscall.ParseUnixCredentials(&m)
			if x != nil {
				valid = false
			}
			cred = v
		case syscall.SCM_RIGHTS:
			v, x := syscall.ParseUnixRights(&m)
			if x != nil {
				valid = false
			}
			fds = append(fds, v...)
		default:
			valid = false
		}
	}
	count := 0
	if registration {
		count = 1
	}
	if !valid || n != 1 || flags&(syscall.MSG_TRUNC|syscall.MSG_CTRUNC) != 0 || b[0] > 1 || cred == nil || cred.Pid <= 0 || len(fds) != count || (registration && b[0] != 1) {
		for _, fd := range fds {
			_ = syscall.Close(fd)
		}
		return false, nil, nil, ErrNWCControl
	}
	var exe *os.File
	if registration {
		exe = os.NewFile(uintptr(fds[0]), "nwc-executable-proof")
	}
	return b[0] == 1, cred, exe, nil
}
func readNWCMsg(c *net.UnixConn, data, ancillary []byte) (n, o, flags int, err error) {
	raw, e := c.SyscallConn()
	if e != nil {
		return 0, 0, 0, e
	}
	e = raw.Read(func(fd uintptr) bool {
		for {
			n, o, flags, _, err = syscall.Recvmsg(int(fd), data, ancillary, syscall.MSG_CMSG_CLOEXEC)
			if err == syscall.EINTR {
				continue
			}
			return err != syscall.EAGAIN && err != syscall.EWOULDBLOCK
		}
	})
	if e != nil {
		return 0, 0, 0, e
	}
	return
}
