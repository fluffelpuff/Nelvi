package nwc

import (
	"context"
	"errors"
	"sync"

	"nelvi.host/internal/services/native-runtime/common"
	"nelvi.host/internal/services/native-runtime/nga"
)

var ErrSurface = errors.New("native graphics: invalid toplevel state")

const maxOutstandingConfigures = 64

// Toplevel owns the root-surface pending/current state and publishes actual
// composed images through Pipeline. This state machine is transport neutral;
// the future generated xdg/wl dispatch must provide serials, protocol events,
// child-surface composition and viewport/region semantics before advertising
// those globals. It deliberately does not pretend to be a full xdg server.
type Toplevel struct {
	mu                                   sync.Mutex
	pipeline                             *Pipeline
	surfaceID                            uint64
	windowID, sourceFrame                uint64
	closed, initialRequested, configured bool
	configures                           []uint32
	committedGeometry                    common.Geometry
	committedLayer                       nga.Layer
	pendingSet                           bool
	pending                              *SHMAttachment
	source                               *common.Lease
	pendingScale                         int32
	pendingTransform                     nga.Transform
	pendingViewport                      viewportState
	outputScale                          uint32
}

type CommitResult struct {
	WindowID                                   uint64
	NeedsConfigure, Mapped, Unmapped, Composed bool
	ReleaseBuffer                              uint32 // nonzero only after copy from a live wl_buffer object
}

func NewToplevel(p *Pipeline, surfaceID uint32) (*Toplevel, error) {
	if p == nil || surfaceID == 0 {
		return nil, ErrSurface
	}
	return &Toplevel{pipeline: p, surfaceID: uint64(surfaceID), pendingScale: 1, outputScale: common.ScaleUnit}, nil
}

// Attach records pending state only. Passing nil explicitly detaches on
// commit; replacing a pending reference releases it without mapping a window.
func (s *Toplevel) Attach(b *PoolBuffer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrSurface
	}
	var next *SHMAttachment
	if b != nil {
		var err error
		next, err = b.Attach()
		if err != nil {
			return err
		}
	}
	s.pending.Release()
	s.pending = next
	s.pendingSet = true
	return nil
}
func (s *Toplevel) attachReference(next *SHMAttachment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrSurface
	}
	s.pending.Release()
	s.pending = next
	s.pendingSet = true
	return nil
}

func (s *Toplevel) SetBufferScale(scale int32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || scale <= 0 {
		return ErrSurface
	}
	s.pendingScale = scale
	return nil
}

// SetTransform records the transform already applied by the Wayland client
// (wl_surface.set_buffer_transform), not the transform to apply to its pixels.
func (s *Toplevel) SetTransform(t nga.Transform) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || t > nga.Flipped270 {
		return ErrSurface
	}
	s.pendingTransform = t
	return nil
}

// bufferToSurfaceTransform converts the Wayland buffer declaration into the
// forward transform expected by NGA. Reflections, including rotated
// reflections, are self-inverse; only the two quarter rotations swap.
// Use this conversion at the surface-to-scene boundary, not in NGA itself.
func bufferToSurfaceTransform(t nga.Transform) nga.Transform {
	switch t {
	case nga.Rotate90:
		return nga.Rotate270
	case nga.Rotate270:
		return nga.Rotate90
	default:
		return t
	}
}
func (s *Toplevel) SetOutputScale(scale uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || scale < common.ScaleUnit || scale > common.MaxScale {
		return ErrSurface
	}
	s.outputScale = scale
	return nil
}

// Configure records only a serial that the trusted shell dispatcher issues.
// Acknowledgement consumes that serial and all earlier outstanding serials.
func (s *Toplevel) Configure(serial uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.initialRequested || serial == 0 || len(s.configures) >= maxOutstandingConfigures {
		return ErrSurface
	}
	for _, v := range s.configures {
		if v == serial {
			return ErrSurface
		}
	}
	s.configures = append(s.configures, serial)
	return nil
}
func (s *Toplevel) AckConfigure(serial uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrSurface
	}
	for i, v := range s.configures {
		if v == serial {
			s.configures = append(s.configures[:0], s.configures[i+1:]...)
			s.configured = true
			return nil
		}
	}
	return ErrSurface
}

