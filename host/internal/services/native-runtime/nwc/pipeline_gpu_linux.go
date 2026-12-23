//go:build linux

package nwc

import (
	"nelvi.host/internal/services/native-runtime/common"
	"nelvi.host/internal/services/native-runtime/nga"
	"os"
)

// Only the registered private manager channel can configure the renderer.
// This is not a device grant. The application cannot access the channel or
// supply a path. Window identities and the shared graphics budget are kept.
func (p *Pipeline) configureHardware(file *os.File, proof common.RenderNodeIdentity, onStall func()) (nga.BackendObservation, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || len(p.windows) != 0 || p.budget.Used() != 0 || onStall == nil {
		return nga.BackendObservation{}, ErrProtocol
	}
	next, e := nga.NewDeviceFallback(p.budget, file, proof, onStall)
	if e != nil {
		return nga.BackendObservation{}, e
	}
	if e = p.renderer.Close(); e != nil {
		_ = next.Close()
		return nga.BackendObservation{}, e
	}
	p.renderer = next
	return p.renderer.Backend(), nil
}
