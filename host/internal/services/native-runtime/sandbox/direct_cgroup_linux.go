package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// directCgroup establishes limits before any child is allowed to execute.
// A handle to the exact kernel directory is passed to clone3 by Go's
// SysProcAttr.UseCgroupFD. It is not a second quota or allocation system.
type directCgroup struct {
	dir      string
	identity fileIdentity
	fd       *os.File
}

func directLimitSettings(l Limits, device string) (map[string]string, error) {
	if !l.valid() || !deviceID.MatchString(device) {
		return nil, errors.New("NATIVE_DIRECT_LIMITS_INVALID")
	}
	return map[string]string{
		"memory.max": limitValue(l.Memory), "memory.swap.max": swapLimitValue(l),
		"cpu.max": cpuLimitValue(l), "pids.max": limitValue(l.Tasks),
		"io.max": fmt.Sprintf("%s rbps=%s wbps=%s", device, limitValue(l.ReadBPS), limitValue(l.WriteBPS)),
	}, nil
}

func prepareDirectCgroup(r Request, device string) (_ *directCgroup, result error) {
	if !sessionID.MatchString(r.Session) {
		return nil, errors.New("NATIVE_DIRECT_SESSION_INVALID")
	}
	settings, err := directLimitSettings(r.Limits, device)
	if err != nil {
		return nil, err
	}
	if err = checkDelegation(filepath.Join(cgroupRoot, appsGroup)); err != nil {
		return nil, err
	}
	if err = admitDirectResources(r.Limits); err != nil {
		return nil, err
	}
	dir := sessionCgroup(r.Session)
	if err = os.Mkdir(dir, 0700); err != nil {
		return nil, err
	}
	// Never adopt a pre-existing group or remove a populated group on failure.
	g := &directCgroup{dir: dir}
	g.identity, err = kernelDirectory(dir)
	if err != nil {
		// Without an identity proof the directory must not be adopted or
		// removed. Explicitly retain the failed allocation for recovery.
		return nil, errors.Join(err, errors.New("NATIVE_DIRECT_CGROUP_RECOVERY_REQUIRED"))
	}
	defer func() {
		if result != nil {
			result = errors.Join(result, g.removeEmpty())
		}
	}()
	for _, name := range []string{"memory.max", "memory.swap.max", "cpu.max", "pids.max", "io.max"} {
		if name == "io.max" && r.Limits.ReadBPS == 0 && r.Limits.WriteBPS == 0 {
			continue
		}
		if err = os.WriteFile(filepath.Join(dir, name), []byte(settings[name]), 0); err != nil {
			return nil, fmt.Errorf("NATIVE_DIRECT_LIMIT_WRITE: %s: %w", name, err)
		}
	}
	if err = verifyLimits(cgroupRoot, r, device); err != nil {
		return nil, err
	}
	g.fd, err = os.Open(dir)
	if err != nil {
		return nil, err
	}
	if err = g.verify(); err != nil {
		return nil, err
	}
	if err = g.attachDevicePolicy(); err != nil {
		return nil, err
	}
	return g, nil
}

func (g *directCgroup) verify() error {
	if g == nil || !g.identity.present() {
		return errors.New("NATIVE_DIRECT_CGROUP_IDENTITY")
	}
	actual, err := kernelDirectory(g.dir)
	if err != nil || actual != g.identity {
		return errors.New("NATIVE_DIRECT_CGROUP_IDENTITY")
	}
	if g.fd != nil {
		a, e := g.fd.Stat()
		b, f := os.Stat(g.dir)
		if e != nil || f != nil || !os.SameFile(a, b) {
			return errors.New("NATIVE_DIRECT_CGROUP_FD_IDENTITY")
		}
	}
	return nil
}

func (g *directCgroup) removeEmpty() error {
	if err := g.verify(); err != nil {
		if g != nil && g.fd != nil {
			_ = g.fd.Close()
			g.fd = nil
		}
		return err
	}
	if g.fd != nil {
		_ = g.fd.Close()
		g.fd = nil
	}
	if err := emptyAPKWorkerCgroup(g.dir); err != nil {
		return err
	}
	return os.Remove(g.dir)
}

func (g *directCgroup) verifyMember(pid int) error {
	if pid <= 0 {
		return errors.New("NATIVE_DIRECT_PID_INVALID")
	}
	if err := g.verify(); err != nil {
		return err
	}
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
	if err != nil || strings.TrimSpace(string(raw)) != "0::/"+appsGroup+"/"+filepath.Base(g.dir) {
		return errors.New("NATIVE_DIRECT_CGROUP_MEMBERSHIP")
	}
	return nil
}
