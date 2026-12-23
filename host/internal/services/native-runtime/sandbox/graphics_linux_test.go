package sandbox

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestP7GraphicsConfig(t *testing.T) {
	r := fixture()
	r.Graphical = true
	r.Seccomp = sessionSeccomp(true)
	raw, e := config(r, "254:0")
	if e != nil {
		t.Fatal(e)
	}
	var c map[string]any
	if e = json.Unmarshal(raw, &c); e != nil {
		t.Fatal(e)
	}
	proc := c["process"].(map[string]any)
	args := proc["args"].([]any)
	if len(args) != 4 || args[0] != "/bin/bash" || args[1] != "/opt/nelvi-graphics/start.sh" || args[2] != r.Args[0] || proc["noNewPrivileges"] != true {
		t.Fatal(proc)
	}
	for _, cap := range proc["capabilities"].(map[string]any) {
		if len(cap.([]any)) != 0 {
			t.Fatal("guest capability")
		}
	}
	binds := 0
	for _, v := range c["mounts"].([]any) {
		m := v.(map[string]any)
		if m["type"] == "bind" {
			binds++
			opts := m["options"].([]any)
			if len(opts) < 2 {
				t.Fatal(m)
			}
			if !((m["source"] == "/opt/nelvi-graphics" && m["destination"] == "/opt/nelvi-graphics" && opts[1] == "ro") || (m["source"] == filepath.Join(managedRoot, "sessions", r.Session, "graphics") && m["destination"] == "/tmp/nelvi-wayland" && opts[1] == "rw")) {
				t.Fatal(m)
			}
		}
	}
	if binds != 2 {
		t.Fatal(binds)
	}
	r.Seccomp = sessionSeccomp(false)
	if _, e = config(r, "254:0"); e == nil {
		t.Fatal("accepted wrong policy")
	}
	policy := string(sessionSeccomp(true))
	for _, s := range []string{`"mount"`, `"unshare"`, `"setns"`, `"bpf"`, `"mknod"`, `"SCMP_ACT_LOG"`} {
		if strings.Contains(policy, s) {
			t.Fatal(s)
		}
	}
	if !strings.Contains(policy, `"SCMP_CMP_MASKED_EQ"`) {
		t.Fatal("clone unguarded")
	}
}

type rfbFixture struct {
	io.Reader
	writes bytes.Buffer
}

