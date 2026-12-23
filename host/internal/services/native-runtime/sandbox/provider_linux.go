package sandbox

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"syscall"
	"time"
)

var labGraphicsOwner = regexp.MustCompile(`^native-lab-[a-f0-9]{24}$`)
var providerContextID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,511}$`)

func (p ProviderIdentity) valid() bool {
	return providerContextID.MatchString(p.ProviderID) && sessionID.MatchString(p.SessionID) && providerContextID.MatchString(p.OrganizationID) && providerContextID.MatchString(p.UserID) && appID.MatchString(p.AppID) && digest.MatchString(p.ArtifactSHA256) && digest.MatchString(p.RevisionSHA256) && p.Image == ""
}
func (p ProviderIdentity) matches(b SessionBinding) bool {
	return p.valid() && b.valid() && p.SessionID == b.Session && p.AppID == b.App && p.RevisionSHA256 == b.Revision
}

// ProviderExecution is the private local execution request. The controller
// supplies limits from the admitted Core session, and a trusted resolver
// supplies the exact signed artifact resolution (P9). Never accept it from a guest.
type ProviderExecution struct {
	Identity          ProviderIdentity `json:"identity"`
	Revision          string           `json:"revision"`
	Plan              APKRevisionPlan  `json:"plan"`
	Args              []string         `json:"args"`
	Limits            Limits           `json:"limits"`
	PersistentProfile bool             `json:"persistentProfile,omitempty"`
	PublicInternet    bool             `json:"publicInternet,omitempty"`
	GraphicsProtocol  string           `json:"graphicsProtocol,omitempty"`
}
type ProviderObservation struct {
	GatewaySocket   *ProviderGatewaySocketEvidence `json:"gatewaySocket,omitempty"`
	GatewayAttached bool                           `json:"gatewayAttached,omitempty"`
	Network         *ProviderNetworkEvidence       `json:"network,omitempty"`
	Found           bool                           `json:"found"`
	Identity        ProviderIdentity               `json:"identity"`
	Status          SessionStatus                  `json:"status"`
	Sample          *ResourceSample                `json:"sample,omitempty"`
	Display         *DisplaySize                   `json:"display,omitempty"`
	RawOutput       []byte                         `json:"rawOutput,omitempty"`
	RawAvailable    bool                           `json:"rawAvailable,omitempty"`
}

// Resolution is read from the immutable, verified publication, never from
// application inputs, another package download, or mutable repository state.
type providerRevisionResolution struct {
	Identity ProviderIdentity `json:"identity"`
	Plan     APKRevisionPlan  `json:"plan"`
}

func resolveProviderRevision(ctx context.Context, root string, p ProviderIdentity) (providerRevisionResolution, error) {
	var out providerRevisionResolution
	if !p.valid() {
		return out, errors.New("P8_PROVIDER_BINDING_INVALID")
	}
	r := Request{App: p.AppID, Revision: p.RevisionSHA256}
	dir, err := apkRevisionDir(root, r, false)
	if err != nil {
		return out, err
	}
	if err = noAPKRevisionMounts(root, dir); err != nil {
		return out, err
	}
	record, err := readAPKPublicationRecord(ctx, dir, r.Revision)
	if err != nil {
		return out, err
	}
	if record.Plan.App != p.AppID || record.Plan.ArtifactDigest != p.ArtifactSHA256 {
		return out, errors.New("P8_CANONICAL_REVISION_MISMATCH")
	}
	return providerRevisionResolution{Identity: p, Plan: record.Plan}, ctx.Err()
}

func (m *Manager) providerRevision(ctx context.Context, p ProviderIdentity) (providerRevisionResolution, error) {
	if m == nil {
		return providerRevisionResolution{}, errors.New("P8_MANAGER_UNAVAILABLE")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lifecycle == nil || m.lifecycle.blocked {
		return providerRevisionResolution{}, errors.New("P8_SESSION_JOURNAL_BLOCKED")
	}
	return resolveProviderRevision(ctx, managedRoot, p)
}

func (e ProviderExecution) request(mapping Mapping) (Request, error) {
	revision, err := e.Plan.RevisionID()
	b := SessionBinding{e.Identity.SessionID, e.Identity.AppID, e.Revision}
	if err != nil || revision != e.Revision || !e.Identity.matches(b) || e.Plan.App != e.Identity.AppID || e.Plan.ArtifactDigest != e.Identity.ArtifactSHA256 || !slices.Equal(e.Args, e.Plan.Launcher) {
		return Request{}, errors.New("P8_CANONICAL_REVISION_MISMATCH")
	}
	id := e.Identity
	r := Request{Session: b.Session, App: b.App, Revision: b.Revision, Mapping: mapping, Limits: e.Limits.appLimits(), Args: append([]string(nil), e.Args...), Graphical: true, GraphicsProtocol: e.GraphicsProtocol, Provider: &id, PersistentProfile: e.PersistentProfile, PublicInternet: e.PublicInternet}
	return r, nil
}

// Allocation is local isolation bookkeeping, not a Core quota. The existing
// StartSession lock independently rejects any conflicting mapping before mutation.
func (m *Manager) providerMapping(id string) (Mapping, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lifecycle == nil {
		return Mapping{}, errors.New("P8_MANAGER_UNAVAILABLE")
	}
	reserved, err := m.sessionReservations(id, nil)
	if err != nil {
		return Mapping{}, err
	}
	return allocateProviderMapping(reserved)
}

func allocateProviderMapping(reserved []Mapping) (Mapping, error) {
	for base := mappingSize; base+mappingSize <= 1<<32-1; base += mappingSize {
		candidate := Mapping{Base: uint32(base)}
		if checkMapping(candidate, reserved) == nil {
			return candidate, nil
		}
	}
	return Mapping{}, errors.New("P8_MAPPING_EXHAUSTED")
}

func (m *Manager) ProviderStart(ctx context.Context, e ProviderExecution) (ProviderObservation, error) {
	if m == nil || !e.Identity.valid() {
		return ProviderObservation{}, errors.New("P8_PROVIDER_BINDING_INVALID")
	}
	if e.GraphicsProtocol != "" {
		st, err := os.Lstat("/usr/local/bin/nelvi-native-lab-peer")
		if e.GraphicsProtocol != "nelvi-ngs-v1" || err != nil || !st.Mode().IsRegular() || st.Sys().(*syscall.Stat_t).Uid != 0 || st.Mode().Perm()&0111 == 0 || st.Mode().Perm()&0022 != 0 || e.Identity.ProviderID != "lab-"+e.Identity.OrganizationID || !labGraphicsOwner.MatchString(e.Identity.OrganizationID) || e.Identity.UserID != "lab-user-a" || e.Identity.AppID != "org.example.native-firefox" {
			return ProviderObservation{}, errors.New("NWC_LAB_BINDING_REQUIRED")
		}
	}
	mapping, err := m.providerMapping(e.Identity.SessionID)
	if err != nil {
		return ProviderObservation{}, err
	}
	r, err := e.request(mapping)
	if err != nil {
		return ProviderObservation{}, err
	}
	s, err := m.StartSession(ctx, r, nil, func(actual Request) error {
		if actual.Provider == nil || *actual.Provider != e.Identity || bindingFor(actual) != bindingFor(r) || actual.PublicInternet != r.PublicInternet || actual.GraphicsProtocol != r.GraphicsProtocol {
			return errors.New("P8_CANONICAL_BINDING_CHANGED")
		}
		return ctx.Err()
	})
	return ProviderObservation{Found: true, Identity: e.Identity, Status: s}, err
}

// Absent is evidence only after the reconciled journal and the exact local
// resource paths have been checked. An ambiguous journal never reports absence.
func (m *Manager) ProviderStatus(id string) (ProviderObservation, error) {
	if m == nil || !sessionID.MatchString(id) {
		return ProviderObservation{}, errors.New("P8_INVALID_SESSION")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.lifecycle
	if l == nil || l.blocked {
		return ProviderObservation{}, errors.New("P8_SESSION_JOURNAL_BLOCKED")
	}
	r, ok := l.records[id]
	if !ok {
		if _, err := os.Lstat(l.bundle(id)); !os.IsNotExist(err) || workerResourcesAbsent(Request{Session: id}) != nil {
			return ProviderObservation{}, errors.New("P8_SESSION_ABSENCE_UNVERIFIED")
		}
		return ProviderObservation{}, nil
	}
	if r.Provider == nil || !r.Provider.matches(r.Status.Binding) {
		return ProviderObservation{}, errors.New("P8_SESSION_OWNER_UNVERIFIED")
	}
	if r.terminal() {
		if _, err := os.Lstat(l.bundle(id)); !os.IsNotExist(err) || workerResourcesAbsent(Request{Session: id}) != nil {
			return ProviderObservation{}, errors.New("P8_SESSION_ABSENCE_UNVERIFIED")
		}
	}
	return ProviderObservation{Found: true, Identity: *r.Provider, Status: r.copyStatus()}, nil
}

// NativeUpdateStatus describes compatibility of the manager's own persisted
// container state, not the Docker system containers or Core database.
type NativeUpdateStatus struct {
	Status               string `json:"status"`
	SessionRecordVersion int    `json:"sessionRecordVersion"`
}

// CheckNativeUpdate runs after the target manager has recovered its ledger.
// The current Native v2 format is version 1. No historical DEV conversion
// is supported: unknown or unresolved state must not be reported as current.
func (m *Manager) CheckNativeUpdate() (NativeUpdateStatus, error) {
	var out NativeUpdateStatus
	if m == nil {
		return out, errors.New("P8_MANAGER_UNAVAILABLE")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.lifecycle
	if l == nil || l.blocked || m.closing || m.installBlocked {
		return out, errors.New("NATIVE_UPDATE_STATE_UNAVAILABLE")
	}
	if _, err := profileInventory(l.root); err != nil {
		return out, err
	}
	files, err := os.ReadDir(l.dir)
	if err != nil {
		return out, err
	}
	if len(files) != len(l.records) {
		return out, errors.New("NATIVE_UPDATE_SESSION_UNVERIFIED")
	}
	for id, r := range l.records {
		if !r.valid() || r.Status.Phase == "recovery-required" {
			return out, errors.New("NATIVE_UPDATE_SESSION_UNVERIFIED")
		}
		disk, err := readSessionRecord(filepath.Join(l.dir, id+".json"))
		if err != nil || disk.Version != r.Version || disk.Status.Binding != r.Status.Binding || disk.Status.Phase != r.Status.Phase {
			return out, errors.New("NATIVE_UPDATE_SESSION_UNVERIFIED")
		}
	}
	return NativeUpdateStatus{Status: "current", SessionRecordVersion: sessionRecordVersion}, nil
}

func (m *Manager) ProviderInventory() ([]ProviderIdentity, error) {
	if m == nil {
		return nil, errors.New("P8_MANAGER_UNAVAILABLE")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.lifecycle
	if l == nil || l.blocked {
		return nil, errors.New("P8_SESSION_JOURNAL_BLOCKED")
	}
	if m.installBlocked {
		return nil, errors.New("P4_INSTALL_RECOVERY_REQUIRED")
	}
	if _, err := profileInventory(l.root); err != nil {
		return nil, err
	}
	out := make([]ProviderIdentity, 0)
	for _, r := range l.records {
		if r.terminal() {
			if _, err := os.Lstat(l.bundle(r.Status.Binding.Session)); !os.IsNotExist(err) || workerResourcesAbsent(r.request()) != nil {
				return nil, errors.New("P8_TERMINAL_RESOURCES_PRESENT")
			}
			continue
		}
		if r.Provider == nil || !r.Provider.matches(r.Status.Binding) {
			return nil, errors.New("P8_SESSION_OWNER_UNVERIFIED")
		}
		out = append(out, *r.Provider)
	}
	if len(out) > 64 {
		return nil, errors.New("P8_INVENTORY_BOUND")
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SessionID < out[j].SessionID })
	return out, nil
}

func (m *Manager) providerAuthorize(p ProviderIdentity, b SessionBinding) error {
	// Existing P5/P7 methods invoke this callback under m.mu.
	r, ok := m.lifecycle.records[b.Session]
	if !ok || r.Provider == nil || *r.Provider != p || r.Status.Binding != b {
		return errors.New("P8_SESSION_OWNER_MISMATCH")
	}
	return nil
}
func (m *Manager) providerBound(p ProviderIdentity) (ProviderObservation, error) {
	if !p.valid() {
		return ProviderObservation{}, errors.New("P8_PROVIDER_BINDING_INVALID")
	}
	s, err := m.ProviderStatus(p.SessionID)
	if err != nil {
		return s, err
	}
	if s.Found && s.Identity != p {
		return ProviderObservation{}, errors.New("P8_SESSION_OWNER_MISMATCH")
	}
	return s, nil
}
func (m *Manager) ProviderStop(ctx context.Context, p ProviderIdentity) (ProviderObservation, error) {
	if !p.valid() {
		return ProviderObservation{}, errors.New("P8_PROVIDER_BINDING_INVALID")
	}
	s, err := m.providerBound(p)
	if err != nil || !s.Found {
		return s, err
	}
	status, err := m.StopSession(ctx, s.Status.Binding, func(b SessionBinding) error { return m.providerAuthorize(p, b) }, time.Second)
	s.Status = status
	return s, err
}
func (m *Manager) ProviderProbe(ctx context.Context, p ProviderIdentity) (ProviderObservation, error) {
	s, err := m.providerBound(p)
	if err != nil || !s.Found || s.Status.CleanupComplete {
		return s, err
	}
	// A non-ready probe is an observation, not an inferred failure or readiness.
	status, probeErr := m.ProbeGraphics(ctx, s.Status.Binding, func(b SessionBinding) error { return m.providerAuthorize(p, b) })
	if probeErr != nil {
		if s.Status.GraphicsReady {
			return ProviderObservation{}, probeErr
		}
		current, err := m.providerBound(p)
		if err != nil || current.Status.GraphicsReady {
			return ProviderObservation{}, errors.New("P8_GRAPHICS_OBSERVATION_UNVERIFIED")
		}
		return current, nil
	}
	s.Status = status
	return s, nil
}
func (m *Manager) ProviderGraphics(ctx context.Context, p ProviderIdentity, protocols ...string) (io.ReadWriteCloser, error) {
	s, err := m.providerBound(p)
	if err != nil || !s.Found {
		return nil, errors.New("P8_GRAPHICS_BINDING_UNAVAILABLE")
	}
	return m.OpenGraphics(ctx, s.Status.Binding, func(b SessionBinding) error { return m.providerAuthorize(p, b) }, protocols...)
}

func (m *Manager) ProviderObserve(ctx context.Context, id string) (ProviderObservation, error) {
	s, err := m.ProviderStatus(id)
	if err != nil || !s.Found {
		return s, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.lifecycle
	r, ok := l.records[id]
	if !ok || r.Provider == nil || *r.Provider != s.Identity || r.Status.Binding != s.Status.Binding || l.blocked {
		return ProviderObservation{}, errors.New("P8_RUNTIME_OBSERVATION_CHANGED")
	}
	observation := func() ProviderObservation {
		return ProviderObservation{Found: true, Identity: *r.Provider, Status: r.copyStatus()}
	}
	// Starting is also a real running-process observation. A failed graphics
	// probe cannot conceal an attested exit while the PID1 cleanup is pending.
	if r.terminal() || r.Status.Phase == "recovery-required" || r.Status.Exit != nil || !r.Status.ProcessStarted {
		return observation(), nil
	}
	if exited, e := l.pollExit(&r); e != nil {
		return ProviderObservation{}, e
	} else if exited {
		return observation(), nil
	}
	if !r.Status.GraphicsReady && r.Status.Phase != "suspended" {
		return observation(), nil
	}
	check, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := l.verifyPauseState(check, r, r.Status.Phase == "suspended"); err != nil {
		if exited, e := l.pollExit(&r); e == nil && exited {
			return observation(), nil
		}
		return ProviderObservation{}, errors.New("P8_RUNTIME_PROCESS_UNVERIFIED")
	}
	return observation(), nil
}
func (m *Manager) ProviderPause(ctx context.Context, p ProviderIdentity, paused bool) (ProviderObservation, error) {
	s, err := m.providerBound(p)
	if err != nil || !s.Found {
		return s, errors.Join(err, errors.New("P5_SESSION_PAUSE_BINDING_UNAVAILABLE"))
	}
	status, err := m.SetSessionPaused(ctx, s.Status.Binding, func(b SessionBinding) error { return m.providerAuthorize(p, b) }, paused)
	s.Status = status
	return s, err
}

func (m *Manager) ProviderResize(ctx context.Context, p ProviderIdentity, size DisplaySize) (ProviderObservation, error) {
	s, err := m.providerBound(p)
	if err != nil || !s.Found {
		return s, errors.Join(err, errors.New("P7_GRAPHICS_BINDING_UNAVAILABLE"))
	}
	status, err := m.ResizeSession(ctx, s.Status.Binding, func(b SessionBinding) error { return m.providerAuthorize(p, b) }, size)
	s.Status = status
	if err == nil {
		s.Display = &size
	}
	return s, err
}

func (m *Manager) ProviderDiagnostics(ctx context.Context, p ProviderIdentity, raw bool) (ProviderObservation, error) {
	obs, e := m.providerBound(p)
	if e != nil {
		return ProviderObservation{}, e
	}
	if !obs.Found {
		return ProviderObservation{}, errors.New("P10_DIAGNOSTIC_UNAVAILABLE")
	}
	if !raw {
		return obs, ctx.Err()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.lifecycle
	r, ok := l.records[p.SessionID]
	if l.blocked || !ok || r.Provider == nil || *r.Provider != p || !r.terminal() || !r.Status.CleanupComplete {
		return ProviderObservation{}, errors.New("P10_RAW_DIAGNOSTIC_UNAVAILABLE")
	}
	data, e := readRawDiagnostic(l.root, p.SessionID)
	if e != nil {
		return ProviderObservation{}, e
	}
	obs.RawAvailable = data != nil
	obs.RawOutput = data
	obs.Status = r.copyStatus()
	return obs, ctx.Err()
}
