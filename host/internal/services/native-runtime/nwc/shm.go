// Package nwc contains the native Wayland compositor's protocol and surface
// primitives. It does not activate a Wayland listener in this workstand.
package nwc

import (
	"encoding/binary"
	"errors"
	"io"
	"os"

	"nelvi.host/internal/services/native-runtime/common"
)

var ErrSHM = errors.New("native graphics: invalid Wayland SHM buffer")

type SHMFormat uint32

const (
	ARGB8888 SHMFormat = 0
	XRGB8888 SHMFormat = 1
)

// SHMBuffer describes a region of an already owned Wayland pool FD. The
// caller retains ownership of the FD and sends wl_buffer.release only after
// Snapshot returns. No guest mapping survives the read.
type SHMBuffer struct {
	File                     *os.File
	PoolSize, Offset, Stride int64
	Width, Height            int32
	Format                   SHMFormat
}

// Snapshot copies from the pool using pread, not mmap. A truncated backing
// file returns an error rather than risking SIGBUS in the compositor. A
// malicious writer can still race its own pixel bytes; the result is validated
// and immutable, not an attestation of the app's visual content.
func (b SHMBuffer) validLayout() bool {
	if b.File == nil || !common.ValidPhysicalSize(int(b.Width), int(b.Height)) || b.PoolSize <= 0 || b.Offset < 0 || b.Offset%4 != 0 || b.Stride < int64(b.Width)*4 || b.Stride%4 != 0 || b.Stride > int64(1<<31-1) || (b.Format != ARGB8888 && b.Format != XRGB8888) {
		return false
	}
	row := int64(b.Width) * 4
	// Check subtraction before addition/multiplication; protocol sizes are i32.
	return b.PoolSize <= 1<<31-1 && b.Offset <= b.PoolSize && row <= b.PoolSize-b.Offset && int64(b.Height-1) <= (b.PoolSize-b.Offset-row)/b.Stride
}

func (b SHMBuffer) Snapshot(budget *common.Budget, meta common.SnapshotMetadata) (*common.Lease, error) {
	if !b.validLayout() {
		return nil, ErrSHM
	}
	info, err := b.File.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() < b.PoolSize {
		return nil, ErrSHM
	}
	w, h, _, err := meta.Geometry.PhysicalSize()
	if err != nil || w != uint32(b.Width) || h != uint32(b.Height) {
		return nil, ErrSHM
	}
	lease, err := common.ReadSnapshot(budget, meta, &shmReader{buffer: b, initialSize: info.Size()})
	if err != nil {
		return nil, err
	}
	return lease, nil
}

type shmReader struct {
	buffer      SHMBuffer
	initialSize int64
	done        bool
}

func (r *shmReader) Read(out []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	r.done = true
	b := r.buffer
	row := int(b.Width) * 4
	if len(out) != row*int(b.Height) {
		return 0, ErrSHM
	}
	for y := 0; y < int(b.Height); y++ {
		p := out[y*row : (y+1)*row]
		if _, err := b.File.ReadAt(p, b.Offset+int64(y)*b.Stride); err != nil {
			return 0, err
		}
		for x := 0; x < len(p); x += 4 {
			v := binary.NativeEndian.Uint32(p[x : x+4])
			a := uint8(v >> 24)
			if b.Format == XRGB8888 {
				a = 255
			}
			p[x], p[x+1], p[x+2], p[x+3] = uint8(v>>16), uint8(v>>8), uint8(v), a
		}
	}
	info, err := b.File.Stat()
	if err != nil {
		return 0, err
	}
	if info.Size() != r.initialSize || info.Size() < b.PoolSize {
		return 0, ErrSHM
	}
	return len(out), nil
}
