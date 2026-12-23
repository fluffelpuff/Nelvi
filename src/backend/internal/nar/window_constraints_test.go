package nar

import (
	"strings"
	"testing"
)

func TestWindowConstraintsNARRoundTrip(t *testing.T) {
	yes, no := true, false
	app := sampleApp()
	app.App.Windows[0].Fixed = &yes
	app.App.Windows[0].AllowMaximize = &no
	app.App.Windows[0].ResizeWidth = &no
	app.App.Windows[0].ResizeHeight = &yes
	app.App.Windows[0].Controls = "close-only"
	raw, err := Encode(app)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	window := decoded.App.Windows[0]
	if window.Fixed == nil || !*window.Fixed || window.AllowMaximize == nil || *window.AllowMaximize || window.ResizeWidth == nil || *window.ResizeWidth || window.ResizeHeight == nil || !*window.ResizeHeight || window.Controls != "close-only" {
		t.Fatalf("window policy lost: %#v", window)
	}
	again, err := Encode(decoded)
	if err != nil || string(again) != string(raw) {
		t.Fatalf("canonical window policy encoding failed: %v", err)
	}
}

func TestWindowConstraintsRejectNonBoolean(t *testing.T) {
	yes := true
	app := sampleApp()
	app.App.Windows[0].Fixed = &yes
	raw, err := Encode(app)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"fixed", "allowMaximize", "resizeWidth", "resizeHeight"} {
		// A deliberately malformed map is checked at the protocol decode boundary.
		_, err := windowFromMap(map[string]any{"id": "main", "title": "Notes", "ui": "ui.main", key: "false"})
		if err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("non-boolean %s was accepted: %v", key, err)
		}
	}
	if len(raw) == 0 {
		t.Fatal("empty artifact")
	}
}

func TestWindowControlsRejectInvalidValues(t *testing.T) {
	for _, value := range []string{"close-min", "fullscreen", "none"} {
		_, err := windowFromMap(map[string]any{"id": "main", "title": "Notes", "ui": "ui.main", "controls": value})
		if err == nil {
			t.Fatalf("invalid controls %q was accepted", value)
		}
	}
}
