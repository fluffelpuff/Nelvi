package runtimeprovider

import (
	"math"
	"testing"
)

func TestNativeDisplaySize(t *testing.T) {
	for _, tc := range []struct {
		w, h  any
		valid bool
	}{
		{800.0, 500.0, true}, {1280, 720, true}, {3840, 2160, true}, {320, 240, true},
		{0, 720, false}, {319, 240, false}, {3841, 2160, false}, {1920, 2161, false},
		{800.5, 500, false}, {"800", 500, false}, {math.Inf(1), 500, false}, {math.NaN(), 500, false}, {nil, 500, false},
	} {
		_, err := ParseNativeDisplaySize(map[string]any{"width": tc.w, "height": tc.h})
		if (err == nil) != tc.valid {
			t.Errorf("%v x %v: %v", tc.w, tc.h, err)
		}
	}
}
