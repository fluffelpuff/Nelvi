package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// VerifyLimits reads actual kernel settings rather than trusting OCI JSON.
// It is local to the manager; the cgroup path is derived from the session ID.
func verifyLimits(root string, r Request, device string) error {
	if err := r.validate(); err != nil {
		return err
	}
	if !deviceID.MatchString(device) {
		return errors.New("P3_INVALID_BACKING_DEVICE")
	}
	dir := filepath.Join(root, "nelvi-native-apps", r.Session)
	for file, want := range map[string]string{"memory.max": limitValue(r.Limits.Memory), "memory.swap.max": swapLimitValue(r.Limits), "pids.max": limitValue(r.Limits.Tasks), "cpu.max": cpuLimitValue(r.Limits)} {
		b, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil || strings.Join(strings.Fields(string(b)), " ") != want {
			return fmt.Errorf("P3_CGROUP_MISMATCH: %s", file)
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, "io.max"))
	if err != nil {
		return err
	}
	if r.Limits.ReadBPS == 0 && r.Limits.WriteBPS == 0 {
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) == 0 {
				continue
			}
			for _, entry := range f[1:] {
				_, v, ok := strings.Cut(entry, "=")
				if !ok || v != "max" {
					return errors.New("P3_IO_LIMIT_MISMATCH")
				}
			}
		}
		return nil
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || f[0] != device {
			continue
		}
		m := map[string]string{}
		for _, p := range f[1:] {
			k, v, ok := strings.Cut(p, "=")
			if ok {
				m[k] = v
			}
		}
		if m["rbps"] == limitValue(r.Limits.ReadBPS) && m["wbps"] == limitValue(r.Limits.WriteBPS) {
			return nil
		}
	}
	return errors.New("P3_IO_LIMIT_MISMATCH")
}
func limitValue(v int64) string {
	if v == 0 {
		return "max"
	}
	return fmt.Sprint(v)
}

func cpuLimitValue(l Limits) string {
	period := l.CPUPeriod
	if period == 0 {
		period = 100000
	}
	return fmt.Sprintf("%s %d", limitValue(l.CPUQuota), period)
}

func swapLimitValue(l Limits) string {
	if l.Memory == 0 {
		return "max"
	}
	return "0"
}
