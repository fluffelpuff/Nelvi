package nwc

import (
	"os"
	"sync"

	"nelvi.host/internal/services/native-runtime/common"
)

// SHMPool owns a descriptor received from the Wayland transport. Destroying
// the pool object does not destroy its buffers or pending attachments. The
// descriptor closes only when the last reference is released.
type SHMPool struct {
	mu        sync.Mutex
	file      *os.File
	size      int64
	refs      uint32
	destroyed bool
}

// NewSHMPool consumes file on both success and failure.
func NewSHMPool(file *os.File, size int32) (*SHMPool, error) {
	if file == nil {
		return nil, ErrSHM
	}
	if !validPool(file, int64(size)) {
		_ = file.Close()
		return nil, ErrSHM
	}
	return &SHMPool{file: file, size: int64(size), refs: 1}, nil
}
func validPool(file *os.File, size int64) bool {
	if file == nil || size <= 0 || size > 1<<31-1 {
		return false
	}
	info, err := file.Stat()
	return err == nil && info.Mode().IsRegular() && info.Size() >= size
}
func (p *SHMPool) Resize(size int32) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.destroyed || int64(size) < p.size || !validPool(p.file, int64(size)) {
		return ErrSHM
	}
	p.size = int64(size)
	return nil
}
func (p *SHMPool) releaseLocked() {
	p.refs--
	if p.refs == 0 {
		_ = p.file.Close()
		p.file = nil
	}
}
func (p *SHMPool) Destroy() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.destroyed {
		p.destroyed = true
		p.releaseLocked()
	}
}

// PoolBuffer is a Wayland wl_buffer resource, not a copied image. Destroy
// retires the protocol object; already attached references stay valid until
// commit or replacement and must not emit a release event for the retired ID.
type PoolBuffer struct {
	mu        sync.Mutex
	pool      *SHMPool
	layout    SHMBuffer
	id        uint32
	refs      uint32
	destroyed bool
}

func (p *SHMPool) CreateBuffer(id uint32, offset, w, h, stride int32, format SHMFormat) (*PoolBuffer, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.destroyed || id == 0 || p.refs == ^uint32(0) {
		return nil, ErrSHM
	}
	b := SHMBuffer{File: p.file, PoolSize: p.size, Offset: int64(offset), Stride: int64(stride), Width: w, Height: h, Format: format}
	if !b.validLayout() || !validPool(p.file, p.size) {
		return nil, ErrSHM
	}
	p.refs++
	return &PoolBuffer{pool: p, layout: b, id: id, refs: 1}, nil
}
func (b *PoolBuffer) releaseLocked() {
	b.refs--
	if b.refs == 0 {
		b.pool.mu.Lock()
		b.pool.releaseLocked()
		b.pool.mu.Unlock()
	}
}
func (b *PoolBuffer) Destroy() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.destroyed {
		b.destroyed = true
		b.releaseLocked()
	}
}
func (b *PoolBuffer) Attach() (*SHMAttachment, error) {
	if b == nil {
		return nil, ErrSHM
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.destroyed || b.refs == ^uint32(0) {
		return nil, ErrSHM
	}
	b.refs++
	return &SHMAttachment{buffer: b}, nil
}

// SHMAttachment is an individually owned pending surface reference. Import
// copies into the pipeline's shared budget; the caller completes the buffer
// release only after a successful copy. No borrowed FD escapes the lock.
type SHMAttachment struct {
	mu     sync.Mutex
	buffer *PoolBuffer
}

func (a *SHMAttachment) Import(p *Pipeline, surfaceID, frame uint64) (*common.Lease, uint32, error) {
	if a == nil || p == nil {
		return nil, 0, ErrSHM
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	b := a.buffer
	if b == nil {
		return nil, 0, ErrSHM
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pool.mu.Lock()
	defer b.pool.mu.Unlock()
	l := b.layout
	l.PoolSize = b.pool.size
	l.File = b.pool.file
	w, h := uint32(l.Width), uint32(l.Height)
	g := common.Geometry{RootWidth: w, RootHeight: h, Canvas: common.Rect{Width: w, Height: h}, Scale: common.ScaleUnit, Revision: 1}
	image, err := p.ImportSHM(l, common.SnapshotMetadata{WindowID: surfaceID, FrameID: frame, Geometry: g})
	if err != nil {
		return nil, 0, err
	}
	if b.destroyed {
		return image, 0, nil
	}
	return image, b.id, nil
}
func (a *SHMAttachment) Release() {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.buffer != nil {
		b := a.buffer
		b.mu.Lock()
		b.releaseLocked()
		b.mu.Unlock()
		a.buffer = nil
	}
}

// discard consumes a pending attach without reading pixels; the old committed
// image stays immutable. Return a release event only for a live wl_buffer.
func (a *SHMAttachment) discard() uint32 {
	if a == nil {
		return 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	b := a.buffer
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var id uint32
	if !b.destroyed {
		id = b.id
	}
	b.releaseLocked()
	a.buffer = nil
	return id
}
