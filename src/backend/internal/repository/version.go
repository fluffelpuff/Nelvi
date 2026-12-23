package repository

import (
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Version comparison follows SemVer 2.0.0: pre-releases are older than a
// release, numeric pre-release identifiers are ordered numerically and build
// metadata does not affect precedence. Non-SemVer versions are not silently
// treated as upgrades.
var semverPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?$`)
var datedBuildPattern = regexp.MustCompile(`^(\d{2})\.(0[1-9]|1[0-2])\.(0|[1-9][0-9]{0,2})\.(\d{6})([1-9][0-9]*)$`)
var numericIdentifier = regexp.MustCompile(`^[0-9]+$`)

type parsedVersion struct {
	core       [3]*big.Int
	prerelease []string
	dated      bool
	date       int
	sequence   int
	revision   int
}

func parseVersion(raw string) (parsedVersion, error) {
	parts := semverPattern.FindStringSubmatch(raw)
	if parts == nil {
		build := datedBuildPattern.FindStringSubmatch(raw)
		if build != nil {
			parsedDate, err := time.Parse("20060102", "20"+build[4])
			seq, _ := strconv.Atoi(build[5])
			revision, _ := strconv.Atoi(build[3])
			if err == nil && parsedDate.Format("060102") == build[4] && parsedDate.Format("06") == build[1] && parsedDate.Format("01") == build[2] && seq >= 1 {
				day, _ := strconv.Atoi("20"+build[4])
				return parsedVersion{dated: true, date: day, sequence: seq, revision: revision}, nil
			}
		}

		return parsedVersion{}, fmt.Errorf("invalid semantic version %q", raw)
	}
	var v parsedVersion
	for i := 0; i < 3; i++ {
		v.core[i], _ = new(big.Int).SetString(parts[i+1], 10)
	}
	if parts[4] != "" {
		v.prerelease = strings.Split(parts[4], ".")
		for _, p := range v.prerelease {
			if numericIdentifier.MatchString(p) && len(p) > 1 && p[0] == '0' {
				return parsedVersion{}, errors.New("numeric pre-release identifiers must not have leading zeros")
			}
		}
	}
	return v, nil
}

func CompareVersions(a, b string) (int, error) {
	first, err := parseVersion(a)
	if err != nil {
		return 0, err
	}
	second, err := parseVersion(b)
	if err != nil {
		return 0, err
	}
	if first.dated != second.dated {
		if first.dated {
			return 1, nil
		}
		return -1, nil
	}
	if first.dated {
		if first.date != second.date {
			if first.date > second.date {
				return 1, nil
			}
			return -1, nil
		}
		if first.sequence != second.sequence {
			if first.sequence > second.sequence {
				return 1, nil
			}
			return -1, nil
		}
		if first.revision != second.revision {
			if first.revision > second.revision {
				return 1, nil
			}
			return -1, nil
		}
		return 0, nil
	}
	for i := 0; i < 3; i++ {
		if cmp := first.core[i].Cmp(second.core[i]); cmp != 0 {
			return cmp, nil
		}
	}
	if len(first.prerelease) == 0 && len(second.prerelease) > 0 {
		return 1, nil
	}
	if len(first.prerelease) > 0 && len(second.prerelease) == 0 {
		return -1, nil
	}
	for i := 0; i < len(first.prerelease) && i < len(second.prerelease); i++ {
		x, y := first.prerelease[i], second.prerelease[i]
		xn, yn := numericIdentifier.MatchString(x), numericIdentifier.MatchString(y)
		switch {
		case xn && yn:
			xi, _ := new(big.Int).SetString(x, 10)
			yi, _ := new(big.Int).SetString(y, 10)
			if cmp := xi.Cmp(yi); cmp != 0 {
				return cmp, nil
			}
		case xn && !yn:
			return -1, nil
		case !xn && yn:
			return 1, nil
		default:
			if x < y {
				return -1, nil
			}
			if x > y {
				return 1, nil
			}
		}
	}
	switch {
	case len(first.prerelease) < len(second.prerelease):
		return -1, nil
	case len(first.prerelease) > len(second.prerelease):
		return 1, nil
	default:
		return 0, nil
	}
}
