package sandbox

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Diagnostics extend the existing session journal. Raw output is never part of
// the provider response or ordinary manager logs.
type SessionDiagnostic struct {
	ID, Stage, Component, Code string
	ObservedAt                 time.Time
}

func diagnosticFor(id, stage string, cause error) *SessionDiagnostic {
	d := &SessionDiagnostic{ID: id, Stage: stage, Component: "runtime", Code: "NATIVE_RUNTIME_EVIDENCE_UNAVAILABLE", ObservedAt: time.Now().UTC()}
	if cause == nil {
		d.Component = "process"
		d.Code = "NATIVE_START_PROCESS_EXITED"
		return d
	}
	if errors.Is(cause, context.DeadlineExceeded) || errors.Is(cause, context.Canceled) {
		d.Code = "NATIVE_RUNTIME_TIMEOUT"
		return d
	}
	// Only fixed classifications, never the underlying error text.
	text := cause.Error()
	switch {
	case strings.Contains(text, "REVISION_UNVERIFIED"):
		d.Component = "revision"
		d.Code = "NATIVE_START_PREPARATION_FAILED"
	case strings.Contains(text, "OVERLAY") || strings.Contains(text, "MOUNT") || strings.Contains(text, "NATIVE_DIRECT_ROOT_TARGET"):
		d.Component = "storage"
		d.Code = "NATIVE_RUNTIME_STORAGE_FAILED"
	case strings.Contains(text, "NAMESPACE") || strings.Contains(text, "MAPPING"):
		d.Component = "isolation"
		d.Code = "NATIVE_RUNTIME_ISOLATION_FAILED"
	case strings.Contains(text, "CGROUP") || strings.Contains(text, "LIMIT") || strings.Contains(text, "RESOURCE"):
		d.Component = "resources"
		d.Code = "NATIVE_RUNTIME_RESOURCE_FAILED"
	case strings.Contains(text, "GRAPHICS") || strings.Contains(text, "RFB"):
		d.Component = "graphics"
		d.Code = "NATIVE_DISPLAY_INITIALIZATION_FAILED"
	case strings.Contains(text, "RUNC"):
		d.Component = "oci"
		d.Code = "NATIVE_START_PREPARATION_FAILED"
	}
	return d
}
func (d *SessionDiagnostic) valid(id string) bool {
	if d == nil {
		return true
	}
	if d.ID != id || d.ObservedAt.IsZero() {
		return false
	}
	switch d.Stage {
	case "constructing", "starting", "graphics-ready", "suspended", "suspending", "resuming", "stopping", "recovery-required":
	default:
		return false
	}
	switch d.Component {
	case "runtime", "process", "revision", "storage", "isolation", "resources", "graphics", "oci":
	default:
		return false
	}
	switch d.Code {
	case "NATIVE_RUNTIME_EVIDENCE_UNAVAILABLE", "NATIVE_START_PROCESS_EXITED", "NATIVE_RUNTIME_TIMEOUT", "NATIVE_START_PREPARATION_FAILED", "NATIVE_RUNTIME_STORAGE_FAILED", "NATIVE_RUNTIME_ISOLATION_FAILED", "NATIVE_RUNTIME_RESOURCE_FAILED", "NATIVE_DISPLAY_INITIALIZATION_FAILED":
		return true
	}
	return false
}

// The stream is drained even after its cap, avoiding pipe backpressure from a
// noisy guest. The sink is a separate root-owned file, outside all guest mounts.
const rawDiagnosticLimit = 64 * 1024
const rawDiagnosticFiles = 1024

// Installation logs share the same private directory, cap and validation as session logs.
var apkRawDiagnosticID = regexp.MustCompile(`^session-[a-f0-9]{24}-apk-(resolve|verify|initdb|solve|install|publish)-[a-f0-9]{16}-(create|cleanup)$`)

func validRawDiagnosticID(id string) bool {
	return sessionID.MatchString(id) || apkRawDiagnosticID.MatchString(id)
}