func (f *rfbFixture) Write(b []byte) (int, error) { return f.writes.Write(b) }
func frameBytes(w, h uint16, pixels int) []byte {
	b := bytes.NewBufferString("RFB 003.008\n")
	b.Write([]byte{1, 1, 0, 0, 0, 0})
	init := make([]byte, 24)
	binary.BigEndian.PutUint16(init, w)
	binary.BigEndian.PutUint16(init[2:], h)
	b.Write(init)
	b.Write([]byte{0, 0, 0, 1})
	rect := make([]byte, 12)
	binary.BigEndian.PutUint16(rect[4:], w)
	binary.BigEndian.PutUint16(rect[6:], h)
	b.Write(rect)
	b.Write(make([]byte, pixels))
	return b.Bytes()
}
func TestP7FirstFrame(t *testing.T) {
	f := &rfbFixture{Reader: bytes.NewReader(frameBytes(2, 2, 16))}
	if e := firstRFBFrame(f); e != nil {
		t.Fatal(e)
	}
	if f.writes.Len() != 52 {
		t.Fatal(f.writes.Len())
	} // version, security, share, format, encoding, request
	for _, raw := range [][]byte{[]byte("RFB 003.008\n"), frameBytes(2, 2, 15), frameBytes(0, 2, 0), frameBytes(4097, 1, 0)} {
		if e := firstRFBFrame(&rfbFixture{Reader: bytes.NewReader(raw)}); e == nil {
			t.Fatal("false ready")
		}
	}
	raw := frameBytes(2, 2, 16)
	raw[12+6+24+2] = 0
	raw[12+6+24+3] = 0
	if e := firstRFBFrame(&rfbFixture{Reader: bytes.NewReader(raw)}); e == nil {
		t.Fatal("empty update")
	}
}
func TestP7PinnedSocket(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rfb.sock")
	l, e := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	f, e := os.Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c, e := dialPinnedGraphicsSocket(ctx, int(f.Fd()), uint32(os.Getuid()))
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if _, e = inspectGraphicsPeer(c, sessionRecord{Mapping: Mapping{65536}}); e == nil {
		t.Fatal("wrong mapped peer accepted")
	}
	if e = os.Remove(path); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink("/proc/self/fd/0", path); e != nil {
		t.Fatal(e)
	}
	if bad, e := dialPinnedGraphicsSocket(ctx, int(f.Fd()), uint32(os.Getuid())); e == nil {
		bad.Close()
		t.Fatal("symlink accepted")
	}
}
func TestP7OwnedStreamClosureAndAdmission(t *testing.T) {
	l, r := lifecycleFixture(t)
	if e := l.save(r); e != nil {
		t.Fatal(e)
	}
	m := &Manager{lifecycle: l}
	if _, e := m.ProbeGraphics(context.Background(), r.Status.Binding, func(SessionBinding) error { return errors.New("denied") }); e == nil {
		t.Fatal("unauthorized probe")
	}
	if _, e := m.OpenGraphics(context.Background(), r.Status.Binding, func(SessionBinding) error { return nil }); e == nil {
		t.Fatal("unready stream")
	}
	peer := r.Status.Binding
	peer.App = "other"
	if _, e := m.OpenGraphics(context.Background(), peer, func(SessionBinding) error { return nil }); e == nil {
		t.Fatal("foreign binding")
	}
	pair, e := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if e != nil {
		t.Fatal(e)
	}
	mk := func(fd int) *net.UnixConn {
		f := os.NewFile(uintptr(fd), "test-socket")
		defer f.Close()
		c, e := net.FileConn(f)
		if e != nil {
			t.Fatal(e)
		}
		return c.(*net.UnixConn)
	}
	a, b := mk(pair[0]), mk(pair[1])
	defer b.Close()
	s := &graphicsStream{UnixConn: a}
	l.graphics = map[string]*graphicsStream{r.Status.Binding.Session: s}
	l.closeGraphics("session-bbbbbbbbbbbbbbbbbbbbbbbb")
	if s.closed.Load() {
		t.Fatal("peer closed")
	}
	l.closeGraphics(r.Status.Binding.Session)
	if !s.closed.Load() {
		t.Fatal("stream retained")
	}
	b.SetReadDeadline(time.Now().Add(time.Second))
	if _, e = b.Read(make([]byte, 1)); e != io.EOF {
		t.Fatal(e)
	}
}

func TestP7GraphicsBundleCleanup(t *testing.T) {
	l, r := lifecycleFixture(t)
	r.Graphical = true
	createTestBundle(t, l, &r)
	dir := filepath.Join(l.bundle(r.Status.Binding.Session), "graphics")
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	uid := int(r.Mapping.Base + 65532)
	if e := os.Chown(dir, uid, uid); e != nil {
		t.Fatal(e)
	}
	peer := filepath.Join(l.root, "sessions", "session-bbbbbbbbbbbbbbbbbbbbbbbb")
	if e := os.Mkdir(peer, 0700); e != nil {
		t.Fatal(e)
	}
	if e := l.removeBundle(r, false); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(peer); e != nil {
		t.Fatal("peer removed", e)
	}
}

