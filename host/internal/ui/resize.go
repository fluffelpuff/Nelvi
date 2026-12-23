package ui

import (
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"

	"nelvi.host/internal/instances"
)

// terminalPainter owns writes to the terminal. A SIGWINCH redraw uses a
// snapshot of the last screen so a running install/update can be resized
// without concurrently reading its mutable UI state.
type terminalPainter struct {
	mu       sync.Mutex
	last     model
	hasFrame bool
	resize   chan os.Signal
	stop     chan struct{}
	done     chan struct{}
}

func newTerminalPainter() *terminalPainter {
	p := &terminalPainter{
		resize: make(chan os.Signal, 1),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}
	signal.Notify(p.resize, syscall.SIGWINCH)
	go func() {
		defer close(p.done)
		for {
			select {
			case <-p.resize:
				p.repaintLast()
			case <-p.stop:
				return
			}
		}
	}()
	return p
}

func (p *terminalPainter) close() {
	signal.Stop(p.resize)
	close(p.stop)
	<-p.done
}

func snapshotModel(m *model) model {
	copy := *m
	// The repaint cache must never retain setup credentials.
	copy.pending.AdminPassword = ""
	copy.installAdminPassword = ""
	if m.page == installAdminPasswordPage || m.page == installAdminConfirmPage {
		copy.installInput = strings.Repeat("•", utf8.RuneCountInString(m.installInput))
	}
	copy.instances = append([]instances.Instance(nil), m.instances...)
	copy.progress = append([]string(nil), m.progress...)
	if m.updateView.byInstance != nil {
		copy.updateView.byInstance = make(map[string][updateStepCount]updateStepStatus, len(m.updateView.byInstance))
		for id, steps := range m.updateView.byInstance {
			copy.updateView.byInstance[id] = steps
		}
	}
	if m.selectedMany != nil {
		copy.selectedMany = make(map[string]bool, len(m.selectedMany))
		for id, selected := range m.selectedMany {
			copy.selectedMany[id] = selected
		}
	}
	return copy
}

func (p *terminalPainter) draw(m *model) {
	snapshot := snapshotModel(m)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.last = snapshot
	p.hasFrame = true
	fmt.Fprint(os.Stdout, snapshot.render())
}

func (p *terminalPainter) repaintLast() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.hasFrame {
		fmt.Fprint(os.Stdout, p.last.render())
	}
}

func (m *model) redraw() {
	if m.drawFrame != nil {
		m.drawFrame(m)
		return
	}
	fmt.Print(m.render())
}
