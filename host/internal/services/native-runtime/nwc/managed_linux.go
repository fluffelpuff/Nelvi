//go:build linux

package nwc

import (
	"context"
	"fmt"
	"io"
	"nelvi.host/internal/services/native-runtime/common"
	"nelvi.host/internal/services/native-runtime/nms"
	"net"
	"os"
	"sync/atomic"
	"syscall"
	"time"
)

// ServeManaged is the compositor's trusted bootstrap, not a public socket.
// The only application-facing listener is Wayland. The manager's inherited
// control descriptor supplies probes and stream attachments.
func ServeManaged(ctx context.Context, listener *net.UnixListener, catalog *Catalog, uid, gid uint32, layout string, control *net.UnixConn, ready io.WriteCloser, onGPUStall ...func()) error {
	if control == nil || ready == nil || catalog == nil || len(onGPUStall) > 1 {
		return ErrProtocol
	}
	if err := checkManagedProfile(catalog); err != nil {
		return err
	}
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	defer control.Close()
	defer ready.Close()
	m := &managedNWC{control: control, ready: ready, attachments: make(chan NGSAttachment, 1), cancel: cancel, done: make(chan struct{})}
	if len(onGPUStall) == 1 {
		m.onGPUStall = onGPUStall[0]
	}
	return serveCoreListener(c, listener, catalog, uid, gid, layout, nil, m)
}

type managedNWC struct {
	control     *net.UnixConn
	ready       io.WriteCloser
	attachments chan NGSAttachment
	cancel      context.CancelFunc
	done        chan struct{}
	onGPUStall  func()
	audioActive atomic.Bool
}

func (m *managedNWC) start(ctx context.Context, source graphicsSource) error {
	go func() {
		defer close(m.done)
		defer close(m.attachments)
		defer m.cancel()
		defer m.control.Close()
		registered, launched, renderConfigured := false, false, false
		for {
			var proof common.RenderNodeIdentity
			op, epoch, f, e := common.ReadNWCRequest(m.control, &proof)
			if e != nil {
				return
			}
			ok := false
			if !launched {
				if op == common.NWCRegister && !registered {
					exe, e := os.Open("/proc/self/exe")
					if e != nil {
						return
					}
					rights := syscall.UnixRights(int(exe.Fd()))
					_ = m.control.SetWriteDeadline(time.Now().Add(2 * time.Second))
					n, o, e := m.control.WriteMsgUnix([]byte{1}, rights, nil)
					_ = exe.Close()
					if e != nil || n != 1 || o != len(rights) {
						return
					}
					registered = true
					continue
				}
				if op == common.NWCRenderNode && registered && !renderConfigured && m.onGPUStall != nil {
					renderConfigured = true
					obs, err := source.s.pipeline.configureHardware(f, proof, m.onGPUStall)
					_ = f.Close()
					if err != nil {
						return
					}
					// ACK is completion of renderer selection, NOT proof of hardware.
					if obs.Name == "hardware" {
						fmt.Fprintf(os.Stderr, "NGA_HARDWARE_VERIFIED driver=%s renderer=%q node=%d:%d\n", obs.Driver, obs.Renderer, obs.DeviceMajor, obs.DeviceMinor)
					} else {
						fmt.Fprintf(os.Stderr, "NGA_SOFTWARE reason=%s\n", obs.Reason)
					}
					_ = m.control.SetWriteDeadline(time.Now().Add(2 * time.Second))
					if n, e := m.control.Write([]byte{1}); e != nil || n != 1 {
						return
					}
					continue
				}
				if op != common.NWCLaunch || !registered {
					if f != nil {
						_ = f.Close()
					}
					return
				}
				_ = m.control.SetWriteDeadline(time.Now().Add(2 * time.Second))
				if n, e := m.control.Write([]byte{1}); e != nil || n != 1 {
					return
				}
				if _, e := m.ready.Write([]byte{1}); e != nil {
					return
				}
				if e := m.ready.Close(); e != nil {
					return
				}
				launched = true
				continue
			}
			switch op {
			case common.NWCProbe:
				images, err := source.Capture()
				if err == nil {
					for _, image := range images {
						if image.Window.State&1 != 0 && image.Window.State&8 == 0 {
							ok = true
						}
						_ = image.Lease.Release()
					}
				}
			case common.NWCAttachAudio:
				c, err := net.FileConn(f)
				_ = f.Close()
				if err == nil {
					if u, valid := c.(*net.UnixConn); valid && m.audioActive.CompareAndSwap(false, true) {
						ok = true
						go func() {
							defer m.audioActive.Store(false)
							if err := nms.ServePulsePlayback(ctx, u, func(src nms.PlaybackSource) error { return nms.ServePlayback(ctx, u, epoch, src) }); err != nil && ctx.Err() == nil {
								fmt.Fprintf(os.Stderr, "NMS playback detached: %v\n", err)
							}
						}()
					} else {
						_ = c.Close()
					}
				}
			case common.NWCAttach:
				c, err := net.FileConn(f)
				_ = f.Close()
				if err == nil {
					u, valid := c.(*net.UnixConn)
					if valid && u.LocalAddr().Network() == "unix" {
						select {
						case m.attachments <- NGSAttachment{Conn: u, Epoch: epoch}:
							ok = true
						case <-ctx.Done():
							_ = u.Close()
							return
						default:
							_ = u.Close()
						}
					} else {
						_ = c.Close()
					}
				}
			default:
				if f != nil {
					_ = f.Close()
				}
				return
			}
			b := byte(0)
			if ok {
				b = 1
			}
			_ = m.control.SetWriteDeadline(time.Now().Add(2 * time.Second))
			if n, e := m.control.Write([]byte{b}); e != nil || n != 1 {
				return
			}
		}
	}()
	return nil
}
func (m *managedNWC) close() {
	m.cancel()
	_ = m.control.Close()
	<-m.done
	for a := range m.attachments {
		_ = a.Conn.Close()
	}
}

// The listener must be in the already mounted mapped session directory; do
// not accept an app-selected path or overwrite a pre-existing endpoint.
func ManagedListener() (*net.UnixListener, error) {
	const dir = "/tmp/nelvi-wayland"
	const path = dir + "/wayland-0"
	st, e := os.Lstat(dir)
	if e != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
		return nil, ErrProtocol
	}
	if _, e = os.Lstat(path); !os.IsNotExist(e) {
		return nil, ErrProtocol
	}
	l, e := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if e != nil {
		return nil, e
	}
	if e = os.Chmod(path, 0600); e != nil {
		_ = l.Close()
		return nil, e
	}
	return l, nil
}
