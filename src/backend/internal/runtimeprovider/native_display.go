package runtimeprovider

import (
	"encoding/json"
	"fmt"
	"math"
)

// NativeDisplaySize describes the framebuffer, not Workspace window chrome.
type NativeDisplaySize struct{ Width, Height int }

func (s NativeDisplaySize) Validate() error {
	if s.Width < 320 || s.Width > 3840 || s.Height < 240 || s.Height > 2160 {
		return fmt.Errorf("native display dimensions out of bounds")
	}
	return nil
}

// ParseNativeDisplaySize validates the existing runtime.sessions.resize payload.
func ParseNativeDisplaySize(payload map[string]any) (NativeDisplaySize, error) {
	dimension := func(v any) (int, bool) {
		switch n := v.(type) {
		case float64:
			if math.IsNaN(n) || math.IsInf(n, 0) || n != math.Trunc(n) || n < 0 || n > 3840 {
				return 0, false
			}
			return int(n), true
		case json.Number:
			i, err := n.Int64()
			if err != nil || i < 0 || i > 3840 {
				return 0, false
			}
			return int(i), true
		case int:
			return n, n >= 0 && n <= 3840
		default:
			return 0, false
		}
	}
	w, wok := dimension(payload["width"])
	h, hok := dimension(payload["height"])
	s := NativeDisplaySize{Width: w, Height: h}
	if !wok || !hok {
		return NativeDisplaySize{}, fmt.Errorf("native display width and height must be integers")
	}
	if err := s.Validate(); err != nil {
		return NativeDisplaySize{}, err
	}
	return s, nil
}
