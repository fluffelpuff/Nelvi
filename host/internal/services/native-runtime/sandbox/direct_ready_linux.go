package sandbox

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"regexp"
	"syscall"
)

// The existing private readiness pipe is writable only by trusted bootstrap
// code, never by the application. Carry a bounded failure frame before exit;
// do not copy raw diagnostic paths or application output into update errors.
var directReadyCode = regexp.MustCompile(`^NATIVE_DIRECT_[A-Z0-9_]{2,100}\b`)

func reportDirectInitFailure(w io.Writer, fallback string, err error) error {
	code := directReadyCode.FindString(err.Error())
	if code == "" {
		code = fallback
	}
	if directReadyCode.FindString(code) != code || len(code) > 114 {
		return errors.New("NATIVE_DIRECT_READY_CODE")
	}
	var errno syscall.Errno
	_ = errors.As(err, &errno)
	if errno > 4095 {
		errno = 0
	}
	frame := make([]byte, 4+len(code))
	frame[0], frame[1] = 0, byte(len(code))
	binary.BigEndian.PutUint16(frame[2:4], uint16(errno))
	copy(frame[4:], code)
	n, e := w.Write(frame)
	if e == nil && n != len(frame) {
		return io.ErrShortWrite
	}
	return e
}

func readDirectInitReady(r io.Reader) error {
	var ack [1]byte
	if _, e := io.ReadFull(r, ack[:]); e != nil {
		return fmt.Errorf("NATIVE_DIRECT_INIT_FAILED: NATIVE_DIRECT_READY_EOF_OR_TIMEOUT: %w", e)
	}
	if ack[0] == 1 {
		return nil
	}
	if ack[0] != 0 {
		return errors.New("NATIVE_DIRECT_INIT_FAILED: NATIVE_DIRECT_READY_FRAME")
	}
	var header [3]byte
	if _, e := io.ReadFull(r, header[:]); e != nil {
		return fmt.Errorf("NATIVE_DIRECT_INIT_FAILED: NATIVE_DIRECT_READY_FRAME: %w", e)
	}
	if header[0] == 0 || header[0] > 114 || binary.BigEndian.Uint16(header[1:]) > 4095 {
		return errors.New("NATIVE_DIRECT_INIT_FAILED: NATIVE_DIRECT_READY_FRAME")
	}
	code := make([]byte, int(header[0]))
	if _, e := io.ReadFull(r, code); e != nil {
		return fmt.Errorf("NATIVE_DIRECT_INIT_FAILED: NATIVE_DIRECT_READY_FRAME: %w", e)
	}
	if directReadyCode.FindString(string(code)) != string(code) {
		return errors.New("NATIVE_DIRECT_INIT_FAILED: NATIVE_DIRECT_READY_CODE")
	}
	if errno := binary.BigEndian.Uint16(header[1:]); errno != 0 {
		return fmt.Errorf("NATIVE_DIRECT_INIT_FAILED: %w,%w", errors.New(string(code)), fmt.Errorf("NATIVE_DIRECT_ERRNO_%d: %w", errno, syscall.Errno(errno)))
	}
	return fmt.Errorf("NATIVE_DIRECT_INIT_FAILED: %w", errors.New(string(code)))
}
