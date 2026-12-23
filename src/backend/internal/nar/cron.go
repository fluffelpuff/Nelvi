package nar

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ValidateCron validates Nelvi's NAR v1 five-field UTC cron syntax.
// Supported forms per field: *, */n, n, n-m and comma-separated combinations.
func ValidateCron(expr string) error {
	_, err := parseCron(expr)
	return err
}

// CronMatches reports whether a UTC timestamp matches a NAR v1 cron expression.
func CronMatches(expr string, at time.Time) (bool, error) {
	fields, err := parseCron(expr)
	if err != nil {
		return false, err
	}
	at = at.UTC()
	values := []int{at.Minute(), at.Hour(), at.Day(), int(at.Month()), int(at.Weekday())}
	for i, field := range fields {
		if !field[values[i]] {
			return false, nil
		}
	}
	return true, nil
}

// NextCronMatch returns the next minute boundary strictly after the supplied
// timestamp that matches a NAR v1 cron expression. The expression is parsed
// once so scheduler deadline calculation does not repeatedly reparse cron
// syntax while searching for the next occurrence.
func NextCronMatch(expr string, after time.Time) (time.Time, error) {
	fields, err := parseCron(expr)
	if err != nil {
		return time.Time{}, err
	}
	candidate := after.UTC().Truncate(time.Minute).Add(time.Minute)
	// Five years safely spans leap-day schedules while keeping malformed or
	// impossible calendar combinations bounded.
	const maxMinutes = 5 * 366 * 24 * 60
	for i := 0; i < maxMinutes; i++ {
		values := []int{candidate.Minute(), candidate.Hour(), candidate.Day(), int(candidate.Month()), int(candidate.Weekday())}
		matched := true
		for fieldIndex, field := range fields {
			if !field[values[fieldIndex]] {
				matched = false
				break
			}
		}
		if matched {
			return candidate, nil
		}
		candidate = candidate.Add(time.Minute)
	}
	return time.Time{}, fmt.Errorf("cron has no matching minute within five years")
}

func parseCron(expr string) ([]map[int]bool, error) {
	parts := strings.Fields(strings.TrimSpace(expr))
	if len(parts) != 5 {
		return nil, fmt.Errorf("cron requires exactly 5 UTC fields")
	}
	bounds := [][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 6}}
	out := make([]map[int]bool, 5)
	for i, part := range parts {
		values, err := parseCronField(part, bounds[i][0], bounds[i][1])
		if err != nil {
			return nil, fmt.Errorf("cron field %d: %w", i+1, err)
		}
		out[i] = values
	}
	return out, nil
}

func parseCronField(raw string, minValue, maxValue int) (map[int]bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("field is empty")
	}
	out := map[int]bool{}
	for _, term := range strings.Split(raw, ",") {
		term = strings.TrimSpace(term)
		if term == "" {
			return nil, fmt.Errorf("empty list item")
		}
		step := 1
		base := term
		if slash := strings.IndexByte(term, '/'); slash >= 0 {
			base = term[:slash]
			stepRaw := term[slash+1:]
			parsed, err := strconv.Atoi(stepRaw)
			if err != nil || parsed <= 0 {
				return nil, fmt.Errorf("invalid step %q", stepRaw)
			}
			step = parsed
		}
		start, end := minValue, maxValue
		switch {
		case base == "*":
		case strings.Contains(base, "-"):
			pair := strings.Split(base, "-")
			if len(pair) != 2 {
				return nil, fmt.Errorf("invalid range %q", base)
			}
			a, errA := strconv.Atoi(pair[0])
			b, errB := strconv.Atoi(pair[1])
			if errA != nil || errB != nil || a > b {
				return nil, fmt.Errorf("invalid range %q", base)
			}
			start, end = a, b
		default:
			n, err := strconv.Atoi(base)
			if err != nil {
				return nil, fmt.Errorf("invalid value %q", base)
			}
			start, end = n, n
		}
		if start < minValue || end > maxValue {
			return nil, fmt.Errorf("value outside %d..%d", minValue, maxValue)
		}
		for v := start; v <= end; v += step {
			out[v] = true
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("field matches no values")
	}
	return out, nil
}