func checkRawDiagnostic(path string) error {
	st, e := os.Lstat(path)
	if e != nil {
		return e
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || sys.Uid != 0 || sys.Gid != 0 || sys.Nlink != 1 || st.Size() > rawDiagnosticLimit {
		return errors.New("P10_RAW_DIAGNOSTIC_UNSAFE")
	}
	return nil
}
func openRawDiagnostic(root, id string) (*os.File, error) {
	if !validRawDiagnosticID(id) {
		return nil, errors.New("P10_DIAGNOSTIC_ID_INVALID")
	}
	parent := filepath.Join(root, "sessions")
	if _, e := ownedDirectory(parent); e != nil {
		return nil, e
	}
	dir := filepath.Join(parent, ".diagnostics")
	if e := os.Mkdir(dir, 0700); e != nil && !os.IsExist(e) {
		return nil, e
	}
	if _, e := ownedDirectory(dir); e != nil {
		return nil, e
	}
	if root == managedRoot {
		if e := noAPKRevisionMounts(root, dir); e != nil {
			return nil, e
		}
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		return nil, e
	}
	if len(entries) >= rawDiagnosticFiles {
		return nil, errors.New("P10_RAW_DIAGNOSTIC_CAPACITY")
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".log") || !validRawDiagnosticID(strings.TrimSuffix(name, ".log")) {
			return nil, errors.New("P10_RAW_DIAGNOSTIC_UNSAFE")
		}
		if e = checkRawDiagnostic(filepath.Join(dir, name)); e != nil {
			return nil, e
		}
	}
	f, e := os.OpenFile(filepath.Join(dir, id+".log"), os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0600)
	if e != nil {
		return nil, e
	}
	if e = syncAPKDir(dir); e != nil {
		f.Close()
		return nil, e
	}
	return f, nil
}
func drainRawDiagnostic(dst io.Writer, src io.Reader) error {
	buf := make([]byte, 4096)
	left := rawDiagnosticLimit
	var result error
	for {
		n, e := src.Read(buf)
		if n > 0 && left > 0 && result == nil {
			count := n
			if count > left {
				count = left
			}
			written, we := dst.Write(buf[:count])
			left -= written
			if we != nil {
				result = we
			} else if written != count {
				result = io.ErrShortWrite
			}
		}
		if e == io.EOF {
			return result
		}
		if e != nil {
			return errors.Join(result, e)
		}
	}
}
func rawDiagnosticPipe(root, id string) (*os.File, error) {
	f, e := openRawDiagnostic(root, id)
	if e != nil {
		return nil, e
	}
	rd, wr, e := os.Pipe()
	if e != nil {
		f.Close()
		return nil, e
	}
	go func() { defer rd.Close(); defer f.Close(); _ = drainRawDiagnostic(f, rd); _ = f.Sync() }()
	return wr, nil
}

// Local retention only: never remove an unknown or active session log. The
// DEV policy is seven days after the last write, with an absolute 64 MiB cap.
func (l *sessionLedger) pruneRawDiagnostics(now time.Time) error {
	dir := filepath.Join(l.root, "sessions", ".diagnostics")
	if _, e := os.Lstat(dir); os.IsNotExist(e) {
		return nil
	} else if e != nil {
		return e
	}
	if _, e := ownedDirectory(dir); e != nil {
		return e
	}
	if l.root == managedRoot {
		if e := noAPKRevisionMounts(l.root, dir); e != nil {
			return e
		}
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		return e
	}
	for _, entry := range entries {
		name := entry.Name()
		id := strings.TrimSuffix(name, ".log")
		if !strings.HasSuffix(name, ".log") || !validRawDiagnosticID(id) {
			return errors.New("P10_RAW_DIAGNOSTIC_UNSAFE")
		}
		path := filepath.Join(dir, name)
		if e = checkRawDiagnostic(path); e != nil {
			return e
		}
		if apkRawDiagnosticID.MatchString(id) {
			// Install workers are serialized by the manager lock. Preserve evidence
			// for any worker whose resources cannot be proved absent.
			if l.root == managedRoot && workerResourcesAbsent(Request{Session: id[:32]}) != nil {
				continue
			}
		} else if r, ok := l.records[id]; !ok || !r.terminal() {
			continue
		}
		st, e := os.Lstat(path)
		if e != nil {
			return e
		}
		if now.Sub(st.ModTime()) >= 7*24*time.Hour {
			if e = os.Remove(path); e != nil {
				return e
			}
		}
	}
	return syncAPKDir(dir)
}

// Read actual kernel counters, not reservations or a synthesized percentage.
type ResourceSample struct {
	ObservedAt                                                            time.Time
	CPUUsageDeltaUsec, IntervalUsec, MemoryBytes, MemoryLimitBytes, Tasks uint64
}