func TestP7ReadyIsLocalEvidenceNotCoreRunning(t *testing.T) {
	l, r := lifecycleFixture(t)
	r.Graphical = true
	createTestBundle(t, l, &r)
	r.Cgroup = fileIdentity{1, 2}
	r.MountID = "12"
	r.Device = "254:0"
	r.PID = 42
	r.StartTime = "123"
	r.Namespaces = map[string]string{}
	for _, n := range sessionNamespaces {
		r.Namespaces[n] = n + ":123"
	}
	r.Status.Phase = "starting"
	r.Status.ProcessStarted = true
	if e := l.save(r); e != nil {
		t.Fatal(e)
	}
	r.Status.GraphicsReady = true
	if r.valid() {
		t.Fatal("ready without graphics-ready stage")
	}
	r.Status.Phase = "graphics-ready"
	if e := l.save(r); e != nil {
		t.Fatal(e)
	}
	r.Status.Phase = "running"
	if r.valid() {
		t.Fatal("local record claimed canonical running")
	}
	r.Status.Phase = "stopping"
	r.Status.GraphicsReady = false
	if e := l.save(r); e != nil {
		t.Fatal(e)
	}
}

func TestResizeEvidence(t *testing.T) {
	size := DisplaySize{Width: 960, Height: 600}
	raw := `[{"name":"HEADLESS-1","active":true,"current_mode":{"width":960,"height":600}}]`
	if got, e := compositorSize([]byte(raw)); e != nil || got != size {
		t.Fatal(got, e)
	}
	for _, bad := range []string{`[]`, `[{"name":"HEADLESS-1","active":false}]`, `[{"name":"HEADLESS-1","active":true,"current_mode":{"width":99999,"height":600}}]`, strings.TrimSuffix(raw, "]") + "," + strings.TrimPrefix(raw, "[")} {
		if _, e := compositorSize([]byte(bad)); e == nil {
			t.Fatal("accepted invalid compositor geometry", bad)
		}
	}
	if e := firstRFBFrameSize(&rfbFixture{Reader: bytes.NewReader(frameBytes(960, 600, 960*600*4))}, &size); e != nil {
		t.Fatal(e)
	}
	if e := firstRFBFrameSize(&rfbFixture{Reader: bytes.NewReader(frameBytes(800, 600, 800*600*4))}, &size); e == nil {
		t.Fatal("accepted old geometry")
	}
	header := make([]byte, 14)
	copy(header, "i3-ipc")
	binary.LittleEndian.PutUint32(header[6:], uint32(len(raw)))
	binary.LittleEndian.PutUint32(header[10:], 3)
	f := &rfbFixture{Reader: bytes.NewReader(append(header, []byte(raw)...))}
	if b, e := swayIPC(f, 3, ""); e != nil || string(b) != raw {
		t.Fatal(string(b), e)
	}
	if f.writes.Len() != 14 {
		t.Fatal("invalid IPC request")
	}
	binary.LittleEndian.PutUint32(header[6:], 1<<21)
	if _, e := swayIPC(&rfbFixture{Reader: bytes.NewReader(header)}, 3, ""); e == nil {
		t.Fatal("unbounded IPC")
	}
}

func TestHeadlessCustomModeAndResizeDiagnostics(t *testing.T) {
	valid := `[{"name":"HEADLESS-1","active":true,"current_mode":null,"rect":{"x":0,"y":0,"width":1130,"height":714},"scale":1,"transform":"normal"}]`
	if got, err := compositorSize([]byte(valid)); err != nil || got != (DisplaySize{Width: 1130, Height: 714}) {
		t.Fatal(got, err)
	}
	for _, raw := range []string{strings.Replace(valid, `"scale":1`, `"scale":2`, 1), strings.Replace(valid, `"normal"`, `"90"`, 1), strings.Replace(valid, `"current_mode":null`, `"current_mode":{"width":99999,"height":714}`, 1)} {
		if _, err := compositorSize([]byte(raw)); err == nil {
			t.Fatal("accepted unsafe geometry", raw)
		}
	}
	if got := resizeErrorCode(fmt.Errorf("secret /var/lib/private")); got != "P7_COMPOSITOR_RESIZE_UNVERIFIED" {
		t.Fatal(got)
	}
	if got := resizeErrorCode(fmt.Errorf("P7_COMPOSITOR_RESIZE_REJECTED")); got != "P7_COMPOSITOR_RESIZE_REJECTED" {
		t.Fatal(got)
	}
}
