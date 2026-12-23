package runtimeprovider

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"nelvi/internal/nar"
)

const (
	ProviderOnline   = "online"
	ProviderDraining = "draining"

	SessionPending    = "pending"
	SessionStarting   = "starting"
	SessionRunning    = "running"
	SessionSuspended  = "suspended"
	SessionStopping   = "stopping"
	SessionTerminated = "terminated"
	SessionFailed     = "failed"
)

type Provider struct {
	ID           string         `json:"id"`
	NodeID       string         `json:"nodeId"`
	Kind         string         `json:"kind"`
	Version      string         `json:"version"`
	Endpoint     string         `json:"endpoint"`
	Capabilities []string       `json:"capabilities"`
	Priority     int            `json:"priority,omitempty"`
	MaxSessions  int            `json:"maxSessions,omitempty"`
	State        string         `json:"state"`
	RegisteredAt time.Time      `json:"registeredAt"`
	LastSeenAt   time.Time      `json:"lastSeenAt"`
	Metadata     map[string]any `json:"metadata,omitempty"`
}

type Session struct {
	ID                   string            `json:"id"`
	ProviderID           string            `json:"providerId"`
	RuntimeKind          string            `json:"runtimeKind"`
	OrganizationID       string            `json:"organizationId"`
	UserID               string            `json:"userId"`
	AppID                string            `json:"appId,omitempty"`
	AccessScope          string            `json:"accessScope,omitempty"` // Core-assigned Workspace admission.
	State                string            `json:"state"`
	RequiredCapabilities []string          `json:"requiredCapabilities,omitempty"`
	Attachment           map[string]any    `json:"attachment,omitempty"`
	LastError            string            `json:"lastError,omitempty"`
	CreatedAt            time.Time         `json:"createdAt"`
	UpdatedAt            time.Time         `json:"updatedAt"`
	Native               *NativeAppBinding `json:"native,omitempty"`
	NativeLifecycle      NativeLifecycle   `json:"nativeLifecycle,omitempty"`
}

// NativeAppBinding pins the installed artifact and its declared runtime
// requirements to the existing session, never to provider attachment metadata.
// The image reference is a declaration, not proof of local image verification.
type NativeAppBinding struct {
	BundleID            string `json:"bundleId"`
	ArtifactSHA256      string `json:"artifactSha256"`
	RevisionSHA256      string `json:"revisionSha256,omitempty"`
	AppInstanceID       string `json:"appInstanceId"`
	WorkspaceSessionID  string `json:"workspaceSessionId,omitempty"`
	WorkspaceGeneration uint64 `json:"workspaceGeneration,omitempty"`
	// WindowID and WindowType are initial window admission provenance.
	// The active RFB client still uses them until the atomic NGW cutover.
	WindowID          string            `json:"windowId"`
	WindowType        string            `json:"windowType"`
	AuthSessionSHA256 string            `json:"authSessionSha256"`
	Spec              nar.NativeAppSpec `json:"spec"`
}

func sameSessionIdentity(a, b Session) bool {
	if a.AccessScope != b.AccessScope {
		return false
	}
	if a.Native == nil && b.Native == nil {
		return true
	}
	if a.ProviderID != b.ProviderID || a.RuntimeKind != b.RuntimeKind || a.OrganizationID != b.OrganizationID || a.UserID != b.UserID || a.AppID != b.AppID {
		return false
	}
	if a.Native == nil || b.Native == nil {
		return a.Native == nil && b.Native == nil
	}
	return *a.Native == *b.Native && slices.Equal(a.RequiredCapabilities, b.RequiredCapabilities)
}

