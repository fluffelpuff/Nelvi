package sandbox

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"nelvi.host/internal/services/native-runtime/common"
	"net"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// The manager never accepts a socket path or guest PID from a caller. The
// existing session journal and admission callback are the authority. All
// access is inside this runtime's private PID namespace, not Docker exec.
type graphicsPeerIdentity struct {
	PID       int
	StartTime string
}

func inspectGraphicsPeer(c *net.UnixConn, r sessionRecord) (graphicsPeerIdentity, error) {
	raw, e := c.SyscallConn()
	if e != nil {
		return graphicsPeerIdentity{}, e
	}
	var cred *syscall.Ucred
	var ce error
	if e = raw.Control(func(fd uintptr) { cred, ce = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED) }); e != nil {
		return graphicsPeerIdentity{}, e
	}
	uid := r.Mapping.Base + 65532
	if ce != nil || cred == nil || cred.Pid <= 0 || cred.Uid != uid || cred.Gid != uid {
		return graphicsPeerIdentity{}, errors.New("P7_GRAPHICS_PEER_IDENTITY")
	}
	pid := int(cred.Pid)
	start, e := processStart(pid)
	if e != nil {
		return graphicsPeerIdentity{}, errors.New("P7_GRAPHICS_PEER_IDENTITY")
	}
	ns, e := namespaces(pid)
	if e != nil || !sameNamespaces(ns, r.Namespaces) {
		return graphicsPeerIdentity{}, errors.New("P7_GRAPHICS_PEER_NAMESPACE")
	}
	member, e := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
	if e != nil || strings.TrimSpace(string(member)) != "0::/nelvi-native-apps/"+r.Status.Binding.Session {
		return graphicsPeerIdentity{}, errors.New("P7_GRAPHICS_PEER_CGROUP")
	}
	if after, err := processStart(pid); err != nil || after != start {
		return graphicsPeerIdentity{}, errors.New("P7_GRAPHICS_PEER_IDENTITY")
	}
	return graphicsPeerIdentity{PID: pid, StartTime: start}, nil
}

// Recheck the same kernel process incarnation across an observation. This
// does not attest a release-owned NWC executable; that requires the R3
// manager-established bootstrap registration at cutover.
func (p graphicsPeerIdentity) verify(c *net.UnixConn, r sessionRecord) error {
	current, err := inspectGraphicsPeer(c, r)
	if err != nil {
		return err
	}
	if current != p {
		return errors.New("P7_GRAPHICS_PEER_IDENTITY")
	}
	return nil
}

func (l *sessionLedger) dialGraphics(ctx context.Context, r sessionRecord) (*net.UnixConn, error) {
	if !r.Graphical || !r.Status.ProcessStarted || r.Epoch != l.epoch || (r.Status.Phase != "starting" && r.Status.Phase != "graphics-ready") || l.blocked {
		return nil, errors.New("P7_GRAPHICS_SESSION_UNAVAILABLE")
	}
	state, e := l.ownedState(ctx, r)
	if e != nil || state.Status != "running" {
		return nil, errors.New("P7_GRAPHICS_PROCESS_UNVERIFIED")
	}
	dir, uid, e := l.openGraphicsDir(r)
	if e != nil {
		return nil, e
	}
	defer syscall.Close(dir)
	c, e := dialPinnedGraphicsSocket(ctx, dir, uid)
	if e != nil {
		return nil, e
	}
	peer, e := inspectGraphicsPeer(c, r)
	if e != nil {
		c.Close()
		return nil, e
	}
	state, e = l.ownedState(ctx, r)
	if e != nil || state.Status != "running" {
		c.Close()
		return nil, errors.New("P7_GRAPHICS_PROCESS_CHANGED")
	}
	if e = peer.verify(c, r); e != nil {
		c.Close()
		return nil, e
	}
	return c, nil
}

