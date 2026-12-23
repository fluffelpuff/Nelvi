package common

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"sync"
)

var ErrIdentity = errors.New("native graphics: invalid or exhausted identity")

// WindowIDs belongs to a single runtime generation. Retired IDs are never
// reused. The count limit applies to mapped windows, not application tasks.
type WindowIDs struct {
	mu   sync.Mutex
	last uint64
	live map[uint64]struct{}
}

func (w *WindowIDs) Map() (uint64, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.live) >= MaxWindows || w.last == ^uint64(0) {
		return 0, ErrIdentity
	}
	if w.live == nil {
		w.live = make(map[uint64]struct{})
	}
	w.last++
	w.live[w.last] = struct{}{}
	return w.last, nil
}
func (w *WindowIDs) Unmap(id uint64) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.live[id]; !ok {
		return ErrIdentity
	}
	delete(w.live, id)
	return nil
}
func (w *WindowIDs) Contains(id uint64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.live[id]
	return ok
}

// Epochs belongs to one runtime generation. Fresh random nonzero values
// cannot repeat within that generation. History is bounded and fails closed.
const MaxEpochsPerGeneration = 65536

type Epochs struct {
	mu   sync.Mutex
	used map[uint64]struct{}
}

func (e *Epochs) Next() (uint64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.used) >= MaxEpochsPerGeneration {
		return 0, ErrIdentity
	}
	if e.used == nil {
		e.used = make(map[uint64]struct{})
	}
	for i := 0; i < 16; i++ {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			return 0, err
		}
		v := binary.LittleEndian.Uint64(b[:])
		if v == 0 {
			continue
		}
		if _, ok := e.used[v]; ok {
			continue
		}
		e.used[v] = struct{}{}
		return v, nil
	}
	return 0, ErrIdentity
}
