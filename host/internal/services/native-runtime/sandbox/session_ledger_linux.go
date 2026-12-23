package sandbox

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// This is local execution evidence, not Core admission, quota or session storage.
// IDs and revision bindings are supplied by the existing canonical authority.
type SessionBinding struct{ Session, App, Revision string }

func (b SessionBinding) valid() bool {
	return sessionID.MatchString(b.Session) && appID.MatchString(b.App) && digest.MatchString(b.Revision)
}
func bindingFor(r Request) SessionBinding { return SessionBinding{r.Session, r.App, r.Revision} }

type SessionExit struct {
	Code   int
	Signal int
}
type SessionStatus struct {
	Binding               SessionBinding
	Phase                 string
	ProcessStarted        bool
	GraphicsReady         bool
	GraphicsProtocol      string `json:",omitempty"`
	Exit                  *SessionExit
	Reason                string
	CleanupComplete       bool
	RecoveredAfterRestart bool
	Resources             map[string]string
	Diagnostic            *SessionDiagnostic `json:",omitempty"`
}
type fileIdentity struct{ Device, Inode uint64 }

func ownedDirectory(path string) (fileIdentity, error) {
	if err := privateDir(path); err != nil {
		return fileIdentity{}, err
	}
	s, err := os.Lstat(path)
	if err != nil {
		return fileIdentity{}, err
	}
	st, ok := s.Sys().(*syscall.Stat_t)
	if !ok || st.Gid != 0 || s.Mode().Perm() != 0700 {
		return fileIdentity{}, errors.New("P5_DIRECTORY_NOT_MANAGER_OWNED")
	}
	return fileIdentity{uint64(st.Dev), st.Ino}, nil
}
func (i fileIdentity) present() bool { return i.Inode != 0 }

const sessionRecordVersion = 1

type sessionRecord struct {
	Version           int
	Status            SessionStatus
	Mapping           Mapping
	Graphical         bool
	PersistentProfile bool              `json:",omitempty"`
	PublicInternet    bool              `json:"publicInternet,omitempty"`
	NetworkProof      string            `json:"networkProof,omitempty"`
	Provider          *ProviderIdentity `json:",omitempty"`
	Limits            Limits
	Epoch             string
	Bundle, Cgroup    fileIdentity
	MountID, Device   string
	PID               int
	StartTime         string
	Namespaces        map[string]string
}

func (r sessionRecord) terminal() bool {
	return r.Status.CleanupComplete && (r.Status.Phase == "terminated" || r.Status.Phase == "failed")
}
func (r sessionRecord) valid() bool {
	if r.Status.GraphicsProtocol != "" && (r.Status.GraphicsProtocol != "nelvi-ngs-v1" || !r.Graphical || r.Provider == nil) {
		return false
	}
	if !r.Status.Diagnostic.valid(r.Status.Binding.Session) {
		return false
	}
	if r.NetworkProof != "" && (!r.PublicInternet || !digest.MatchString(r.NetworkProof)) {
		return false
	}
	if r.PublicInternet && (!r.Graphical || r.Provider == nil) {
		return false
	}
	if r.PersistentProfile && r.Provider == nil {
		return false
	}
	if r.Provider != nil && !r.Provider.matches(r.Status.Binding) {
		return false
	}
	if r.Version != sessionRecordVersion || !r.Status.Binding.valid() || !r.Mapping.valid() || !r.Limits.valid() || !digest.MatchString(r.Epoch) || (r.Status.GraphicsReady && (!r.Graphical || !r.Status.ProcessStarted || r.Status.Phase != "graphics-ready")) || r.PID < 0 {
		return false
	}
	if r.PID > 0 {
		start, err := strconv.ParseUint(r.StartTime, 10, 64)
		if err != nil || start == 0 || !r.Bundle.present() || !r.Cgroup.present() || len(r.Namespaces) != len(sessionNamespaces) {
			return false
		}
		for _, n := range sessionNamespaces {
			if r.Namespaces[n] == "" {
				return false
			}
		}
	} else if r.Status.ProcessStarted || r.Status.Exit != nil || r.StartTime != "" || len(r.Namespaces) != 0 || r.Cgroup.present() {
		return false
	}
	if r.Device != "" && !deviceID.MatchString(r.Device) {
		return false
	}
	if (r.Status.Phase == "starting" || r.Status.Phase == "graphics-ready" || r.Status.Phase == "suspended" || r.Status.Phase == "suspending" || r.Status.Phase == "resuming") && (r.PID <= 0 || r.Device == "" || r.MountID == "" || r.Status.Exit != nil) {
		return false
	}
	if e := r.Status.Exit; e != nil && !((e.Signal == 0 && e.Code >= 0 && e.Code <= 255) || (e.Signal > 0 && e.Signal <= 64 && e.Code == -1)) {
		return false
	}
	for name, data := range r.Status.Resources {
		if len(data) > 8192 || !validResourceCounter(name) {
			return false
		}
	}
	switch r.Status.Phase {
	case "graphics-ready":
		return r.Status.GraphicsReady && !r.Status.CleanupComplete
	case "suspended", "suspending", "resuming":
		return r.Graphical && r.Status.ProcessStarted && !r.Status.GraphicsReady && !r.Status.CleanupComplete
	case "constructing", "starting", "stopping", "recovery-required":
		return !r.Status.CleanupComplete
	case "terminated", "failed":
		return r.Status.CleanupComplete
	default:
		return false
	}
}
func (r sessionRecord) request() Request {
	b := r.Status.Binding
	return Request{Session: b.Session, App: b.App, Revision: b.Revision, Mapping: r.Mapping, Graphical: r.Graphical, GraphicsProtocol: r.Status.GraphicsProtocol, PersistentProfile: r.PersistentProfile, PublicInternet: r.PublicInternet, Provider: r.Provider, Limits: r.Limits, Args: []string{"/bin/true"}, Seccomp: sessionSeccomp(r.Graphical, r.PublicInternet)}
}
func (r sessionRecord) copyStatus() SessionStatus {
	s := r.Status
	if s.Diagnostic != nil {
		d := *s.Diagnostic
		s.Diagnostic = &d
	}
	if s.Exit != nil {
		e := *s.Exit
		s.Exit = &e
	}
	if s.Resources != nil {
		s.Resources = map[string]string{}
		for k, v := range r.Status.Resources {
			s.Resources[k] = v
		}
	}
	return s
}

