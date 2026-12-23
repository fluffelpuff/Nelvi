package nga

import (
	"context"
	"errors"
	"sync"

	"nelvi.host/internal/services/native-runtime/common"
)

// ErrHardwareLost is reserved for a recoverable renderer/context failure,
// not invalid input, a policy revocation, or a resource-budget violation.
var ErrHardwareLost = errors.New("native graphics: hardware renderer lost")
var ErrHardwareCapacity = errors.New("native graphics: hardware staging capacity unavailable")

// Fallback owns the existing canonical software renderer and, when one has
// actually been admitted by a trusted manager, its preferred renderer. A
// recoverable renderer failure never replaces window identity or frame leases.
// This type does not grant, open or revoke GPU devices.
type Fallback struct {
	mu        sync.Mutex
	software  *Software
	preferred Renderer
	reason    string
	closed    bool
	lost      bool
}

func NewFallback(b *common.Budget, preferred Renderer) (*Fallback, error) {
	software, e := NewSoftware(b)
	if e != nil {
		return nil, e
	}
	f := &Fallback{software: software, reason: "no-hardware-grant"}
	if preferred != nil {
		if preferred.Backend().Name != "hardware" {
			_ = preferred.Close()
			_ = software.Close()
			return nil, ErrScene
		}
		f.preferred = preferred
		f.reason = ""
	}
	return f, nil
}
func (f *Fallback) Backend() BackendObservation {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return BackendObservation{Name: "unavailable", Reason: "closed"}
	}
	if f.lost && f.preferred != nil {
		return BackendObservation{Name: "unavailable", Reason: "hardware-cleanup-pending"}
	}
	if f.preferred != nil {
		return f.preferred.Backend()
	}
	return BackendObservation{Name: "software", Reason: f.reason}
}
func (f *Fallback) Compose(ctx context.Context, s Scene, d []common.Rect) (*common.Lease, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil, ErrClosed
	}
	if f.preferred != nil {
		if !f.lost {
			s.RendererGeneration = 1
			image, e := f.preferred.Compose(ctx, s, d)
			if e == nil {
				return image, nil
			}
			if image != nil {
				_ = image.Release()
			}
			if !errors.Is(e, ErrHardwareLost) && !errors.Is(e, ErrHardwareCapacity) {
				return nil, e
			}
			f.lost = true
			f.reason = "hardware-context-lost"
			if errors.Is(e, ErrHardwareCapacity) {
				f.reason = "hardware-staging-capacity"
			}
		}
		if e := f.preferred.Close(); e != nil {
			return nil, e
		}
		f.preferred = nil
		d = nil
	}
	s.RendererGeneration = 0
	return f.software.Compose(ctx, s, d)
}
func (f *Fallback) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil
	}
	f.closed = true
	var e error
	if f.preferred != nil {
		e = f.preferred.Close()
		f.preferred = nil
	}
	return errors.Join(e, f.software.Close())
}