type Registry interface {
	LockNativeLifecycle(context.Context) (func(), error)
	NativeQuota(context.Context, string, string) (NativeQuotaPolicy, error)
	SetNativeQuota(context.Context, NativeScopedQuota) error
	RegisterProvider(context.Context, Provider) (Provider, error)
	HeartbeatProvider(context.Context, string, string) (Provider, error)
	GetProvider(context.Context, string) (Provider, error)
	ListProviders(context.Context, time.Time) ([]Provider, error)
	RemoveProvider(context.Context, string) error
	CreateSession(context.Context, Session) (Session, error)
	GetSession(context.Context, string) (Session, error)
	ListSessions(context.Context, string, string) ([]Session, error)
	UpdateSession(context.Context, Session) (Session, error)
	Health(context.Context) error
	Backend() string
	Close() error
}

var ErrNotFound = errors.New("runtime provider resource not found")
var ErrCapacity = errors.New("runtime provider capacity exhausted")

func NewID(prefix string) string {
	raw := make([]byte, 12)
	_, _ = rand.Read(raw)
	prefix = strings.Trim(strings.TrimSpace(prefix), "-._")
	if prefix == "" {
		prefix = "runtime"
	}
	return prefix + "-" + hex.EncodeToString(raw)
}

func NormalizeProvider(p Provider) (Provider, error) {
	p.ID = strings.TrimSpace(p.ID)
	p.NodeID = strings.TrimSpace(p.NodeID)
	p.Kind = strings.ToLower(strings.TrimSpace(p.Kind))
	p.Version = strings.TrimSpace(p.Version)
	p.Endpoint = strings.TrimRight(strings.TrimSpace(p.Endpoint), "/")
	if p.ID == "" || p.NodeID == "" || p.Kind == "" || p.Endpoint == "" {
		return Provider{}, errors.New("provider id, nodeId, kind and endpoint are required")
	}
	if p.State == "" {
		p.State = ProviderOnline
	}
	if p.State != ProviderOnline && p.State != ProviderDraining {
		return Provider{}, errors.New("provider state must be online or draining")
	}
	if p.MaxSessions < 0 {
		return Provider{}, errors.New("maxSessions must be >= 0")
	}
	p.Capabilities = normalizeStrings(p.Capabilities)
	if len(p.Capabilities) == 0 {
		return Provider{}, errors.New("provider must declare at least one capability")
	}
	now := time.Now().UTC()
	if p.RegisteredAt.IsZero() {
		p.RegisteredAt = now
	}
	if p.LastSeenAt.IsZero() {
		p.LastSeenAt = now
	}
	if p.Metadata == nil {
		p.Metadata = map[string]any{}
	}
	return p, nil
}

func NormalizeSession(s Session) (Session, error) {
	s.ID = strings.TrimSpace(s.ID)
	if s.ID == "" {
		s.ID = NewID("session")
	}
	s.ProviderID = strings.TrimSpace(s.ProviderID)
	s.RuntimeKind = strings.ToLower(strings.TrimSpace(s.RuntimeKind))
	s.OrganizationID = strings.TrimSpace(s.OrganizationID)
	s.UserID = strings.TrimSpace(s.UserID)
	s.AppID = strings.TrimSpace(s.AppID)
	if s.ProviderID == "" || s.RuntimeKind == "" || s.OrganizationID == "" || s.UserID == "" {
		return Session{}, errors.New("providerId, runtimeKind, organizationId and userId are required")
	}
	if n := s.Native; n != nil {
		if s.RuntimeKind != nar.AppTypeNativeLinux || s.AppID == "" || n.BundleID == "" || n.AppInstanceID == "" || n.WindowID == "" || n.WindowType == "" || len(n.ArtifactSHA256) != 64 || len(n.AuthSessionSHA256) != 64 {
			return Session{}, errors.New("incomplete native app binding")
		}
		if err := n.validateWorkspaceAdmission(); err != nil {
			return Session{}, err
		}
		if _, err := hex.DecodeString(n.ArtifactSHA256); err != nil {
			return Session{}, errors.New("invalid native artifact digest")
		}
		if _, err := hex.DecodeString(n.AuthSessionSHA256); err != nil {
			return Session{}, errors.New("invalid native auth session digest")
		}
		if n.RevisionSHA256 == "" {
			if err := n.Spec.Validate(); err != nil {
				return Session{}, err
			}
		} else {
			if len(n.RevisionSHA256) != 64 || n.RevisionSHA256 != strings.ToLower(n.RevisionSHA256) {
				return Session{}, errors.New("invalid native APK revision digest")
			}
			if _, err := hex.DecodeString(n.RevisionSHA256); err != nil {
				return Session{}, errors.New("invalid native APK revision digest")
			}
			if err := n.Spec.ValidateAPKRuntime(); err != nil {
				return Session{}, err
			}
		}
	}
	if s.State == "" {
		s.State = SessionPending
	}
	if !ValidSessionState(s.State) {
		return Session{}, errors.New("invalid runtime session state")
	}
	s.RequiredCapabilities = normalizeStrings(s.RequiredCapabilities)
	now := time.Now().UTC()
	if s.CreatedAt.IsZero() {
		s.CreatedAt = now
	}
	if s.UpdatedAt.IsZero() {
		s.UpdatedAt = now
	}
	if s.Attachment == nil {
		s.Attachment = map[string]any{}
	}
	return s, nil
}