// Pin the socket inode itself, not just its containing directory. A guest
// rename or symlink race cannot redirect a root manager connect to a different
// Unix listener between verification and connect. O_PATH is Linux-specific.
func dialPinnedGraphicsSocket(ctx context.Context, dir int, uid uint32) (*net.UnixConn, error) {
	return dialPinnedSessionSocket(ctx, dir, uid, "rfb.sock")
}
func dialPinnedSessionSocket(ctx context.Context, dir int, uid uint32, name string) (*net.UnixConn, error) {
	if name != "rfb.sock" && !swaySocketName.MatchString(name) {
		return nil, errors.New("P7_GRAPHICS_SOCKET_NAME")
	}
	const oPath = 0x200000
	fd, e := syscall.Openat(dir, name, oPath|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if e != nil {
		return nil, e
	}
	defer syscall.Close(fd)
	var st syscall.Stat_t
	if e = syscall.Fstat(fd, &st); e != nil || st.Mode&syscall.S_IFMT != syscall.S_IFSOCK || st.Uid != uid || st.Gid != uid {
		return nil, errors.New("P7_GRAPHICS_SOCKET_IDENTITY")
	}
	c, e := (&net.Dialer{}).DialContext(ctx, "unix", fmt.Sprintf("/proc/self/fd/%d", fd))
	if e != nil {
		return nil, e
	}
	u, ok := c.(*net.UnixConn)
	if !ok {
		c.Close()
		return nil, errors.New("P7_GRAPHICS_TRANSPORT")
	}
	return u, nil
}

// A greeting or ServerInit alone is not readiness. Request a non-incremental
// raw framebuffer update, consume bounded actual pixels, and discard them.
// This fixed RFB 3.8 probe is not a new viewer or public protocol.
func firstRFBFrame(c io.ReadWriter) error { return firstRFBFrameSize(c, nil) }
func firstRFBFrameSize(c io.ReadWriter, expected *DisplaySize) error {
	read := func(n int) ([]byte, error) { b := make([]byte, n); _, e := io.ReadFull(c, b); return b, e }
	write := func(b []byte) error {
		n, e := c.Write(b)
		if e == nil && n != len(b) {
			return io.ErrShortWrite
		}
		return e
	}
	bad := errors.New("P7_RFB_FRAME_UNVERIFIED")
	v, e := read(12)
	if e != nil || string(v) != "RFB 003.008\n" {
		return bad
	}
	if e = write(v); e != nil {
		return e
	}
	n, e := read(1)
	if e != nil || n[0] == 0 {
		return bad
	}
	types, e := read(int(n[0]))
	if e != nil {
		return bad
	}
	none := false
	for _, t := range types {
		if t == 1 {
			none = true
		}
	}
	if !none {
		return bad
	}
	if e = write([]byte{1}); e != nil {
		return e
	}
	status, e := read(4)
	if e != nil || binary.BigEndian.Uint32(status) != 0 {
		return bad
	}
	if e = write([]byte{1}); e != nil {
		return e
	} // shared probe, never evict a viewer
	init, e := read(24)
	if e != nil {
		return bad
	}
	w, h := int(binary.BigEndian.Uint16(init)), int(binary.BigEndian.Uint16(init[2:]))
	if expected != nil && (w != expected.Width || h != expected.Height) {
		return bad
	}
	name := binary.BigEndian.Uint32(init[20:])
	if !common.ValidPhysicalSize(w, h) || name > 4096 {
		return bad
	}
	if _, e = io.CopyN(io.Discard, c, int64(name)); e != nil {
		return bad
	}
	// 32bpp, 24-bit true colour, little endian; request raw rectangles only.
	if e = write([]byte{0, 0, 0, 0, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0}); e != nil {
		return e
	}
	if e = write([]byte{2, 0, 0, 1, 0, 0, 0, 0}); e != nil {
		return e
	}
	req := []byte{3, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	binary.BigEndian.PutUint16(req[6:], uint16(w))
	binary.BigEndian.PutUint16(req[8:], uint16(h))
	if e = write(req); e != nil {
		return e
	}
	update, e := read(4)
	if e != nil || update[0] != 0 {
		return bad
	}
	count := int(binary.BigEndian.Uint16(update[2:]))
	if count == 0 || count > 256 {
		return bad
	}
	var total int64
	for i := 0; i < count; i++ {
		r, e := read(12)
		if e != nil {
			return bad
		}
		x, y, rw, rh := int(binary.BigEndian.Uint16(r)), int(binary.BigEndian.Uint16(r[2:])), int(binary.BigEndian.Uint16(r[4:])), int(binary.BigEndian.Uint16(r[6:]))
		if rw == 0 || rh == 0 || x+rw > w || y+rh > h || binary.BigEndian.Uint32(r[8:]) != 0 {
			return bad
		}
		size := int64(rw) * int64(rh) * 4
		total += size
		if total > 64<<20 {
			return bad
		}
		if _, e = io.CopyN(io.Discard, c, size); e != nil {
			return bad
		}
	}
	return nil
}

type graphicsStream struct {
	*net.UnixConn
	closed atomic.Bool
	stop   func() bool
}

func (s *graphicsStream) Close() error {
	if s.stop != nil {
		s.stop()
	}
	e := s.UnixConn.Close()
	s.closed.Store(true)
	if errors.Is(e, net.ErrClosed) {
		return nil
	}
	return e
}
func (l *sessionLedger) closeGraphics(id string) {
	if s := l.audio[id]; s != nil {
		_ = s.Close()
		delete(l.audio, id)
	}
	if s := l.graphics[id]; s != nil {
		_ = s.Close()
		delete(l.graphics, id)
	}
}

// ProbeGraphics is called by the future canonical provider during startup.
// A failed probe never publishes readiness. Core owns the overall timeout and
// admission/stop decision. A short local timeout bounds the manager lock.
func (m *Manager) ProbeGraphics(ctx context.Context, b SessionBinding, authorize func(SessionBinding) error) (SessionStatus, error) {
	if m == nil || m.lifecycle == nil {
		return SessionStatus{}, errors.New("P7_TRUSTED_MANAGER_REQUIRED")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.lifecycle
	r, e := l.authorized(b, authorize)
	if e != nil {
		return SessionStatus{}, e
	}
	if m.closing {
		return r.copyStatus(), errors.New("P7_MANAGER_CLOSING")
	}
	if r.terminal() || r.Status.Phase == "recovery-required" || r.Status.Exit != nil {
		return r.copyStatus(), nil
	}
	if r.Status.ProcessStarted {
		if exited, err := l.pollExit(&r); err != nil {
			return r.copyStatus(), err
		} else if exited {
			return r.copyStatus(), nil
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if r.Status.GraphicsReady {
		state, e := l.ownedState(ctx, r)
		if e != nil || state.Status != "running" || l.blocked {
			return SessionStatus{}, errors.New("P7_GRAPHICS_PROCESS_UNVERIFIED")
		}
		return r.copyStatus(), nil
	}
	e = l.verifyGraphicsFrame(ctx, r)
	if r.Status.ProcessStarted {
		if exited, err := l.pollExit(&r); err != nil {
			return r.copyStatus(), err
		} else if exited {
			return r.copyStatus(), nil
		}
	}
	if e != nil {
		return r.copyStatus(), e
	}
	r.Status.GraphicsReady = true
	r.Status.Phase = "graphics-ready"
	if e = l.save(r); e != nil {
		return SessionStatus{}, e
	}
	return r.copyStatus(), nil
}

// OpenGraphics returns only an authenticated session-bound local byte stream.
// P8 must connect it to the existing Core ticket/provider/WebSocket path.
// No new listener, ticket system, public port or Docker exec is introduced.
func (m *Manager) OpenGraphics(ctx context.Context, b SessionBinding, authorize func(SessionBinding) error, protocols ...string) (io.ReadWriteCloser, error) {
	if m == nil || m.lifecycle == nil {
		return nil, errors.New("P7_TRUSTED_MANAGER_REQUIRED")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.lifecycle
	r, e := l.authorized(b, authorize)
	if e != nil {
		return nil, e
	}
	protocol := ""
	if len(protocols) == 1 {
		protocol = protocols[0]
	} else if len(protocols) > 1 {
		return nil, common.ErrNWCControl
	}
	media := protocol == "nelvi-nms-v1"
	if (media && r.Status.GraphicsProtocol != "nelvi-ngs-v1") || (!media && protocol != r.Status.GraphicsProtocol) {
		return nil, common.ErrNWCControl
	}
	if m.closing || !r.Status.GraphicsReady || ctx.Err() != nil {
		return nil, errors.New("P7_GRAPHICS_NOT_READY")
	}
	streams := l.graphics
	if media {
		streams = l.audio
	}
	if s := streams[b.Session]; s != nil && !s.closed.Load() {
		return nil, errors.New("P7_GRAPHICS_ALREADY_ATTACHED")
	}
	dial, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var c *net.UnixConn
	if media {
		c, e = l.processes[b.Session].attachNWCStream(dial, r, common.NWCAttachAudio)
	} else if protocol == "nelvi-ngs-v1" {
		c, e = l.processes[b.Session].attachNWC(dial, r)
	} else {
		c, e = l.dialGraphics(dial, r)
	}
	if e != nil {
		return nil, e
	}
	s := &graphicsStream{UnixConn: c}
	if media {
		if l.audio == nil {
			l.audio = map[string]*graphicsStream{}
		}
		l.audio[b.Session] = s
	} else {
		if l.graphics == nil {
			l.graphics = map[string]*graphicsStream{}
		}
		l.graphics[b.Session] = s
	}
	// The adapter must close on disconnect/revocation. Context cancellation and
	// the existing stop/recovery paths also close the exact owned stream.
	s.stop = context.AfterFunc(ctx, func() { _ = c.Close(); s.closed.Store(true) })
	return s, nil
}

func (l *sessionLedger) verifyGraphicsFrame(ctx context.Context, r sessionRecord) error {
	return l.verifyGraphicsFrameSize(ctx, r, nil)
}
func (l *sessionLedger) verifyGraphicsFrameSize(ctx context.Context, r sessionRecord, expected *DisplaySize) error {
	if r.Status.GraphicsProtocol == "nelvi-ngs-v1" {
		if expected != nil {
			return common.ErrNWCControl
		}
		if l.blocked || r.Epoch != l.epoch || !r.Status.ProcessStarted {
			return common.ErrNWCControl
		}
		ok, e := l.processes[r.Status.Binding.Session].nwcCommand(ctx, r, common.NWCProbe, 0, nil)
		if e != nil {
			return e
		}
		if !ok {
			return errors.New("NWC_FRAME_NOT_READY")
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	c, err := l.dialGraphics(ctx, r)
	if err != nil {
		return err
	}
	defer c.Close()
	peer, err := inspectGraphicsPeer(c, r)
	if err != nil {
		return err
	}
	deadline, _ := ctx.Deadline()
	if err = c.SetDeadline(deadline); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	if err = firstRFBFrameSize(c, expected); err != nil {
		return err
	}
	state, err := l.ownedState(ctx, r)
	if err != nil || state.Status != "running" || ctx.Err() != nil {
		return errors.New("P7_GRAPHICS_PROCESS_CHANGED")
	}
	return peer.verify(c, r)
}

// Pin the session's graphics directory once; both RFB and compositor IPC
// use the same verified private mount and mapped owner.
func (l *sessionLedger) openGraphicsDir(r sessionRecord) (int, uint32, error) {
	bundle, e := syscall.Open(l.bundle(r.Status.Binding.Session), syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if e != nil {
		return -1, 0, e
	}
	defer syscall.Close(bundle)
	var bs syscall.Stat_t
	if e = syscall.Fstat(bundle, &bs); e != nil || (fileIdentity{uint64(bs.Dev), bs.Ino}) != r.Bundle {
		return -1, 0, errors.New("P7_GRAPHICS_BUNDLE_IDENTITY")
	}
	dir, e := syscall.Openat(bundle, "graphics", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if e != nil {
		return -1, 0, e
	}
	var st syscall.Stat_t
	uid := r.Mapping.Base + 65532
	if e = syscall.Fstat(dir, &st); e != nil || st.Uid != uid || st.Gid != uid || st.Mode&0777 != 0700 {
		syscall.Close(dir)
		return -1, 0, errors.New("P7_GRAPHICS_DIRECTORY_IDENTITY")
	}
	return dir, uid, nil
}

var swaySocketName = regexp.MustCompile(`^sway-ipc\.65532\.[1-9][0-9]*\.sock$`)

func compositorSocket(dir int) (string, error) {
	dup, e := syscall.Dup(dir)
	if e != nil {
		return "", e
	}
	f := os.NewFile(uintptr(dup), "graphics")
	defer f.Close()
	entries, e := f.Readdirnames(257)
	if e != nil && e != io.EOF {
		return "", e
	}
	if len(entries) > 256 {
		return "", errors.New("P7_COMPOSITOR_DIRECTORY_BOUND")
	}
	name := ""
	for _, n := range entries {
		if swaySocketName.MatchString(n) {
			if name != "" {
				return "", errors.New("P7_COMPOSITOR_SOCKET_AMBIGUOUS")
			}
			name = n
		}
	}
	if name == "" {
		return "", errors.New("P7_COMPOSITOR_SOCKET_UNAVAILABLE")
	}
	return name, nil
}

// Sway i3 IPC: fixed magic, little-endian length and message type. Only
// RUN_COMMAND and GET_OUTPUTS are used with manager-generated payloads.
func swayIPC(c io.ReadWriter, typ uint32, payload string) ([]byte, error) {
	if (typ != 0 && typ != 3) || len(payload) > 128 {
		return nil, errors.New("P7_COMPOSITOR_REQUEST_INVALID")
	}
	header := make([]byte, 14)
	copy(header, "i3-ipc")
	binary.LittleEndian.PutUint32(header[6:], uint32(len(payload)))
	binary.LittleEndian.PutUint32(header[10:], typ)
	request := append(header, []byte(payload)...)
	if n, e := c.Write(request); e != nil || n != len(request) {
		return nil, errors.New("P7_COMPOSITOR_REQUEST_FAILED")
	}
	if _, e := io.ReadFull(c, header); e != nil || string(header[:6]) != "i3-ipc" || binary.LittleEndian.Uint32(header[10:]) != typ {
		return nil, errors.New("P7_COMPOSITOR_REPLY_INVALID")
	}
	n := binary.LittleEndian.Uint32(header[6:])
	if n == 0 || n > 1<<20 {
		return nil, errors.New("P7_COMPOSITOR_REPLY_BOUND")
	}
	body := make([]byte, n)
	_, e := io.ReadFull(c, body)
	return body, e
}
func compositorSize(raw []byte) (DisplaySize, error) {
	var outputs []struct {
		Name      string
		Active    bool
		Mode      DisplaySize `json:"current_mode"`
		Rect      DisplaySize `json:"rect"`
		Scale     float64     `json:"scale"`
		Transform string      `json:"transform"`
	}
	if json.Unmarshal(raw, &outputs) != nil {
		return DisplaySize{}, errors.New("P7_COMPOSITOR_OUTPUT_INVALID")
	}
	var out DisplaySize
	for _, o := range outputs {
		if o.Name == "HEADLESS-1" && o.Active {
			if o.Mode == (DisplaySize{}) && o.Scale == 1 && (o.Transform == "normal" || o.Transform == "") {
				o.Mode = o.Rect
			}
			if out != (DisplaySize{}) || !o.Mode.valid() {
				return DisplaySize{}, errors.New("P7_COMPOSITOR_OUTPUT_INVALID")
			}
			out = o.Mode
		}
	}
	if !out.valid() {
		return out, errors.New("P7_COMPOSITOR_OUTPUT_UNAVAILABLE")
	}
	return out, nil
}

func (m *Manager) ResizeSession(ctx context.Context, b SessionBinding, authorize func(SessionBinding) error, size DisplaySize) (SessionStatus, error) {
	if m == nil || m.lifecycle == nil || !size.valid() {
		return SessionStatus{}, errors.New("P7_DISPLAY_SIZE_INVALID")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.lifecycle
	r, e := l.authorized(b, authorize)
	if e != nil {
		return SessionStatus{}, e
	}
	if m.closing || l.blocked || !r.Status.GraphicsReady || r.Status.Phase != "graphics-ready" {
		return r.copyStatus(), errors.New("P7_GRAPHICS_NOT_READY")
	}
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	if e = l.verifyPauseState(ctx, r, false); e != nil {
		return r.copyStatus(), e
	}
	dir, uid, e := l.openGraphicsDir(r)
	if e != nil {
		return r.copyStatus(), e
	}
	defer syscall.Close(dir)
	name, e := compositorSocket(dir)
	if e != nil {
		return r.copyStatus(), e
	}
	c, e := dialPinnedSessionSocket(ctx, dir, uid, name)
	if e != nil {
		return r.copyStatus(), e
	}
	defer c.Close()
	peer, e := inspectGraphicsPeer(c, r)
	if e != nil {
		return r.copyStatus(), e
	}
	deadline, _ := ctx.Deadline()
	if e = c.SetDeadline(deadline); e != nil {
		return r.copyStatus(), e
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	raw, e := swayIPC(c, 3, "")
	if e != nil {
		return r.copyStatus(), e
	}
	actual, e := compositorSize(raw)
	if e != nil {
		return r.copyStatus(), e
	}
	if actual != size {
		raw, e = swayIPC(c, 0, fmt.Sprintf("output HEADLESS-1 mode --custom %dx%d", size.Width, size.Height))
		if e != nil {
			return r.copyStatus(), e
		}
		var reply []struct{ Success bool }
		if json.Unmarshal(raw, &reply) != nil || len(reply) != 1 {
			return r.copyStatus(), errors.New("P7_COMPOSITOR_REPLY_INVALID")
		}
		for {
			raw, e = swayIPC(c, 3, "")
			if e != nil {
				return r.copyStatus(), e
			}
			actual, e = compositorSize(raw)
			if e != nil {
				return r.copyStatus(), e
			}
			if actual == size {
				break
			}
			if !reply[0].Success {
				return r.copyStatus(), errors.New("P7_COMPOSITOR_RESIZE_REJECTED")
			}
			select {
			case <-ctx.Done():
				return r.copyStatus(), ctx.Err()
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	// The compositor confirms the mode; the existing RFB viewer receives the
	// DesktopSize update. Do not start a second viewer or fetch a raw frame
	// for every resize. Startup still requires a verified first RFB frame.
	return r.copyStatus(), peer.verify(c, r)
}

// The manager reports the exact fixed stage instead of hiding a resize failure
// behind a generic 503. Do not return arbitrary kernel errors or host paths.
func resizeErrorCode(err error) string {
	if err == nil {
		return "P7_COMPOSITOR_RESIZE_UNVERIFIED"
	}
	switch err.Error() {
	case "P7_DISPLAY_SIZE_INVALID", "P7_GRAPHICS_NOT_READY", "P7_GRAPHICS_BINDING_UNAVAILABLE",
		"P5_SESSION_PAUSE_STATE_UNVERIFIED", "P5_CGROUP_FREEZE_UNVERIFIED",
		"P7_GRAPHICS_BUNDLE_IDENTITY", "P7_GRAPHICS_DIRECTORY_IDENTITY",
		"P7_GRAPHICS_SOCKET_NAME", "P7_GRAPHICS_SOCKET_IDENTITY", "P7_GRAPHICS_TRANSPORT",
		"P7_GRAPHICS_PEER_IDENTITY", "P7_GRAPHICS_PEER_NAMESPACE", "P7_GRAPHICS_PEER_CGROUP",
		"P7_COMPOSITOR_DIRECTORY_BOUND", "P7_COMPOSITOR_SOCKET_AMBIGUOUS", "P7_COMPOSITOR_SOCKET_UNAVAILABLE",
		"P7_COMPOSITOR_REQUEST_INVALID", "P7_COMPOSITOR_REQUEST_FAILED", "P7_COMPOSITOR_REPLY_INVALID",
		"P7_COMPOSITOR_REPLY_BOUND", "P7_COMPOSITOR_OUTPUT_INVALID", "P7_COMPOSITOR_OUTPUT_UNAVAILABLE",
		"P7_COMPOSITOR_RESIZE_REJECTED":
		return err.Error()
	}
	var timeout net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout() {
		return "P7_COMPOSITOR_RESIZE_TIMEOUT"
	}
	return "P7_COMPOSITOR_RESIZE_UNVERIFIED"
}