type sceneBuilder func(common.Geometry, nga.Layer) (common.Geometry, []nga.Layer, error)

func (s *Toplevel) Commit(ctx context.Context) (CommitResult, error) { return s.commitScene(ctx, nil) }
func (s *Toplevel) commitScene(ctx context.Context, build sceneBuilder) (CommitResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || ctx == nil {
		return CommitResult{}, ErrSurface
	}
	if e := ctx.Err(); e != nil {
		return CommitResult{}, e
	}
	if s.pendingSet && s.pending == nil {
		// An explicit null attach unmaps only if this surface was mapped. Initial
		// empty commits (including a null buffer) initiate the configure handshake.
		if s.windowID != 0 {
			id := s.windowID
			if err := s.pipeline.Unmap(id); err != nil {
				return CommitResult{}, err
			}
			s.windowID = 0
			_ = s.source.Release()
			s.source = nil
			s.committedLayer = nga.Layer{}
			s.configured = false
			s.initialRequested = false
			s.configures = nil
			s.pendingSet = false
			return CommitResult{WindowID: id, Unmapped: true}, nil
		}
		s.pendingSet = false
	}
	if s.pending == nil && s.source == nil {
		need := !s.initialRequested
		s.initialRequested = true
		return CommitResult{NeedsConfigure: need}, nil
	}
	if !s.configured {
		return CommitResult{}, ErrSurface
	}
	source := s.source
	var imported *common.Lease
	var release uint32
	if s.pending != nil {
		if s.sourceFrame == ^uint64(0) {
			return CommitResult{}, ErrSurface
		}
		var err error
		imported, release, err = s.pending.Import(s.pipeline, s.surfaceID, s.sourceFrame+1)
		if err != nil {
			return CommitResult{}, err
		}
		source = imported
		defer func() {
			if imported != nil {
				_ = imported.Release()
			}
		}()
	}
	layer, err := surfaceLayer(source, s.pendingScale, s.pendingTransform, s.pendingViewport)
	if err != nil {
		return CommitResult{}, err
	}
	g := common.Geometry{RootWidth: layer.Destination.Width, RootHeight: layer.Destination.Height, Canvas: layer.Destination, Scale: s.outputScale, Revision: 1}
	rootGeometry := g
	layers := []nga.Layer{layer}
	if build != nil {
		g, layers, err = build(g, layer)
		if err != nil {
			return CommitResult{}, err
		}
	}
	mapped := s.windowID == 0
	if mapped {
		id, e := s.pipeline.Map(ctx, g, layers)
		if e != nil {
			return CommitResult{}, e
		}
		s.windowID = id
	} else if err = s.pipeline.Commit(ctx, s.windowID, g, layers, nil); err != nil {
		return CommitResult{}, err
	}
	if imported != nil {
		if s.source != nil {
			_ = s.source.Release()
		}
		s.source = imported
		imported = nil
		s.sourceFrame++
		s.pending.Release()
		s.pending = nil
	}
	s.committedGeometry, s.committedLayer = rootGeometry, layer
	s.pendingSet = false
	return CommitResult{WindowID: s.windowID, Mapped: mapped, Composed: true, ReleaseBuffer: release}, nil
}
func (s *Toplevel) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	s.pending.Release()
	s.pending = nil
	if s.source != nil {
		_ = s.source.Release()
		s.source = nil
	}
	if s.windowID != 0 {
		err := s.pipeline.Unmap(s.windowID)
		s.windowID = 0
		return err
	}
	return nil
}

// Recompose only committed root state; never consumes a pending root attach or
// configure when an independent child commits.
func (s *Toplevel) recompose(ctx context.Context, build sceneBuilder) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.windowID == 0 || s.source == nil || build == nil {
		return ErrSurface
	}
	g, layers, e := build(s.committedGeometry, s.committedLayer)
	if e != nil {
		return e
	}
	return s.pipeline.Commit(ctx, s.windowID, g, layers, nil)
}

func (s *Toplevel) discardBudgetedCommit() uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.pending.discard()
	s.pending = nil
	s.pendingSet = false
	return id
}