func IsActiveSessionState(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case SessionPending, SessionStarting, SessionRunning, SessionSuspended, SessionStopping:
		return true
	}
	return false
}

// Failed native launches can still own a container. Release their reservation
// only after the existing cleanup path has confirmed termination.
func ReservesCapacity(s Session) bool {
	return IsActiveSessionState(s.State) || (s.Native != nil && s.State == SessionFailed)
}

type NativeReservation struct {
	Sessions  uint64 `json:"sessions"`
	CPUMilli  uint64 `json:"cpuMilli"`
	MemoryMiB uint64 `json:"memoryMiB"`
	PIDs      uint64 `json:"pids"`
}

// Reservations are declared limits, not live CPU or memory measurements.
// Callers must scope the session list before aggregating it.
func NativeReservations(sessions []Session) (NativeReservation, map[string]NativeReservation) {
	var total NativeReservation
	byApp := make(map[string]NativeReservation)
	add := func(r NativeReservation, spec nar.NativeAppSpec) NativeReservation {
		r.Sessions++
		r.PIDs += spec.PIDs
		return r
	}
	for _, s := range sessions {
		if s.Native == nil || !ReservesCapacity(s) {
			continue
		}
		total = add(total, s.Native.Spec)
		byApp[s.AppID] = add(byApp[s.AppID], s.Native.Spec)
	}
	return total, byApp
}

func ValidSessionState(v string) bool {
	switch v {
	case SessionPending, SessionStarting, SessionRunning, SessionSuspended, SessionStopping, SessionTerminated, SessionFailed:
		return true
	}
	return false
}

func CanTransition(from, to string) bool {
	from = strings.ToLower(strings.TrimSpace(from))
	to = strings.ToLower(strings.TrimSpace(to))
	if from == to && ValidSessionState(from) {
		return true
	}
	switch from {
	case SessionPending:
		return to == SessionStarting || to == SessionRunning || to == SessionFailed || to == SessionTerminated
	case SessionStarting:
		return to == SessionRunning || to == SessionStopping || to == SessionTerminated || to == SessionFailed
	case SessionRunning:
		return to == SessionSuspended || to == SessionStopping || to == SessionTerminated || to == SessionFailed
	case SessionSuspended:
		return to == SessionRunning || to == SessionStopping || to == SessionTerminated || to == SessionFailed
	case SessionStopping:
		return to == SessionTerminated || to == SessionFailed
	case SessionFailed:
		return to == SessionTerminated
	case SessionTerminated:
		return false
	}
	return false
}

func normalizeStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.ToLower(strings.TrimSpace(v))
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

