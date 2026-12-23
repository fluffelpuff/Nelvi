package servicecontroller

import (
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestNativeV2GatewaySocketEvidenceMatchesActualInode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scope.sock")
	l, e := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	if e = os.Chmod(path, 0600); e != nil {
		t.Fatal(e)
	}
	st, e := os.Lstat(path)
	if e != nil {
		t.Fatal(e)
	}
	sys := st.Sys().(*syscall.Stat_t)
	p := nativeV2GatewaySocketEvidence{Device: uint64(sys.Dev), Inode: sys.Ino}
	if sys.Uid != sys.Gid {
		t.Skip("fixture uid/gid differ")
	}
	if !nativeV2MatchGatewaySocket(path, &p, sys.Uid) {
		t.Fatal("actual socket rejected")
	}
	if nativeV2MatchGatewaySocket(path, nil, sys.Uid) || nativeV2MatchGatewaySocket(path, &p, sys.Uid+1) {
		t.Fatal("foreign binding accepted")
	}
	p.Inode++
	if nativeV2MatchGatewaySocket(path, &p, sys.Uid) {
		t.Fatal("different inode accepted")
	}
	p.Inode--
	if e = os.Chmod(path, 0666); e != nil {
		t.Fatal(e)
	}
	if nativeV2MatchGatewaySocket(path, &p, sys.Uid) {
		t.Fatal("unsafe mode accepted")
	}
}
