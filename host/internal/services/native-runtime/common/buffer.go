package common

import (
	"errors"
	"io"
	"sync"
)

var ErrBudget = errors.New("native graphics: allocation budget exceeded")
var ErrLease = errors.New("native graphics: invalid or released buffer lease")

// Budget is an allocation accounting domain, not a container resource quota.
// A reservation counts until the last immutable snapshot reference is freed.
type Budget struct {
	mu          sync.Mutex
	limit, used uint64
}

func NewBudget(limit uint64) *Budget { return &Budget{limit: limit} }
func (b *Budget) Used() uint64       { b.mu.Lock(); defer b.mu.Unlock(); return b.used }
func (b *Budget) reserve(n uint64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n == 0 || n > b.limit-b.used {
		return false
	}
	b.used += n
	return true
}
func (b *Budget) release(n uint64) { b.mu.Lock(); defer b.mu.Unlock(); b.used -= n }

// SnapshotMetadata identifies canonical premultiplied RGBA8 pixels.
type SnapshotMetadata struct {
	WindowID, FrameID  uint64
	RendererGeneration uint64 // internal renderer identity; never sent on the wire
	Geometry           Geometry
	Damage             []Rect
}
type snapshot struct {
	mu     sync.Mutex
	budget *Budget
	refs   uint64
	size   uint64
	data   []byte
	meta   SnapshotMetadata
}

// Lease is an individually releasable handle; use Acquire to share ownership.
// There is deliberately no method returning the mutable backing slice.
type leaseHandle struct {
	mu   sync.Mutex
	s    *snapshot
	meta *SnapshotMetadata
}
type Lease struct{ h *leaseHandle }

// ReadSnapshot reserves before allocating, copies the source into owned
// storage and never publishes partial content. Reader must supply exactly the
// declared image bytes; protocol parsers must validate the enclosing length.
func ReadSnapshot(b *Budget, m SnapshotMetadata, src io.Reader) (*Lease, error) {
	if b == nil || src == nil || m.WindowID == 0 || m.FrameID == 0 || len(m.Damage) > MaxDamageRects {
		return nil, ErrLease
	}
	w, h, n, e := m.Geometry.PhysicalSize()
	if e != nil {
		return nil, e
	}
	for _, r := range m.Damage {
		if !ContainsPhysical(r, w, h) {
			return nil, ErrGeometry
		}
	}
	if !b.reserve(n) {
		return nil, ErrBudget
	}
	data := make([]byte, int(n))
	if _, e = io.ReadFull(src, data); e != nil {
		b.release(n)
		return nil, e
	}
	// Canonical alpha is premultiplied; no nonzero colour under zero alpha.
	for i := 0; i < len(data); i += 4 {
		a := data[i+3]
		if data[i] > a || data[i+1] > a || data[i+2] > a {
			b.release(n)
			return nil, ErrLease
		}
	}
	m.Damage = append([]Rect(nil), m.Damage...)
	return &Lease{h: &leaseHandle{s: &snapshot{budget: b, refs: 1, size: n, data: data, meta: m}}}, nil
}
func (l *Lease) Acquire() (*Lease, error) {
	if l == nil || l.h == nil {
		return nil, ErrLease
	}
	l.h.mu.Lock()
	defer l.h.mu.Unlock()
	s := l.h.s
	if s == nil {
		return nil, ErrLease
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refs == ^uint64(0) {
		return nil, ErrLease
	}
	s.refs++
	return &Lease{h: &leaseHandle{s: s, meta: l.h.meta}}, nil
}
func (l *Lease) Metadata() (SnapshotMetadata, error) {
	if l == nil || l.h == nil {
		return SnapshotMetadata{}, ErrLease
	}
	l.h.mu.Lock()
	defer l.h.mu.Unlock()
	if l.h.s == nil {
		return SnapshotMetadata{}, ErrLease
	}
	m := l.h.s.meta
	if l.h.meta != nil {
		m = *l.h.meta
	}
	m.Damage = append([]Rect(nil), m.Damage...)
	return m, nil
}

// ReadAt copies pixels without exposing the underlying slice. Release and
// reads of the same handle are serialized; other handles remain independent.
func (l *Lease) ReadAt(p []byte, off int64) (int, error) {
	if l == nil || l.h == nil {
		return 0, ErrLease
	}
	l.h.mu.Lock()
	defer l.h.mu.Unlock()
	if l.h.s == nil || off < 0 {
		return 0, ErrLease
	}
	if len(p) == 0 {
		return 0, nil
	}
	if off >= int64(len(l.h.s.data)) {
		return 0, io.EOF
	}
	n := copy(p, l.h.s.data[int(off):])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}
func (l *Lease) Release() error {
	if l == nil || l.h == nil {
		return ErrLease
	}
	l.h.mu.Lock()
	defer l.h.mu.Unlock()
	s := l.h.s
	if s == nil {
		return ErrLease
	}
	l.h.s = nil
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refs--
	if s.refs == 0 {
		s.data = nil
		s.budget.release(s.size)
	}
	return nil
}

// WithScratch accounts temporary byte storage in the same budget as owned
// snapshots. The callback must not retain the scratch slice after returning.
func (b *Budget) WithScratch(n uint64, use func([]byte) error) error {
	if b == nil || use == nil || n == 0 || n > uint64(^uint(0)>>1) || !b.reserve(n) {
		return ErrBudget
	}
	defer b.release(n)
	return use(make([]byte, int(n)))
}

// SameSnapshot reports whether two live handles refer to the same immutable
// allocation. It does not expose pixel storage or change ownership.
func (l *Lease) SameSnapshot(other *Lease) bool {
	if l == nil || other == nil || l.h == nil || other.h == nil {
		return false
	}
	l.h.mu.Lock()
	s := l.h.s
	l.h.mu.Unlock()
	other.h.mu.Lock()
	t := other.h.s
	other.h.mu.Unlock()
	return s != nil && s == t
}

// Reframe shares immutable pixels only inside the same accounting domain.
// A new presentation identity owns its own metadata and independent reference;
// the source metadata, allocation and existing transport leases stay intact.
func (l *Lease) Reframe(b *Budget, m SnapshotMetadata) (*Lease, error) {
	if l == nil || l.h == nil || b == nil || m.WindowID == 0 || m.FrameID == 0 || len(m.Damage) > MaxDamageRects {
		return nil, ErrLease
	}
	w, h, _, e := m.Geometry.PhysicalSize()
	if e != nil {
		return nil, e
	}
	for _, r := range m.Damage {
		if !ContainsPhysical(r, w, h) {
			return nil, ErrGeometry
		}
	}
	l.h.mu.Lock()
	defer l.h.mu.Unlock()
	s := l.h.s
	if s == nil || s.budget != b {
		return nil, ErrLease
	}
	source := s.meta
	if l.h.meta != nil {
		source = *l.h.meta
	}
	sw, sh, _, e := source.Geometry.PhysicalSize()
	if e != nil || w != sw || h != sh {
		return nil, ErrGeometry
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refs == ^uint64(0) {
		return nil, ErrLease
	}
	s.refs++
	m.Damage = append([]Rect(nil), m.Damage...)
	return &Lease{h: &leaseHandle{s: s, meta: &m}}, nil
}

// ReserveExternal charges bounded native codec storage before its allocation.
func (b *Budget) ReserveExternal(n uint64) (func(), error) {
	if b == nil || !b.reserve(n) {
		return nil, ErrBudget
	}
	var once sync.Once
	return func() { once.Do(func() { b.release(n) }) }, nil
}
