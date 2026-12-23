package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

const resourceMiB = uint64(1 << 20)

// The existing allocation lock and kernel cgroup inventory are authoritative.
// Hard limits are immutable for this session; the soft reclaim threshold and
// CPU scheduling weight can change without rewriting ownership evidence.
func allocateAppResources(r Request) (Limits, error) {
	return allocateAppResourcesWith(r, cgroupRoot, runtime.NumCPU(), os.ReadFile, os.ReadDir)
}
func allocateAppResourcesWith(r Request, root string, cpus int, read readFileFn, list readDirFn) (Limits, error) {
	l := r.Limits.appLimits()
	remaining, err := remainingMemory(root, read, list)
	if err != nil {
		return Limits{}, err
	}
	floor, ceiling := 256*resourceMiB, 1024*resourceMiB
	if r.Graphical {
		floor, ceiling = 1024*resourceMiB, 3072*resourceMiB
	}
	if remaining < floor || cpus < 1 {
		return Limits{}, errors.New("P3_RESOURCE_APP_ADMISSION")
	}
	// Leave capacity for peers where possible. Round down to kernel page size.
	allocation := min(ceiling, max(floor, remaining-remaining/3)) / resourceMiB * resourceMiB
	l.Memory = int64(allocation)
	l.CPUPeriod = 100000
	// Keep a share for the manager; on small hosts permit the application to
	// use available idle CPU. Kernel scheduling apportions competing sessions.
	cores := min(4, max(1, cpus-1))
	if !r.Graphical {
		cores = min(2, cores)
	}
	l.CPUQuota = int64(cores) * l.CPUPeriod
	return l, nil
}

func resourceTargets(limit, used, available uint64, paused bool) (high uint64, weight uint64) {
	// Never tighten a threshold below current consumption plus headroom. The
	// hard ceiling is unchanged. At high occupancy, prefer the existing cap.
	high = limit
	weight = 100
	if paused {
		weight = 25
	}
	if available < 512*resourceMiB && used < limit && limit-used > 256*resourceMiB {
		high = max(limit-limit/4, used+256*resourceMiB)
	}
	return
}

// Called only for a live, already attested session under Manager.mu. A
// failed optional soft adjustment cannot terminate an application or change
// any hard limit. Kernel counters remain available for diagnosis.
func (r sessionRecord) tuneResources() error {
	if r.Limits.Memory <= 0 {
		return nil
	}
	if err := r.checkCgroup(); err != nil {
		return err
	}
	dir := sessionCgroup(r.Status.Binding.Session)
	used, err := readUnsignedCounter(filepath.Join(dir, "memory.current"))
	if err != nil {
		return err
	}
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return err
	}
	_, available, err := memoryAvailability(raw)
	if err != nil {
		return err
	}
	high, weight := resourceTargets(uint64(r.Limits.Memory), used, available, r.Status.Phase == "suspended")
	for _, setting := range [][2]string{{"memory.high", strconv.FormatUint(high, 10)}, {"cpu.weight", strconv.FormatUint(weight, 10)}} {
		path := filepath.Join(dir, setting[0])
		raw, e := os.ReadFile(path)
		if e != nil {
			return e
		}
		if strings.TrimSpace(string(raw)) == setting[1] {
			continue
		}
		f, e := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
		if e != nil {
			return e
		}
		_, e = f.WriteString(setting[1])
		closeErr := f.Close()
		if e != nil || closeErr != nil {
			return fmt.Errorf("P3_RESOURCE_SOFT_POLICY: %w", errors.Join(e, closeErr))
		}
		raw, e = os.ReadFile(path)
		if e != nil || strings.TrimSpace(string(raw)) != setting[1] {
			return errors.New("P3_RESOURCE_SOFT_POLICY_UNVERIFIED")
		}
	}
	return nil
}

func observedOOMKill(raw string) bool {
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "oom_kill" {
			n, err := strconv.ParseUint(f[1], 10, 64)
			return err == nil && n > 0
		}
	}
	return false
}
