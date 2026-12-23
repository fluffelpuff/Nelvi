//go:build linux && cgo && nelvi_xkb

package nwc

import (
	"bytes"
	"testing"
)

// Requires the actual libxkbcommon headers, library and immutable layout data.
// This test is intentionally excluded from static manager builds.
func TestRealXKBLayoutsAndModifiers(t *testing.T) {
	var previous []byte
	for _, layout := range []string{"us", "de"} {
		k, e := openXKB(layout)
		if e != nil {
			t.Fatalf("%s: %v", layout, e)
		}
		func() {
			defer k.close()
			text := k.keymap()
			if len(text) < 100 || text[len(text)-1] != 0 || !bytes.Contains(text, []byte("xkb_keymap")) {
				t.Fatal("not a serialized XKB keymap")
			}
			if bytes.Equal(previous, text) {
				t.Fatal("layout did not change")
			}
			previous = append([]byte(nil), text...)
			if !k.valid(42) || !k.valid(30) || k.valid(^uint32(0)) {
				t.Fatal("evdev validation")
			}
			before := k.modifiers()
			k.update(42, true)
			shift := k.modifiers()
			if shift[0] == before[0] {
				t.Fatal("shift modifier not depressed")
			}
			k.update(42, false)
			if k.modifiers() != before {
				t.Fatal("shift not released")
			}
			if layout == "de" {
				if !k.valid(100) {
					t.Fatal("AltGr missing")
				}
				k.update(100, true)
				alt := k.modifiers()
				if alt[0] == before[0] || alt[0] == shift[0] {
					t.Fatal("AltGr state not distinct")
				}
				k.update(100, false)
				if k.modifiers() != before {
					t.Fatal("AltGr not released")
				}
			}
		}()
	}
	if k, e := openXKB("../../etc/passwd"); e == nil {
		if k != nil {
			k.close()
		}
		t.Fatal("untrusted layout accepted")
	}
}
