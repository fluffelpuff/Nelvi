package update

import "testing"

func TestReleaseOrderingUsesCalendarDateThenDailyCounter(t *testing.T) {
	tests := []struct {
		candidate, current string
		newer              bool
	}{
		{"26.11.0.2611211", "26.11.0.26112021", true},
		{"26.11.0.26112021", "26.11.0.2611211", false},
		{"26.11.0.26112021", "26.11.0.26112019", true},
		{"26.11.0.26112019", "26.11.0.26112021", false},
		{"26.11.0.26112021", "26.11.0.26112021", false},
		{"26.11.1.2611191", "26.11.0.26112021", true},
		{"26.12.2.2701153", "26.12.2.2612318", true},
		{"26.12.2.2701153", "27.01.0.2701101", false},
		{"27.01.0.2701101", "26.12.2.2701153", true},
	}
	for _, tt := range tests {
		value, err := IsNewerRelease(tt.candidate, tt.current)
		if err != nil || value != tt.newer {
			t.Errorf("%s > %s: %t err %v", tt.candidate, tt.current, value, err)
		}
	}
	if _, err := IsNewerRelease("26.11.0.2611323", "26.11.0.26112021"); err == nil {
		t.Fatal("invalid date accepted")
	}
}
