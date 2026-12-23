package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const managerMemoryBudget uint64 = 512 << 20
const hostMemoryReserve uint64 = 256 << 20

// Root is a delegation node. The manager gets a separate finite leaf budget,
// including kernel-charged page cache, and cannot consume guest allocations.
func configureManagerBudget(dir string, read readFileFn, write writeFileFn) error {
	for _, setting := range [][2]string{{"memory.max", fmt.Sprint(managerMemoryBudget)}, {"memory.swap.max", "0"}, {"cpu.max", "100000 100000"}, {"pids.max", "128"}} {
		path := filepath.Join(dir, setting[0])
		if err := write(path, []byte(setting[1]), 0); err != nil {
			return fmt.Errorf("P3_MANAGER_RESOURCE_POLICY: %w", err)
		}
		got, err := read(path)
		if err != nil || strings.Join(strings.Fields(string(got)), " ") != setting[1] {
			return errors.New("P3_MANAGER_RESOURCE_POLICY")
		}
	}
	return nil
}

func finiteMemory(raw []byte) (uint64, error) {
	n, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil || n == 0 {
		return 0, errors.New("P3_RESOURCE_EVIDENCE_INVALID")
	}
	return n, nil
}

func memoryAvailability(raw []byte) (total, available uint64, err error) {
	seen := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || (f[0] != "MemTotal:" && f[0] != "MemAvailable:") {
			continue
		}
		if seen[f[0]] || len(f) != 3 || f[2] != "kB" {
			return 0, 0, errors.New("P3_RESOURCE_EVIDENCE_INVALID")
		}
		seen[f[0]] = true
		n, e := strconv.ParseUint(f[1], 10, 64)
		if e != nil || n > ^uint64(0)/1024 {
			return 0, 0, errors.New("P3_RESOURCE_EVIDENCE_INVALID")
		}
		if f[0] == "MemTotal:" {
			total = n * 1024
		} else {
			available = n * 1024
		}
	}
	if len(seen) != 2 || total == 0 || available > total {
		return 0, 0, errors.New("P3_RESOURCE_EVIDENCE_INVALID")
	}
	return total, available, nil
}

// App and APK worker launches share the existing manager allocation mutex.
// Read actual finite allocations, not a second reservation store.
// Host MemAvailable is a conservative admission estimate, not a reservation
// against unrelated VM workloads or ancestors hidden by the cgroup namespace.
func admitDirectResources(l Limits) error {
	return admitResourcesWith(cgroupRoot, l, os.ReadFile, os.ReadDir)
}
func admitResourcesWith(root string, l Limits, read readFileFn, list readDirFn) error {
	if !l.valid() {
		return errors.New("P3_RESOURCE_EVIDENCE_INVALID")
	}
	if l.Memory == 0 {
		return nil
	}
	remaining, err := remainingMemory(root, read, list)
	if err != nil {
		return err
	}
	if uint64(l.Memory) > remaining {
		return errors.New("P3_RESOURCE_MEMORY_ADMISSION")
	}
	return nil
}

func remainingMemory(root string, read readFileFn, list readDirFn) (uint64, error) {
	raw, err := read("/proc/meminfo")
	if err != nil {
		return 0, errors.New("P3_RESOURCE_EVIDENCE_INVALID")
	}
	total, available, err := memoryAvailability(raw)
	if err != nil {
		return 0, err
	}
	// Conservatively reserve full ceilings against both total and currently
	// available memory; never treat reclaimable cache as committed capacity.
	remaining := min(total, available)
	reserve := func(n uint64) bool {
		if n > remaining {
			return false
		}
		remaining -= n
		return true
	}
	manager, err := read(filepath.Join(root, managerGroup, "memory.max"))
	if err != nil {
		return 0, errors.New("P3_RESOURCE_EVIDENCE_INVALID")
	}
	budget, err := finiteMemory(manager)
	if err != nil || budget != managerMemoryBudget {
		return 0, errors.New("P3_RESOURCE_EVIDENCE_INVALID")
	}
	if !reserve(hostMemoryReserve) || !reserve(budget) {
		return 0, errors.New("P3_RESOURCE_MEMORY_ADMISSION")
	}
	children, err := list(filepath.Join(root, appsGroup))
	if err != nil {
		return 0, errors.New("P3_RESOURCE_EVIDENCE_INVALID")
	}
	for _, child := range children {
		if !child.IsDir() {
			continue
		}
		if !sessionID.MatchString(child.Name()) {
			return 0, errors.New("P3_RESOURCE_EVIDENCE_INVALID")
		}
		path := filepath.Join(root, appsGroup, child.Name())
		nested, e := list(path)
		if e != nil {
			return 0, errors.New("P3_RESOURCE_EVIDENCE_INVALID")
		}
		for _, item := range nested {
			if item.IsDir() {
				return 0, errors.New("P3_RESOURCE_EVIDENCE_INVALID")
			}
		}
		b, e := read(filepath.Join(path, "memory.max"))
		if e != nil {
			return 0, errors.New("P3_RESOURCE_EVIDENCE_INVALID")
		}
		if strings.TrimSpace(string(b)) == "max" {
			continue
		}
		n, e := finiteMemory(b)
		if e != nil {
			return 0, e
		}
		if !reserve(n) {
			return 0, errors.New("P3_RESOURCE_MEMORY_ADMISSION")
		}
	}
	return remaining, nil
}