func HasCapabilities(p Provider, required []string) bool {
	have := map[string]bool{}
	for _, c := range p.Capabilities {
		have[strings.ToLower(strings.TrimSpace(c))] = true
	}
	for _, c := range required {
		if !have[strings.ToLower(strings.TrimSpace(c))] {
			return false
		}
	}
	return true
}

func SelectProvider(providers []Provider, sessions []Session, kind string, required []string) (Provider, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	counts := map[string]int{}
	for _, s := range sessions {
		if ReservesCapacity(s) {
			counts[s.ProviderID]++
		}
	}
	candidates := make([]Provider, 0)
	for _, p := range providers {
		if p.State != ProviderOnline || (kind != "" && p.Kind != kind) || !HasCapabilities(p, required) {
			continue
		}
		if p.MaxSessions > 0 && counts[p.ID] >= p.MaxSessions {
			continue
		}
		candidates = append(candidates, p)
	}
	if len(candidates) == 0 {
		return Provider{}, ErrNotFound
	}
	sort.Slice(candidates, func(i, j int) bool {
		ci, cj := counts[candidates[i].ID], counts[candidates[j].ID]
		if ci != cj {
			return ci < cj
		}
		if candidates[i].Priority != candidates[j].Priority {
			return candidates[i].Priority > candidates[j].Priority
		}
		return candidates[i].ID < candidates[j].ID
	})
	return candidates[0], nil
}

type Local struct {
	lifecycle   sync.Mutex
	quota       NativeQuotaPolicy
	scopedQuota map[[2]string]NativeQuotaPolicy
	mu          sync.RWMutex
	providers   map[string]Provider
	sessions    map[string]Session
}