func readUnsignedCounter(path string) (uint64, error) {
	f, e := os.Open(path)
	if e != nil {
		return 0, e
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, 129))
	if e != nil || len(raw) > 128 {
		return 0, errors.New("P10_COUNTER_INVALID")
	}
	return strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64)
}
func readCPUUsage(path string) (uint64, error) {
	f, e := os.Open(path)
	if e != nil {
		return 0, e
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, 8193))
	if e != nil || len(raw) > 8192 {
		return 0, errors.New("P10_COUNTER_INVALID")
	}
	var found bool
	var value uint64
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "usage_usec" {
			if found {
				return 0, errors.New("P10_COUNTER_DUPLICATE")
			}
			value, e = strconv.ParseUint(fields[1], 10, 64)
			if e != nil {
				return 0, e
			}
			found = true
		}
	}
	if !found {
		return 0, errors.New("P10_COUNTER_MISSING")
	}
	return value, nil
}
func (m *Manager) ProviderMetrics(ctx context.Context, id string) (ProviderObservation, error) {
	obs, e := m.ProviderObserve(ctx, id)
	if e != nil || !obs.Found || !obs.Status.GraphicsReady {
		return obs, e
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.lifecycle
	r, ok := l.records[id]
	if !ok || l.blocked || r.Provider == nil || *r.Provider != obs.Identity || !r.Status.GraphicsReady {
		return ProviderObservation{}, errors.New("P10_SESSION_CHANGED")
	}
	cg := sessionCgroup(id)
	if e = r.checkCgroup(); e != nil {
		return obs, e
	}
	start := time.Now()
	first, e := readCPUUsage(filepath.Join(cg, "cpu.stat"))
	if e != nil {
		return obs, nil
	}
	timer := time.NewTimer(100 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return obs, ctx.Err()
	case <-timer.C:
	}
	if e = r.checkCgroup(); e != nil {
		return obs, e
	}
	second, e := readCPUUsage(filepath.Join(cg, "cpu.stat"))
	end := time.Now()
	if e != nil || second < first {
		return obs, nil
	}
	mem, e := readUnsignedCounter(filepath.Join(cg, "memory.current"))
	if e != nil {
		return obs, nil
	}
	rawLimit, e := os.ReadFile(filepath.Join(cg, "memory.max"))
	if e != nil || strings.TrimSpace(string(rawLimit)) != limitValue(r.Limits.Memory) {
		return obs, nil
	}
	limit := uint64(r.Limits.Memory)
	tasks, e := readUnsignedCounter(filepath.Join(cg, "pids.current"))
	if e != nil {
		return obs, nil
	}
	if actual, e := l.ownedState(ctx, r); e != nil || actual.Status != "running" {
		return obs, nil
	}
	interval := end.Sub(start).Microseconds()
	if interval <= 0 {
		return obs, nil
	}
	if e = r.readResourceEvidence(); e != nil {
		return obs, nil
	}
	obs.Status.Resources = r.Status.Resources
	obs.Sample = &ResourceSample{ObservedAt: end.UTC(), CPUUsageDeltaUsec: second - first, IntervalUsec: uint64(interval), MemoryBytes: mem, MemoryLimitBytes: limit, Tasks: tasks}
	return obs, nil
}

// Read only the retained log for the already authorized terminal ledger row.
// A missing (including expired) log is distinct from an empty captured log.
func readRawDiagnostic(root, id string) ([]byte, error) {
	if !sessionID.MatchString(id) {
		return nil, errors.New("P10_DIAGNOSTIC_ID_INVALID")
	}
	parent := filepath.Join(root, "sessions")
	if _, e := ownedDirectory(parent); e != nil {
		return nil, e
	}
	dir := filepath.Join(parent, ".diagnostics")
	if _, e := ownedDirectory(dir); e != nil {
		if os.IsNotExist(e) {
			return nil, nil
		}
		return nil, e
	}
	if root == managedRoot {
		if e := noAPKRevisionMounts(root, dir); e != nil {
			return nil, e
		}
	}
	path := filepath.Join(dir, id+".log")
	if e := checkRawDiagnostic(path); e != nil {
		if os.IsNotExist(e) {
			return nil, nil
		}
		return nil, e
	}
	before, e := os.Lstat(path)
	if e != nil {
		return nil, e
	}
	f, e := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return nil, e
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !os.SameFile(before, st) || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || sys.Uid != 0 || sys.Gid != 0 || sys.Nlink != 1 || st.Size() > rawDiagnosticLimit {
		return nil, errors.New("P10_RAW_DIAGNOSTIC_UNSAFE")
	}
	raw, e := io.ReadAll(io.LimitReader(f, rawDiagnosticLimit+1))
	if e != nil {
		return nil, e
	}
	if len(raw) > rawDiagnosticLimit {
		return nil, errors.New("P10_RAW_DIAGNOSTIC_BOUND")
	}
	return raw, nil
}