type sessionLedger struct {
	root, dir, epoch string
	records          map[string]sessionRecord
	processes        map[string]*directProcess
	graphics         map[string]*graphicsStream
	audio            map[string]*graphicsStream
	gatewayRelays    map[string]*guestGatewayRelay
	blocked          bool
	readMountInfo    func() ([]byte, error)
}

const sessionRecordLimit = 128 * 1024

func procStart(raw string) (string, error) {
	end := strings.LastIndex(raw, ")")
	if end < 0 {
		return "", errors.New("P5_PROC_STAT_INVALID")
	}
	f := strings.Fields(raw[end+1:])
	if len(f) <= 19 {
		return "", errors.New("P5_PROC_STAT_INVALID")
	}
	n, e := strconv.ParseUint(f[19], 10, 64)
	if e != nil || n == 0 {
		return "", errors.New("P5_PROC_START_INVALID")
	}
	return f[19], nil
}
func processStart(pid int) (string, error) {
	b, e := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if e != nil {
		return "", e
	}
	return procStart(string(b))
}
func managerEpoch() (string, error) {
	b, e := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if e != nil || strings.TrimSpace(string(b)) == "" {
		return "", errors.New("P5_BOOT_ID_REQUIRED")
	}
	ns, e := os.Readlink("/proc/self/ns/pid")
	if e != nil {
		return "", e
	}
	t, e := processStart(os.Getpid())
	if e != nil {
		return "", e
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(string(b))+"\n"+ns+"\n"+t))), nil
}
func (l *sessionLedger) bundle(id string) string { return filepath.Join(l.root, "sessions", id) }
func (l *sessionLedger) save(r sessionRecord) (result error) {
	// An ambiguous persistence result must never authorize further allocations.
	defer func() {
		if result != nil {
			l.blocked = true
		}
	}()
	if !r.valid() {
		return errors.New("P5_INVALID_SESSION_RECORD")
	}
	if _, err := ownedDirectory(l.dir); err != nil {
		return err
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if len(raw) > sessionRecordLimit {
		return errors.New("P5_SESSION_RECORD_TOO_LARGE")
	}
	path := filepath.Join(l.dir, r.Status.Binding.Session+".json")
	if old, exists := l.records[r.Status.Binding.Session]; exists {
		if old.Status.Diagnostic != nil && (r.Status.Diagnostic == nil || *old.Status.Diagnostic != *r.Status.Diagnostic) {
			return errors.New("P10_DIAGNOSTIC_IMMUTABLE")
		}
		if old.terminal() || old.Status.Binding != r.Status.Binding || old.Epoch != r.Epoch || old.Mapping != r.Mapping || old.Graphical != r.Graphical || old.Status.GraphicsProtocol != r.Status.GraphicsProtocol || old.PersistentProfile != r.PersistentProfile || old.PublicInternet != r.PublicInternet || (old.NetworkProof != "" && old.NetworkProof != r.NetworkProof) || !sameProviderIdentity(old.Provider, r.Provider) || old.Limits != r.Limits || (old.Bundle.present() && old.Bundle != r.Bundle) || (old.Cgroup.present() && old.Cgroup != r.Cgroup) || (old.MountID != "" && old.MountID != r.MountID) || (old.Device != "" && old.Device != r.Device) || (old.PID > 0 && (old.PID != r.PID || old.StartTime != r.StartTime || !sameNamespaces(old.Namespaces, r.Namespaces))) || (old.Status.ProcessStarted && !r.Status.ProcessStarted) || (old.Status.Exit != nil && (r.Status.Exit == nil || *old.Status.Exit != *r.Status.Exit)) {
			return errors.New("P5_SESSION_BINDING_IMMUTABLE")
		}
		if err = checkRecordFile(path); err != nil {
			return err
		}
	} else if _, err = os.Lstat(path); !os.IsNotExist(err) {
		return errors.New("P5_SESSION_RECORD_EXISTS")
	}
	f, err := os.CreateTemp(l.dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err == nil {
		err = ce
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	if err = syncAPKDir(l.dir); err != nil {
		return err
	}
	l.records[r.Status.Binding.Session] = r
	return nil
}
func checkRecordFile(path string) error {
	st, e := os.Lstat(path)
	if e != nil {
		return e
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || s.Uid != 0 || s.Gid != 0 || s.Nlink != 1 || st.Size() > sessionRecordLimit {
		return errors.New("P5_UNSAFE_SESSION_RECORD")
	}
	return nil
}
func readSessionRecord(path string) (sessionRecord, error) {
	var r sessionRecord
	if e := checkRecordFile(path); e != nil {
		return r, e
	}
	f, e := os.Open(path)
	if e != nil {
		return r, e
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, sessionRecordLimit+1))
	d.DisallowUnknownFields()
	if e = d.Decode(&r); e != nil {
		return r, e
	}
	if e = d.Decode(new(any)); e != io.EOF || !r.valid() {
		return r, errors.New("P5_INVALID_SESSION_RECORD")
	}
	return r, nil
}
func (l *sessionLedger) reservations() []Mapping {
	var result []Mapping
	for _, r := range l.records {
		if !r.terminal() {
			result = append(result, r.Mapping)
		}
	}
	return result
}
func (m *Manager) sessionReservations(id string, reserved []Mapping, profile ...string) ([]Mapping, error) {
	if m.installBlocked {
		return nil, errors.New("P4_INSTALL_RECOVERY_REQUIRED")
	}
	if m.closing {
		return nil, errors.New("P5_MANAGER_CLOSING")
	}
	result := append([]Mapping(nil), reserved...)
	if m.lifecycle != nil {
		if m.lifecycle.blocked {
			return nil, errors.New("P5_SESSION_JOURNAL_BLOCKED")
		}
		if _, ok := m.lifecycle.records[id]; ok {
			return nil, errors.New("P5_SESSION_ID_ALREADY_USED")
		}
		for _, r := range m.lifecycle.records {
			if r.Status.Phase == "recovery-required" {
				return nil, errors.New("P5_RECOVERY_REQUIRED")
			}
		}
		result = append(result, m.lifecycle.reservations()...)
		profiles, err := profileInventory(m.lifecycle.root)
		if err != nil {
			return nil, err
		}
		for key, p := range profiles {
			if len(profile) == 1 && profile[0] == key {
				continue
			}
			result = append(result, p.Mapping)
		}
	}
	return result, nil
}

// Only the expected private OverlayFS mount may be unmounted. A peer,
// nested, propagated or foreign mount anywhere in the bundle blocks cleanup.
func sessionOverlayMount(raw, root string, b SessionBinding) (string, error) {
	if !b.valid() {
		return "", errors.New("P5_INVALID_BINDING")
	}
	dir := filepath.Join(root, "sessions", b.Session)
	lower := filepath.Join(root, "apps", b.App, "revisions", b.Revision, "rootfs")
	if e := checkAPKWorkspaceParent(raw, root, dir); e != nil {
		return "", e
	}
	var id string
	for _, line := range strings.Split(raw, "\n") {
		left, right, ok := strings.Cut(line, " - ")
		f, fs := strings.Fields(left), strings.Fields(right)
		if !ok || len(f) < 6 || len(fs) < 3 {
			continue
		}
		p := f[4]
		if p != dir && !strings.HasPrefix(p, dir+"/") {
			continue
		}
		if p != filepath.Join(dir, "rootfs") || id != "" || f[3] != "/" || fs[0] != "overlay" || fs[1] != "overlay" {
			return "", errors.New("P5_FOREIGN_SESSION_MOUNT")
		}
		for _, o := range f[6:] {
			if strings.HasPrefix(o, "shared:") || strings.HasPrefix(o, "master:") || strings.HasPrefix(o, "propagate_from:") {
				return "", errors.New("P5_SESSION_MOUNT_PROPAGATION")
			}
		}
		flags := "," + f[5] + ","
		for _, flag := range []string{"rw", "nosuid", "nodev"} {
			if !strings.Contains(flags, ","+flag+",") {
				return "", errors.New("P5_SESSION_MOUNT_FLAGS")
			}
		}
		opts := strings.Split(fs[2], ",")
		for _, want := range []string{"lowerdir=" + lower, "upperdir=" + filepath.Join(dir, "upper"), "workdir=" + filepath.Join(dir, "work")} {
			found := false
			for _, o := range opts {
				if o == want {
					found = true
				}
			}
			if !found {
				return "", errors.New("P5_SESSION_OVERLAY_PATHS")
			}
		}
		id = f[0]
	}
	return id, nil
}
func (l *sessionLedger) mount(r sessionRecord) (string, error) {
	var raw []byte
	var e error
	if l.readMountInfo != nil {
		raw, e = l.readMountInfo()
	} else {
		raw, e = os.ReadFile("/proc/self/mountinfo")
	}
	if e != nil {
		return "", e
	}
	return sessionOverlayMount(string(raw), l.root, r.Status.Binding)
}
func (l *sessionLedger) removeBundle(r sessionRecord, allowUnmount bool) error {
	dir := l.bundle(r.Status.Binding.Session)
	id, e := l.mount(r)
	if e != nil {
		return e
	}
	if _, e = os.Lstat(dir); os.IsNotExist(e) {
		if id != "" {
			return errors.New("P5_MOUNT_WITHOUT_BUNDLE")
		}
		return nil
	} else if e != nil {
		return e
	}
	ident, e := ownedDirectory(dir)
	if e != nil || !r.Bundle.present() || ident != r.Bundle {
		return errors.New("P5_BUNDLE_IDENTITY_MISMATCH")
	}
	if id != "" {
		if !allowUnmount || (r.MountID != "" && r.MountID != id) {
			return errors.New("P5_SESSION_MOUNT_IDENTITY")
		}
		if e = syscall.Unmount(filepath.Join(dir, "rootfs"), 0); e != nil {
			return e
		}
		if id, e = l.mount(r); e != nil || id != "" {
			return errors.New("P5_SESSION_UNMOUNT_UNVERIFIED")
		}
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		return e
	}
	for _, ent := range entries {
		switch ent.Name() {
		case "upper", "work", "rootfs":
			if !ent.IsDir() {
				return errors.New("P5_BUNDLE_UNEXPECTED_ENTRY")
			}
			if ent.Name() == "rootfs" {
				children, e := os.ReadDir(filepath.Join(dir, "rootfs"))
				if e != nil || len(children) != 0 {
					return errors.New("P5_ROOTFS_NOT_EMPTY")
				}
			}
		case "config.json":
			if !ent.Type().IsRegular() {
				return errors.New("P5_BUNDLE_UNEXPECTED_ENTRY")
			}
		case "graphics":
			// The private bundle was already identity-checked above. Only the
			// session's mapped directory (or an empty root-owned incomplete
			// allocation) can be removed, after its guest mounts are gone.
			if !r.Graphical || !ent.IsDir() {
				return errors.New("P7_GRAPHICS_BUNDLE_UNEXPECTED")
			}
			p := filepath.Join(dir, ent.Name())
			st, e := os.Lstat(p)
			if e != nil {
				return e
			}
			s, ok := st.Sys().(*syscall.Stat_t)
			if !ok || !st.IsDir() {
				return errors.New("P7_GRAPHICS_BUNDLE_IDENTITY")
			}
			uid := r.Mapping.Base + 65532
			if s.Uid != uid || s.Gid != uid {
				children, e := os.ReadDir(p)
				if e != nil || s.Uid != 0 || s.Gid != 0 || r.Status.ProcessStarted || len(children) != 0 {
					return errors.New("P7_GRAPHICS_BUNDLE_IDENTITY")
				}
			}
		default:
			return errors.New("P5_BUNDLE_UNEXPECTED_ENTRY")
		}
	}
	if e = os.RemoveAll(dir); e != nil {
		return e
	}
	if _, e = os.Lstat(dir); !os.IsNotExist(e) {
		return errors.New("P5_BUNDLE_CLEANUP_UNVERIFIED")
	}
	return syncAPKDir(filepath.Dir(dir))
}

func (l *sessionLedger) reconcileInterrupted(absent func(Request) error) error {
	bundles, e := os.ReadDir(filepath.Join(l.root, "sessions"))
	if e != nil {
		return e
	}
	for _, f := range bundles {
		if f.Name() == ".diagnostics" {
			if _, e := ownedDirectory(filepath.Join(l.root, "sessions", f.Name())); e != nil {
				return e
			}
			continue
		}
		if f.Name() == ".lifecycle" {
			continue
		}
		r, ok := l.records[f.Name()]
		if !ok || r.terminal() || !f.IsDir() {
			return errors.New("P5_UNOWNED_SESSION_BUNDLE")
		}
	}
	for _, r := range l.records {
		if e = absent(r.request()); e != nil {
			return e
		}
		if r.terminal() {
			if id, e := l.mount(r); e != nil || id != "" {
				return errors.New("P5_TERMINAL_MOUNT_PRESENT")
			}
			continue
		}
		if r.Epoch == l.epoch {
			return errors.New("P5_SESSION_EPOCH_NOT_REPLACED")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		e = l.flushProfile(ctx, r)
		cancel()
		if e != nil {
			return e
		}
		if e = l.removeBundle(r, false); e != nil {
			return e
		}
		if r.Status.Diagnostic == nil {
			r.Status.Diagnostic = diagnosticFor(r.Status.Binding.Session, r.Status.Phase, errors.New("P10_RUNTIME_INTERRUPTED"))
		}
		r.Status.Phase = "failed"
		r.Status.GraphicsReady = false
		if r.Status.Reason == "" {
			r.Status.Reason = "runtime-interrupted"
		}
		r.Status.CleanupComplete = true
		r.Status.RecoveredAfterRestart = true
		if e = l.save(r); e != nil {
			return e
		}
	}
	return nil
}

// PID 1 starts in a fresh private runtime namespace. Old process/namespace
// identifiers are never used to signal new processes. Recover only when the
// new runtime proves all transient resources absent; otherwise block readiness.
func recoverSessionLedger(root string) (*sessionLedger, error) {
	epoch, e := managerEpoch()
	if e != nil {
		return nil, e
	}
	sessions := filepath.Join(root, "sessions")
	if _, e = ownedDirectory(sessions); e != nil {
		return nil, e
	}
	dir := filepath.Join(sessions, ".lifecycle")
	if e = os.Mkdir(dir, 0700); e != nil && !os.IsExist(e) {
		return nil, e
	}
	if _, e = ownedDirectory(dir); e != nil {
		return nil, e
	}
	if e = noAPKRevisionMounts(root, dir); e != nil {
		return nil, e
	}
	if e = syncAPKDir(sessions); e != nil {
		return nil, e
	}
	l := &sessionLedger{root: root, dir: dir, epoch: epoch, records: map[string]sessionRecord{}}
	files, e := os.ReadDir(dir)
	if e != nil {
		return nil, e
	}
	var pending []string
	for _, f := range files {
		if strings.HasPrefix(f.Name(), ".pending-") {
			// These files have not reached atomic rename and are not committed
			// intent. Remove only after the committed inventory is reconciled.
			path := filepath.Join(dir, f.Name())
			if e = checkRecordFile(path); e != nil {
				return nil, e
			}
			pending = append(pending, path)
			continue
		}
		r, e := readSessionRecord(filepath.Join(dir, f.Name()))
		if e != nil {
			return nil, e
		}
		if f.Name() != r.Status.Binding.Session+".json" {
			return nil, errors.New("P5_SESSION_RECORD_NAME")
		}
		l.records[r.Status.Binding.Session] = r
	}
	// New private state and delegated apps subtree must contain no unrecorded workers.
	entries, e := os.ReadDir(filepath.Join(cgroupRoot, appsGroup))
	if e != nil {
		return nil, e
	}
	for _, f := range entries {
		if f.IsDir() {
			return nil, errors.New("P5_UNRECONCILED_RUNTIME_STATE")
		}
	}
	if e = l.reconcileInterrupted(workerResourcesAbsent); e != nil {
		return nil, e
	}
	for _, path := range pending {
		if e = checkRecordFile(path); e != nil {
			return nil, e
		}
		if e = os.Remove(path); e != nil {
			return nil, e
		}
	}
	if len(pending) > 0 {
		if e = syncAPKDir(dir); e != nil {
			return nil, e
		}
	}
	return l, nil
}
