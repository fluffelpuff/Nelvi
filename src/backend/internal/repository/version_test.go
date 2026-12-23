package repository

import "testing"

func TestSemanticVersionPrecedence(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"1.0.0", "1.0.0-rc.10.35", 1},
		{"1.0.0-rc.10.36", "1.0.0-rc.10.35", 1},
		{"1.0.0-rc.10.9", "1.0.0-rc.10.10", -1},
		{"1.2.0", "1.10.0", -1},
		{"1.0.0-alpha.2", "1.0.0-alpha.10", -1},
		{"1.0.0-alpha", "1.0.0-alpha.1", -1},
		{"1.0.0-alpha.1", "1.0.0-alpha.beta", -1},
		{"1.0.0+build.2", "1.0.0+build.1", 0},
		{"2.0.0", "1.99.99", 1},
		{"999999999999999999999.0.0", "999999999999999999998.0.0", 1},
		{"26.10.1.2610232", "26.10.0.2610231", 1},
		{"26.10.2.2610241", "26.10.1.2610232", 1},
		{"26.10.0.2610231", "1.0.0", 1},
		{"26.11.0.261112192", "26.11.0.26111212", 1},
		{"26.11.0.2611121000", "26.11.0.261112999", 1},
	}
	for _, tc := range tests {
		got, err := CompareVersions(tc.a, tc.b)
		if err != nil || got != tc.want {
			t.Errorf("CompareVersions(%q,%q) = %d,%v; want %d", tc.a, tc.b, got, err, tc.want)
		}
		reverse, err := CompareVersions(tc.b, tc.a)
		if err != nil || reverse != -tc.want {
			t.Errorf("reversed CompareVersions(%q,%q) = %d,%v", tc.b, tc.a, reverse, err)
		}
	}
}

func TestInvalidSemanticVersionRejected(t *testing.T) {
	for _, v := range []string{"", "latest", "1.0", "v1.0.0", "01.0.0", "1.0.0-rc.01", "1.0.0-beta..2", "1.0.0-", "1.0.0+", "26.10.01.2610231", "26.10.0.2602301", "26.10.0.2610230", "26.10.0.26102301", "26.10.0.20261023001"} {
		if _, err := CompareVersions(v, "1.0.0"); err == nil {
			t.Errorf("accepted %q", v)
		}
	}
}
