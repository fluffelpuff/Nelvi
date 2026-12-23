package nwc

import (
	"context"
	"sync"

	"nelvi.host/internal/services/native-runtime/common"
	"nelvi.host/internal/services/native-runtime/nga"
)

// Pipeline owns the committed toplevel images for one runtime generation.
// The toplevel state machine or future child-surface dispatcher supplies layers
// after configure/commit checks. This is not a Wayland protocol server.
// All images and SHM imports share the same managed graphics budget.
type Pipeline struct {
	mu       sync.Mutex
	budget   *common.Budget
	renderer nga.Renderer
	ids      common.WindowIDs
	windows  map[uint64]*common.Lease
	closed   bool
}

func NewSoftwarePipeline() (*Pipeline, error) {
	b := common.NewBudget(common.GraphicsBudget)
	renderer, err := nga.NewFallback(b, nil)
	if err != nil {
		return nil, err
	}
	return &Pipeline{budget: b, renderer: renderer, windows: make(map[uint64]*common.Lease)}, nil
}

// ImportSHM returns an owned surface snapshot. The caller must release it on
// replacement/destruction; the renderer takes independent references.
func (p *Pipeline) ImportSHM(b SHMBuffer, m common.SnapshotMetadata) (*common.Lease, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, nga.ErrClosed
	}
	return b.Snapshot(p.budget, m)
}

// Map allocates a fresh never-reused presentation identity, but publishes it
// only after a nonempty scene has actually composed successfully.
func (p *Pipeline) Map(ctx context.Context, g common.Geometry, layers []nga.Layer) (uint64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, nga.ErrClosed
	}
	id, err := p.ids.Map()
	if err != nil {
		return 0, err
	}
	g.Revision = 1
	next, err := p.renderer.Compose(ctx, nga.Scene{WindowID: id, FrameID: 1, Geometry: g, Layers: layers}, nil)
	if err != nil {
		_ = p.ids.Unmap(id)
		return 0, err
	}
	p.windows[id] = next
	return id, nil
}

// Commit publishes a replacement atomically. Geometry revisions are assigned
// here, not trusted from a caller. Unknown damage means a full image; on any
// geometry change a full image is mandatory. A failed allocation, cancellation
// or invalid scene leaves the previous committed image intact.
func (p *Pipeline) Commit(ctx context.Context, id uint64, g common.Geometry, layers []nga.Layer, damage []common.Rect) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nga.ErrClosed
	}
	old := p.windows[id]
	if old == nil {
		return common.ErrIdentity
	}
	m, err := old.Metadata()
	if err != nil {
		return err
	}
	if m.FrameID == ^uint64(0) {
		return common.ErrIdentity
	}
	g.Revision = m.Geometry.Revision
	if g != m.Geometry {
		if g.Revision == ^uint64(0) {
			return common.ErrIdentity
		}
		g.Revision++
		damage = nil
	}
	next, err := p.renderer.Compose(ctx, nga.Scene{WindowID: id, FrameID: m.FrameID + 1, Geometry: g, Layers: layers}, damage)
	if err != nil {
		return err
	}
	p.windows[id] = next
	return old.Release()
}

// Frame returns an independently releasable lease. A held transport reference
// remains valid even when the window is updated or unmapped.
func (p *Pipeline) Frame(id uint64) (*common.Lease, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, nga.ErrClosed
	}
	l := p.windows[id]
	if l == nil {
		return nil, common.ErrIdentity
	}
	return l.Acquire()
}
func (p *Pipeline) Unmap(id uint64) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nga.ErrClosed
	}
	l := p.windows[id]
	if l == nil {
		return common.ErrIdentity
	}
	if err := p.ids.Unmap(id); err != nil {
		return err
	}
	delete(p.windows, id)
	return l.Release()
}
func (p *Pipeline) Used() uint64 { return p.budget.Used() }
func (p *Pipeline) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	p.closed = true
	for id, l := range p.windows {
		_ = l.Release()
		_ = p.ids.Unmap(id)
		delete(p.windows, id)
	}
	return p.renderer.Close()
}
