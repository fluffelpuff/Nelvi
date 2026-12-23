package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const cgroupRoot = "/sys/fs/cgroup"

type Created struct {
	ID           string `json:"id"`
	Status       string `json:"status"`
	PID          int    `json:"pid"`
	Bundle       string `json:"bundle"`
	NetworkProof string `json:"-"`
}

func checkDelegation(root string) error {
	for _, name := range []string{"cgroup.controllers", "cgroup.subtree_control"} {
		raw, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			return err
		}
		present := map[string]bool{}
		for _, v := range strings.Fields(string(raw)) {
			present[v] = true
		}
		for _, v := range []string{"cpu", "memory", "pids", "io"} {
			if !present[v] {
				return fmt.Errorf("P3_CONTROLLER_NOT_DELEGATED: %s", v)
			}
		}
	}
	return nil
}

// create is the only construction entry for production sessions, bound to the
// existing session ledger by BootstrapManager. No engine selection/fallback.
func (l *sessionLedger) create(ctx context.Context, r Request, reserved []Mapping, ownBundle func(string) error) (Created, error) {
	if ownBundle == nil {
		return Created{}, errors.New("P5_SESSION_INTENT_REQUIRED")
	}
	if err := r.validate(); err != nil {
		return Created{}, err
	}
	if err := checkMapping(r.Mapping, reserved); err != nil {
		return Created{}, err
	}
	if err := workerResourcesAbsent(r); err != nil {
		return Created{}, err
	}
	if l.processes[r.Session] != nil {
		return Created{}, errors.New("NATIVE_DIRECT_PROCESS_EXISTS")
	}
	dir, err := prepareOverlay(r, ownBundle)
	if err != nil {
		return Created{}, err
	}
	device, err := backingDevice(dir)
	if err != nil {
		return Created{}, err
	}
	output, err := rawDiagnosticPipe(managedRoot, r.Session)
	if err != nil {
		return Created{}, err
	}
	defer output.Close()
	p, err := prepareDirectProcess(ctx, r, device, filepath.Join(dir, "rootfs"), nil, output)
	if err != nil {
		return Created{}, err
	}
	if l.processes == nil {
		l.processes = map[string]*directProcess{}
	}
	l.processes[r.Session] = p
	return p.state(ctx, dir)
}
func verifyCreatedIdentity(r Request, state Created) error {
	for _, ns := range []string{"pid", "mnt", "user", "net", "ipc", "uts", "cgroup"} {
		guest, e := os.Readlink(filepath.Join("/proc", strconv.Itoa(state.PID), "ns", ns))
		if e != nil {
			return e
		}
		manager, e := os.Readlink(filepath.Join("/proc/self/ns", ns))
		if e != nil {
			return e
		}
		if guest == manager {
			return fmt.Errorf("P3_NAMESPACE_SHARED: %s", ns)
		}
	}
	for _, n := range []string{"uid_map", "gid_map"} {
		b, e := os.ReadFile(filepath.Join("/proc", strconv.Itoa(state.PID), n))
		if e != nil {
			return e
		}
		if strings.Join(strings.Fields(string(b)), " ") != fmt.Sprintf("0 %d %d", r.Mapping.Base, mappingSize) {
			return errors.New("P3_IDENTITY_MAPPING_MISMATCH")
		}
	}
	member, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(state.PID), "cgroup"))
	if err != nil || strings.TrimSpace(string(member)) != "0::/nelvi-native-apps/"+r.Session {
		return errors.New("P3_CGROUP_MEMBERSHIP_MISMATCH")
	}
	return nil
}

func verifyCreated(ctx context.Context, r Request, state Created, device string) error {
	if err := verifyNestedSeccomp(state.PID); err != nil {
		return err
	}
	if err := verifyCreatedIdentity(r, state); err != nil {
		return err
	}
	if err := verifyDisconnectedNetwork(ctx, state.PID); err != nil {
		return err
	}
	return verifyLimits(cgroupRoot, r, device)
}

// The OCI filter must be stacked on top of the inherited Docker manager
// filter. Mode 2 alone would also be true if the direct bootstrap omitted the guest filter.
// This readback is not a hash of the kernel BPF program; its exact rule source
// is the manager-owned OCI config, never an application-supplied profile.
func nestedSeccompCount(raw string) (int, error) {
	values := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok || (key != "Seccomp" && key != "Seccomp_filters" && key != "NoNewPrivs") {
			continue
		}
		if _, present := values[key]; present {
			return 0, errors.New("P3_SECCOMP_EVIDENCE_AMBIGUOUS")
		}
		values[key] = strings.TrimSpace(value)
	}
	n, err := strconv.Atoi(values["Seccomp_filters"])
	if err != nil || n <= 0 || values["Seccomp"] != "2" || values["NoNewPrivs"] != "1" {
		return 0, errors.New("P3_SECCOMP_EVIDENCE_INVALID")
	}
	return n, nil
}
func verifyNestedSeccomp(pid int) error {
	manager, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return err
	}
	parent, err := nestedSeccompCount(string(manager))
	if err != nil {
		return err
	}
	child, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "status"))
	if err != nil {
		return err
	}
	count, err := nestedSeccompCount(string(child))
	if err != nil || count <= parent {
		return errors.New("P3_NESTED_SECCOMP_FILTER_MISSING")
	}
	return nil
}
