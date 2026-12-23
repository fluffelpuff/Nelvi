//go:build linux

package networkgateway

import (
	"errors"
	"net"
	"os"
	"syscall"
)

func nativeHostSocketOwner(info os.FileInfo) (uint32, uint32, error) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, errors.New("native host socket ownership unavailable")
	}
	return st.Uid, st.Gid, nil
}

// Read kernel credentials of the connected peer before any SOCKS data is sent.
func verifyNativeHostPeer(c net.Conn, uid, gid uint32) error {
	u, ok := c.(*net.UnixConn)
	if !ok {
		return errors.New("native host peer is not Unix")
	}
	raw, err := u.SyscallConn()
	if err != nil {
		return err
	}
	var cred *syscall.Ucred
	var sockErr error
	if err = raw.Control(func(fd uintptr) {
		cred, sockErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return err
	}
	if sockErr != nil || cred == nil || cred.Uid != uid || cred.Gid != gid {
		return errors.New("native host peer ownership mismatch")
	}
	return nil
}
