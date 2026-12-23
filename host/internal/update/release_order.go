package update

import (
	"errors"
	"nelvi.host/internal/hostpath"
	"strings"
	"time"
)

// IsNewerRelease orders installed releases by product series and revision,
// then by UTC build day and daily counter. The build month may differ from
// the product series. Comparing the final component as one integer misorders
// e.g. 26112021 vs 2611211.
func IsNewerRelease(candidate, current string) (bool, error) {
	if !releaseRe.MatchString(candidate) || !releaseRe.MatchString(current) {
		return false, errors.New("INVALID_RELEASE_ORDER")
	}
	a, b := strings.Split(hostpath.ProductVersion(candidate), "."), strings.Split(hostpath.ProductVersion(current), ".")
	for _, part := range [][]string{a, b} {
		if _, err := time.Parse("060102", part[3][:6]); err != nil {
			return false, errors.New("INVALID_RELEASE_DAY")
		}
	}
	for i := 0; i < 4; i++ {
		av, bv := a[i], b[i]
		if i == 3 {
			av, bv = av[:6], bv[:6]
		}
		if i != 1 {
			av = strings.TrimLeft(av, "0")
			bv = strings.TrimLeft(bv, "0")
		}
		if len(av) != len(bv) {
			return len(av) > len(bv), nil
		}
		if av != bv {
			return av > bv, nil
		}
		if i == 3 {
			ac, bc := strings.TrimLeft(a[i][6:], "0"), strings.TrimLeft(b[i][6:], "0")
			if len(ac) != len(bc) {
				return len(ac) > len(bc), nil
			}
			return ac > bc, nil
		}
	}
	return false, nil
}

// CanApplyRelease permits switching immutable build variants without changing
// the product version, but never permits downgrading the product.
func CanApplyRelease(candidate, current string) (bool, error) {
	newer, err := IsNewerRelease(candidate, current)
	if err != nil || newer {
		return newer, err
	}
	return candidate != current && hostpath.ProductVersion(candidate) == hostpath.ProductVersion(current), nil
}
