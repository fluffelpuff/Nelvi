//go:build linux

package sandbox

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// Kernel evidence is written to the existing protected cleanup record before
// deleting the cgroup. Never infer OOM from SIGKILL or stderr alone. The parent
// and worker counters are distinct, since a parent OOM may kill a worker too.
var apkWorkerMemoryCounters = []string{"memory.events", "memory.events.local", "memory.current", "memory.peak", "memory.max", "memory.swap.current", "memory.swap.max", "memory.stat", "pids.events", "pids.current", "pids.max", "cpu.stat", "io.stat"}

func readAPKResourceFile(dir, name string) (string, error) {
	f, e := os.Open(filepath.Join(dir, name))
	if e != nil {
		return "", e
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, 8193))
	if e != nil || len(raw) > 8192 {
		return "", errors.New("P4_WORKER_RESOURCE_EVIDENCE_UNAVAILABLE")
	}
	return string(raw), nil
}
func apkEventCounter(raw, name string) (uint64, error) {
	var value uint64
	found := false
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || f[0] != name {
			continue
		}
		if found || len(f) != 2 {
			return 0, errors.New("P4_WORKER_RESOURCE_EVIDENCE_UNAVAILABLE")
		}
		n, e := strconv.ParseUint(f[1], 10, 64)
		if e != nil {
			return 0, e
		}
		value = n
		found = true
	}
	if !found {
		return 0, errors.New("P4_WORKER_RESOURCE_EVIDENCE_UNAVAILABLE")
	}
	return value, nil
}
func apkWorkerOOM(before, after string) (bool, error) {
	a, e := apkEventCounter(before, "oom_kill")
	if e != nil {
		return false, e
	}
	b, e := apkEventCounter(after, "oom_kill")
	if e != nil || b < a {
		return false, errors.New("P4_WORKER_RESOURCE_EVIDENCE_UNAVAILABLE")
	}
	return b > a, nil
}
func apkWorkerExitEvidence(status syscall.WaitStatus, known bool) string {
	if !known {
		return "exit=unavailable"
	}
	if status.Signaled() {
		return fmt.Sprintf("exit=signal signal=%d (%s)", status.Signal(), status.Signal())
	}
	if status.Exited() {
		return fmt.Sprintf("exit=code code=%d", status.ExitStatus())
	}
	return "exit=unavailable"
}
func recordAPKWorkerResources(d *apkWorkerDiagnostic, proc *directProcess, baseline, parentBaseline string, timedOut, managerStopped bool) error {
	if proc == nil || proc.group == nil || proc.group.verify() != nil {
		return errors.New("P4_WORKER_RESOURCE_EVIDENCE_UNAVAILABLE")
	}
	known := false
	var status syscall.WaitStatus
	select {
	case <-proc.done:
		known = proc.exitErr == nil
		status = proc.exit
	default:
	}
	// Only this bounded, manager-authored record includes raw kernel counters.
	// It is distinct from APK stderr and cannot be spoofed by an install script.
	fmt.Fprintf(d, "[nelvi: worker exit and cgroup evidence before cleanup]\n%s timeout=%t manager_stop_requested=%t\n", apkWorkerExitEvidence(status, known), timedOut, managerStopped)
	fmt.Fprintf(d, "worker memory.events before:\n%s\nparent memory.events before:\n%s\n", baseline, parentBaseline)
	var after string
	var result error
	for _, source := range []struct{ name, dir string }{{"worker", proc.group.dir}, {"parent", cgroupRoot}} {
		for _, name := range apkWorkerMemoryCounters {
			raw, e := readAPKResourceFile(source.dir, name)
			if e != nil {
				fmt.Fprintf(d, "%s %s unavailable\n", source.name, name)
				if name == "memory.events" {
					result = errors.Join(result, errors.New("P4_WORKER_RESOURCE_EVIDENCE_UNAVAILABLE"))
				}
				continue
			}
			fmt.Fprintf(d, "%s %s:\n%s\n", source.name, name, raw)
			if source.name == "worker" && name == "memory.events" {
				after = raw
			}
		}
	}
	killed, e := apkWorkerOOM(baseline, after)
	if e != nil {
		return errors.Join(result, errors.New("P4_WORKER_RESOURCE_EVIDENCE_UNAVAILABLE"))
	}
	if killed {
		return errors.Join(errors.New("P4_WORKER_OOM_KILL"), result)
	}
	return result
}