func NewLocal() *Local { return NewLocalWithQuota(NativeQuotaPolicy{}) }
func NewLocalWithQuota(quota NativeQuotaPolicy) *Local {
	return &Local{quota: quota.withoutCPURAM(), providers: map[string]Provider{}, sessions: map[string]Session{}}
}
func (r *Local) Backend() string              { return "local" }
func (r *Local) Close() error                 { return nil }
func (r *Local) Health(context.Context) error { return nil }
func (r *Local) RegisterProvider(_ context.Context, p Provider) (Provider, error) {
	p, err := NormalizeProvider(p)
	if err != nil {
		return Provider{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if old, ok := r.providers[p.ID]; ok {
		p.RegisteredAt = old.RegisteredAt
	}
	r.providers[p.ID] = cloneProvider(p)
	return cloneProvider(p), nil
}
func (r *Local) HeartbeatProvider(_ context.Context, id, state string) (Provider, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.providers[strings.TrimSpace(id)]
	if !ok {
		return Provider{}, ErrNotFound
	}
	if state != "" {
		p.State = strings.ToLower(strings.TrimSpace(state))
		if p.State != ProviderOnline && p.State != ProviderDraining {
			return Provider{}, errors.New("invalid provider state")
		}
	}
	p.LastSeenAt = time.Now().UTC()
	r.providers[p.ID] = p
	return cloneProvider(p), nil
}
func (r *Local) GetProvider(_ context.Context, id string) (Provider, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.providers[strings.TrimSpace(id)]
	if !ok {
		return Provider{}, ErrNotFound
	}
	return cloneProvider(p), nil
}
func (r *Local) ListProviders(_ context.Context, after time.Time) ([]Provider, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []Provider{}
	for _, p := range r.providers {
		if after.IsZero() || !p.LastSeenAt.Before(after) {
			out = append(out, cloneProvider(p))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
func (r *Local) RemoveProvider(_ context.Context, id string) error {
	r.mu.Lock()
	delete(r.providers, strings.TrimSpace(id))
	r.mu.Unlock()
	return nil
}
func (r *Local) CreateSession(_ context.Context, s Session) (Session, error) {
	s, err := NormalizeSession(s)
	if err != nil {
		return Session{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.sessions[s.ID]; ok {
		return Session{}, errors.New("runtime session already exists")
	}
	if s.Native != nil && IsActiveSessionState(s.State) {
		p, ok := r.providers[s.ProviderID]
		if !ok || p.State != ProviderOnline || p.Kind != s.RuntimeKind || !HasCapabilities(p, s.RequiredCapabilities) {
			return Session{}, ErrNotFound
		}
		count := 0
		for _, existing := range r.sessions {
			if existing.ProviderID == s.ProviderID && ReservesCapacity(existing) {
				count++
			}
			if existing.Native != nil && IsActiveSessionState(existing.State) && existing.OrganizationID == s.OrganizationID && existing.UserID == s.UserID && (existing.Native.AppInstanceID == s.Native.AppInstanceID || existing.Native.WindowID == s.Native.WindowID) {
				return Session{}, errors.New("native window already has an active runtime session")
			}
		}
		if s.Native != nil {
			existing := make([]Session, 0, len(r.sessions))
			for _, item := range r.sessions {
				existing = append(existing, item)
			}
			for _, policy := range []NativeQuotaPolicy{r.quota, r.scopedQuota[[2]string{s.OrganizationID, ""}], r.scopedQuota[[2]string{s.OrganizationID, s.UserID}]} {
				if err := policy.admit(s, existing); err != nil {
					return Session{}, err
				}
			}
		}
		if p.MaxSessions > 0 && count >= p.MaxSessions {
			return Session{}, ErrCapacity
		}
	}
	r.sessions[s.ID] = cloneSession(s)
	return cloneSession(s), nil
}
func (r *Local) GetSession(_ context.Context, id string) (Session, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.sessions[strings.TrimSpace(id)]
	if !ok {
		return Session{}, ErrNotFound
	}
	return cloneSession(s), nil
}
func (r *Local) ListSessions(_ context.Context, org, user string) ([]Session, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []Session{}
	for _, s := range r.sessions {
		if org != "" && s.OrganizationID != org {
			continue
		}
		if user != "" && s.UserID != user {
			continue
		}
		out = append(out, cloneSession(s))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}
func (r *Local) UpdateSession(_ context.Context, s Session) (Session, error) {
	s, err := NormalizeSession(s)
	if err != nil {
		return Session{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	old, ok := r.sessions[s.ID]
	if !ok {
		return Session{}, ErrNotFound
	}
	if !validLifecycleTransition(old, s) {
		return Session{}, errors.New("invalid runtime session state transition")
	}
	if !sameSessionIdentity(old, s) {
		return Session{}, errors.New("runtime session identity is immutable")
	}
	if s.Native != nil && !s.UpdatedAt.Equal(old.UpdatedAt) {
		return Session{}, ErrLifecycleBusy
	}
	s.CreatedAt = old.CreatedAt
	s.UpdatedAt = time.Now().UTC()
	if !s.UpdatedAt.After(old.UpdatedAt) {
		s.UpdatedAt = old.UpdatedAt.Add(time.Nanosecond)
	}
	r.sessions[s.ID] = cloneSession(s)
	return cloneSession(s), nil
}
func cloneProvider(p Provider) Provider {
	p.Capabilities = append([]string(nil), p.Capabilities...)
	p.Metadata = cloneMap(p.Metadata)
	return p
}
func cloneSession(s Session) Session {
	s.RequiredCapabilities = append([]string(nil), s.RequiredCapabilities...)
	s.Attachment = cloneMap(s.Attachment)
	if s.Native != nil {
		n := *s.Native
		s.Native = &n
	}
	return s
}
func cloneMap(v map[string]any) map[string]any {
	if v == nil {
		return nil
	}
	raw, _ := json.Marshal(v)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out
}

// SameNativeSessionIdentity reuses the registry's immutable binding comparison
// for private runtime authorization. A matching ID alone is not authority.
func SameNativeSessionIdentity(a, b Session) bool {
	return a.ID != "" && a.ID == b.ID && a.Native != nil && b.Native != nil && sameSessionIdentity(a, b)
}
