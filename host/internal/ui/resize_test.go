package ui

import (
	"strings"
	"testing"
)

func TestResizeRedrawUsesNewDimensions(t *testing.T) {
	m := model{page: progressPage, scope: "batch"}
	m.beginUpdateProgress([]string{"example"}, "26.11.0.26112213")
	m.updateProgressEvent(updateStepStartPrefix + "example|built-and-verified")
	compact := m.renderAt(60, 20)
	large := m.renderAt(126, 42)
	if compact == large {
		t.Fatal("layout did not change with terminal size")
	}
	if !strings.Contains(compact, "\x1b[19;2H") || !strings.Contains(large, "\x1b[41;2H") {
		t.Fatal("footer did not follow terminal height")
	}
	if !strings.Contains(compact, "Container stoppen") || !strings.Contains(large, "Container stoppen") || !strings.Contains(compact, "Fortschritt") {
		t.Fatal("fixed progress or bar lost on redraw")
	}
	// A small but usable terminal must not cause geometry-related panics.
	_ = m.renderAt(34, 12)
}

func TestResizeSnapshotDoesNotRetainAdminPassword(t *testing.T) {
	m := model{page: installAdminPasswordPage, installInput: "TopSecret-1234", installAdminPassword: "TopSecret-1234"}
	m.pending.AdminPassword = "TopSecret-1234"
	cache := snapshotModel(&m)
	if strings.Contains(cache.renderAt(80, 25), "TopSecret-1234") || cache.installInput == m.installInput || cache.installAdminPassword != "" || cache.pending.AdminPassword != "" {
		t.Fatal("resize cache retained admin password")
	}
	if len([]rune(cache.installInput)) != len([]rune(m.installInput)) {
		t.Fatal("hidden password field changed its displayed length")
	}
}
