package sandbox

import (
	"io"
	"nelvi.host/internal/services/native-runtime/common"
	"net"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestPrivateNWCRegistrationAndAttachmentDescriptors(t *testing.T) {
	manager, file, e := makeDirectNWCControl(true)
	if e != nil {
		t.Fatal(e)
	}
	defer manager.Close()
	defer file.Close()
	raw, e := net.FileConn(file)
	if e != nil {
		t.Fatal(e)
	}
	defer raw.Close()
	peer, ok := raw.(*net.UnixConn)
	if !ok || peer.LocalAddr().Network() != "unixpacket" {
		t.Fatal("wrong control socket")
	}
	for _, c := range []*net.UnixConn{manager, peer} {
		if e = c.SetDeadline(time.Now().Add(time.Second)); e != nil {
			t.Fatal(e)
		}
	}
	if e = common.SendNWCRequest(manager, common.NWCRegister, 0, nil); e != nil {
		t.Fatal(e)
	}
	op, epoch, fd, e := common.ReadNWCRequest(peer)
	if e != nil || op != common.NWCRegister || epoch != 0 || fd != nil {
		t.Fatalf("registration: %v", e)
	}
	exe, e := os.Open("/proc/self/exe")
	if e != nil {
		t.Fatal(e)
	}
	defer exe.Close()
	if _, _, e = peer.WriteMsgUnix([]byte{1}, syscall.UnixRights(int(exe.Fd())), nil); e != nil {
		t.Fatal(e)
	}
	ready, cred, proof, e := common.ReadNWCReply(manager, true)
	if e != nil || !ready || cred.Pid != int32(os.Getpid()) || cred.Uid != uint32(os.Getuid()) || proof == nil {
		t.Fatalf("registration credential proof: %v", e)
	}
	defer proof.Close()
	actual, e := proof.Stat()
	expected, x := exe.Stat()
	if e != nil || x != nil || !os.SameFile(actual, expected) {
		t.Fatal("wrong executable proof")
	}
	if e = common.SendNWCRequest(manager, common.NWCLaunch, 0, nil); e != nil {
		t.Fatal(e)
	}
	op, _, _, e = common.ReadNWCRequest(peer)
	if e != nil || op != common.NWCLaunch {
		t.Fatal("launch missing", e)
	}
	if _, e = peer.Write([]byte{1}); e != nil {
		t.Fatal(e)
	}
	ready, _, proof, e = common.ReadNWCReply(manager, false)
	if e != nil || !ready || proof != nil {
		t.Fatal("launch reply", e)
	}
	stream, other, e := nwcSocketPair(syscall.SOCK_STREAM, false)
	if e != nil {
		t.Fatal(e)
	}
	defer stream.Close()
	defer other.Close()
	if e = common.SendNWCRequest(manager, common.NWCAttach, 17, other); e != nil {
		t.Fatal(e)
	}
	op, epoch, fd, e = common.ReadNWCRequest(peer)
	if e != nil || op != common.NWCAttach || epoch != 17 || fd == nil {
		t.Fatal("stream attachment", e)
	}
	defer fd.Close()
	socket, e := net.FileConn(fd)
	if e != nil {
		t.Fatal(e)
	}
	defer socket.Close()
	_ = stream.SetDeadline(time.Now().Add(time.Second))
	_ = socket.SetDeadline(time.Now().Add(time.Second))
	if _, e = socket.Write([]byte("NGS1")); e != nil {
		t.Fatal(e)
	}
	b := make([]byte, 4)
	if _, e = io.ReadFull(stream, b); e != nil || string(b) != "NGS1" {
		t.Fatalf("attachment transfer %q %v", b, e)
	}
	// The manager must reject descriptors on normal replies, even with valid kernel credentials.
	if _, _, e = peer.WriteMsgUnix([]byte{1}, syscall.UnixRights(int(exe.Fd())), nil); e != nil {
		t.Fatal(e)
	}
	if _, _, proof, e = common.ReadNWCReply(manager, false); e == nil || proof != nil {
		t.Fatal("unexpected executable descriptor accepted")
	}
	if e = common.SendNWCRequest(manager, common.NWCAttach, 0, other); e == nil {
		t.Fatal("zero epoch accepted")
	}
}
