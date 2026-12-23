package nga

import (
	"context"
	"errors"
	"testing"

	"nelvi.host/internal/services/native-runtime/common"
)

// Fault injection only; never evidence of a hardware compositor.
type faultRenderer struct {
	calls, closes       int
	failure, errorClose error
}

func (f *faultRenderer) Backend() BackendObservation { return BackendObservation{Name: "hardware"} }
func (f *faultRenderer) Compose(context.Context, Scene, []common.Rect) (*common.Lease, error) {
	f.calls++
	return nil, f.failure
}
func (f *faultRenderer) Close() error { f.closes++; return f.errorClose }
func TestRendererLossUsesCanonicalSoftwareWithoutGrant(t *testing.T) {
	b := common.NewBudget(common.GraphicsBudget)
	fake := &faultRenderer{failure: ErrHardwareLost}
	r, e := NewFallback(b, fake)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	// Invalid scene still fails using the actual software backend after loss.
	if _, e = r.Compose(context.Background(), Scene{}, nil); e == nil {
		t.Fatal("invalid scene accepted")
	}
	if got := r.Backend(); got.Name != "software" || got.Reason != "hardware-context-lost" || fake.calls != 1 || fake.closes != 1 {
		t.Fatal(got, fake)
	}
	_, _ = r.Compose(context.Background(), Scene{}, nil)
	if fake.calls != 1 {
		t.Fatal("reentered failed renderer")
	}
	other := &faultRenderer{failure: ErrScene}
	q, e := NewFallback(b, other)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	if _, e = q.Compose(context.Background(), Scene{}, nil); !errors.Is(e, ErrScene) || other.closes != 0 {
		t.Fatal("invalid scene incorrectly triggers fallback")
	}
	bad := &faultRenderer{failure: ErrHardwareLost, errorClose: errors.New("cleanup failed")}
	p, e := NewFallback(b, bad)
	if e != nil {
		t.Fatal(e)
	}
	defer p.Close()
	for i := 0; i < 2; i++ {
		if _, e = p.Compose(context.Background(), Scene{}, nil); e == nil {
			t.Fatal("cleanup failure ignored")
		}
	}
	if bad.calls != 1 || p.Backend().Name != "unavailable" {
		t.Fatal("failed hardware reentered")
	}
}
