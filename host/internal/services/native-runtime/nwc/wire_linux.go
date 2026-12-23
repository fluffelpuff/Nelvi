//go:build linux

package nwc

import (
	"encoding/binary"
	"errors"
	"io"
	"nelvi.host/internal/services/native-runtime/common"
	"net"
	"os"
	"sync"
	"syscall"
	"time"
)

var ErrWire = errors.New("native graphics: malformed Wayland stream")

const maxWaylandMessage = 65532

// A peer may send the bytes of subsequent requests before delivering the
// ancillary descriptors of the current one. Bound that read-ahead per client.
const maxWaylandReadAhead = 256 << 10

// Wire is the per-client Wayland Unix stream. Read and TakeFDs are owned by
// one dispatcher; events may be written concurrently, but are serialized.
// Closing the socket interrupts an in-flight receive. The dispatcher must
// call Close when it exits, including after any malformed request.
// FD arguments are ancillary and have no in-band word; they are dequeued in
// signature order, not assigned to the recvmsg that happened to carry them.
type Wire struct {
	conn            *net.UnixConn
	readMu, writeMu sync.Mutex
	fds             []*os.File
	ahead           []byte
	aheadStart      int
	closed          bool
}

func NewWire(c *net.UnixConn) (*Wire, error) {
	if c == nil || c.LocalAddr() == nil || c.LocalAddr().Network() != "unix" {
		return nil, ErrWire
	}
	return &Wire{conn: c}, nil
}
func (w *Wire) Close() error {
	err := w.conn.Close()
	w.readMu.Lock()
	defer w.readMu.Unlock()
	if !w.closed {
		w.closed = true
		w.clearReceive()
	}
	return err
}
func (w *Wire) clearReceive() {
	for _, f := range w.fds {
		_ = f.Close()
	}
	w.fds = nil
	w.ahead = nil
	w.aheadStart = 0
}
func (w *Wire) fail(err error) error {
	w.clearReceive()
	w.closed = true
	_ = w.conn.Close()
	return err
}

// ReadMsgUnix on Linux uses MSG_CMSG_CLOEXEC. Even on CTRUNC, close every
// descriptor returned by the kernel; Linux closes undisclosed truncated FDs.
func (w *Wire) receive(b []byte) (int, error) {
	var oob [512]byte // enough for a batch of 64 descriptors, including header
	n, on, flags, _, err := w.conn.ReadMsgUnix(b, oob[:])
	bad := flags&(syscall.MSG_CTRUNC|syscall.MSG_TRUNC) != 0
	if on > 0 {
		msgs, e := syscall.ParseSocketControlMessage(oob[:on])
		if e != nil {
			bad = true
		}
		for _, m := range msgs {
			if m.Header.Level != syscall.SOL_SOCKET || m.Header.Type != syscall.SCM_RIGHTS {
				bad = true
				continue
			}
			fds, e := syscall.ParseUnixRights(&m)
			if e != nil {
				bad = true
				continue
			}
			for _, fd := range fds {
				if bad || len(w.fds) >= common.MaxFDsPerBatch {
					_ = syscall.Close(fd)
					bad = true
					continue
				}
				w.fds = append(w.fds, os.NewFile(uintptr(fd), "wayland-rights"))
			}
		}
	}
	if bad {
		return 0, ErrWire
	}
	if err != nil {
		return 0, err
	}
	if n == 0 {
		return 0, io.EOF
	}
	return n, nil
}

func (w *Wire) readExact(b []byte) error {
	if w.aheadStart < len(w.ahead) {
		n := copy(b, w.ahead[w.aheadStart:])
		w.aheadStart += n
		b = b[n:]
		if w.aheadStart == len(w.ahead) {
			w.ahead = nil
			w.aheadStart = 0
		}
	}
	for len(b) > 0 {
		n, err := w.receive(b)
		if err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}
func (w *Wire) Read() (Message, error) {
	w.readMu.Lock()
	defer w.readMu.Unlock()
	if w.closed {
		return Message{}, net.ErrClosed
	}
	var h [8]byte
	if e := w.readExact(h[:]); e != nil {
		return Message{}, w.fail(e)
	}
	id, word := binary.NativeEndian.Uint32(h[:4]), binary.NativeEndian.Uint32(h[4:])
	size := int(word >> 16)
	if id == 0 || size < 8 || size > maxWaylandMessage || size%4 != 0 {
		return Message{}, w.fail(ErrWire)
	}
	m := Message{Object: id, Opcode: uint16(word), Body: make([]byte, size-8)}
	if e := w.readExact(m.Body); e != nil {
		return Message{}, w.fail(e)
	}
	return m, nil
}
func (w *Wire) TakeFDs(n int) ([]*os.File, error) {
	w.readMu.Lock()
	defer w.readMu.Unlock()
	if w.closed {
		return nil, net.ErrClosed
	}
	if n < 0 || n > common.MaxFDsPerBatch {
		return nil, w.fail(ErrWire)
	}
	// Do not dispatch the current request until all its FDs are present.
	// Read ahead using recvmsg, not Read, so later ancillary data cannot be
	// lost. Preserve the accompanying bytes for subsequent Read calls.
	// Socket close/cancellation interrupts this wait just like readExact.
	if len(w.fds) < n {
		if w.ahead == nil {
			w.ahead = make([]byte, 0, maxWaylandReadAhead)
		} else if w.aheadStart != 0 {
			w.ahead = w.ahead[:copy(w.ahead, w.ahead[w.aheadStart:])]
			w.aheadStart = 0
		}
		for len(w.fds) < n {
			if len(w.ahead) == maxWaylandReadAhead {
				return nil, w.fail(ErrWire)
			}
			count, err := w.receive(w.ahead[len(w.ahead):maxWaylandReadAhead])
			if err != nil {
				return nil, w.fail(err)
			}
			w.ahead = w.ahead[:len(w.ahead)+count]
		}
	}
	result := append([]*os.File(nil), w.fds[:n]...)
	copy(w.fds, w.fds[n:])
	clear(w.fds[len(w.fds)-n:])
	w.fds = w.fds[:len(w.fds)-n]
	return result, nil
}

// Send borrows the caller's descriptors only for this call. On short write
// or ancillary failure the connection is unusable, and must be closed.
func (w *Wire) Send(m Message, files []*os.File) error {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	if m.Object == 0 || len(m.Body) > maxWaylandMessage-8 || len(m.Body)%4 != 0 || len(files) > common.MaxFDsPerBatch {
		return ErrWire
	}
	buf := make([]byte, 8+len(m.Body))
	binary.NativeEndian.PutUint32(buf, m.Object)
	binary.NativeEndian.PutUint32(buf[4:], uint32(len(buf))<<16|uint32(m.Opcode))
	copy(buf[8:], m.Body)
	var rights []byte
	if len(files) > 0 {
		fds := make([]int, len(files))
		for i, f := range files {
			if f == nil {
				return ErrWire
			}
			fds[i] = int(f.Fd())
		}
		rights = syscall.UnixRights(fds...)
	}
	if err := w.conn.SetWriteDeadline(time.Now().Add(coreWriteTimeout)); err != nil {
		return err
	}
	defer w.conn.SetWriteDeadline(time.Time{})
	n, on, e := w.conn.WriteMsgUnix(buf, rights, nil)
	if e != nil || n != len(buf) || on != len(rights) {
		_ = w.conn.Close()
		if e != nil {
			return e
		}
		return io.ErrShortWrite
	}
	return nil
}
