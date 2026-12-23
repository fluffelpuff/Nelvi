package serviceruntime

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/persistence"
	"nelvi/internal/protocol"
	"nelvi/internal/servicecontroller"
	"nelvi/internal/store"
)

const Protocol = "nelvi.service/1"

var ErrInvalidServiceToken = errors.New("invalid or inactive service token")

const (
	StateStarting    = "starting"
	StateUnhealthy   = "unhealthy"
	StateRunning     = "running"
	StateStopped     = "stopped"
	StateFailed      = "failed"
	StateUnsupported = "unsupported"

	desiredRunning             = "running"
	desiredStopped             = "stopped"
	lifecycleSettingsNamespace = store.ServiceLifecycleSettingsNamespace
)

type Config struct {
	// ReconcileInterval is the safety resync period. Regular work is event driven.
	ReconcileInterval time.Duration
	TimerResolution   time.Duration
	RestartBackoffMin time.Duration
	RestartBackoffMax time.Duration
	Controller        servicecontroller.Controller
	// Only Core may resolve pinned distribution-owned images. Missing approval fails closed.
	SystemImage func(serviceID, artifactSHA256 string) (servicecontroller.SystemImageBinding, bool)

	// allowLegacyCallback is intentionally unexported: production cannot opt
	// into running service code inside the Core network namespace. Tests may
	// enable it to exercise the legacy callback scheduler while it is retired.
	allowLegacyCallback bool
}

type Instance struct {
	ID                  string    `json:"id"`
	BundleID            string    `json:"bundleId"`
	BundleVersion       string    `json:"bundleVersion"`
	ServiceID           string    `json:"serviceId"`
	ServiceVersion      string    `json:"serviceVersion"`
	Name                string    `json:"name"`
	Runtime             string    `json:"runtime"`
	Execution           string    `json:"execution"`
	Scope               string    `json:"scope"`
	OrganizationID      string    `json:"organizationId,omitempty"`
	UserID              string    `json:"userId,omitempty"`
	State               string    `json:"state"`
	DesiredState        string    `json:"desiredState"`
	Restart             string    `json:"restart"`
	Automatic           bool      `json:"automatic"`
	StartedAt           time.Time `json:"startedAt,omitempty"`
	UpdatedAt           time.Time `json:"updatedAt"`
	LastCallbackAt      time.Time `json:"lastCallbackAt,omitempty"`
	LastSuccessAt       time.Time `json:"lastSuccessAt,omitempty"`
	LastFailureAt       time.Time `json:"lastFailureAt,omitempty"`
	NextRetryAt         time.Time `json:"nextRetryAt,omitempty"`
	ConsecutiveFailures uint32    `json:"consecutiveFailures"`
	AutomaticRestarts   uint64    `json:"automaticRestarts"`
	LastHealthCheckAt   time.Time `json:"lastHealthCheckAt,omitempty"`
	LastError           string    `json:"lastError,omitempty"`
	Invocations         uint64    `json:"invocations"`
	Failures            uint64    `json:"failures"`
	ContainerID         string    `json:"containerId,omitempty"`
	ContainerName       string    `json:"containerName,omitempty"`
	ContainerImage      string    `json:"containerImage,omitempty"`
	ContainerNetwork    string    `json:"containerNetwork,omitempty"`
	ContainerHost       string    `json:"containerHost,omitempty"`
	ContainerHealth     string    `json:"containerHealth,omitempty"`
}

type Definition struct {
	BundleID       string `json:"bundleId"`
	BundleVersion  string `json:"bundleVersion"`
	ServiceID      string `json:"serviceId"`
	ServiceVersion string `json:"serviceVersion"`
	Name           string `json:"name"`
	Runtime        string `json:"runtime"`
	Execution      string `json:"execution"`
	Scope          string `json:"scope"`
	Start          string `json:"start"`
	Restart        string `json:"restart"`
	Timers         int    `json:"timers"`
	Subscriptions  int    `json:"subscriptions"`
	Supported      bool   `json:"supported"`
}

type Status struct {
	Protocol    string         `json:"protocol"`
	Definitions []Definition   `json:"definitions"`
	Instances   []Instance     `json:"instances"`
	Counts      map[string]int `json:"counts"`
}

type Invocation struct {
	Instance Instance
	Service  narstore.ResolvedComponent
	Callback string
	Reason   string
	Event    *protocol.Event
	Payload  map[string]any
}

type HostCall func(context.Context, Instance, string, map[string]any) (any, error)

type Executor interface {
	Supports(runtime string) bool
	Invoke(context.Context, Invocation, HostCall) (any, error)
}

type runtimeInstance struct {
	public       Instance
	service      narstore.ResolvedComponent
	busy         bool
	hostToken    string
	callMu       sync.Mutex
	operationMu  sync.Mutex
	deployCancel context.CancelFunc
	nextTimers   map[string]time.Time
	retryAt      time.Time
	retryAttempt uint32
	// Set when an event arrived while busy, so it is handled on release.
	reconcileDeferred bool
	statusDeferred    bool
}

type Manager struct {
	cfg      Config
	narStore *narstore.Store
	store    persistence.Repository
	executor Executor
	host     HostCall

	mu           sync.RWMutex
	instances    map[string]*runtimeInstance
	delegations  map[string]serviceDelegation
	paused       map[string]bool
	defs         []Definition
	reconciled   bool // permits orphan cleanup only after a complete successful inventory reconciliation
	wake         chan struct{}
	deadlineWake chan struct{}
	statusWake   chan struct{}
}

func New(cfg Config, narStore *narstore.Store, store persistence.Repository, executor Executor, host HostCall) *Manager {
	if cfg.ReconcileInterval <= 0 {
		cfg.ReconcileInterval = 5 * time.Minute
	}
	if cfg.TimerResolution <= 0 {
		cfg.TimerResolution = 250 * time.Millisecond
	}
	if cfg.RestartBackoffMin <= 0 {
		cfg.RestartBackoffMin = time.Second
	}
	if cfg.RestartBackoffMax <= 0 {
		cfg.RestartBackoffMax = 5 * time.Minute
	}
	if cfg.RestartBackoffMax < cfg.RestartBackoffMin {
		cfg.RestartBackoffMax = cfg.RestartBackoffMin
	}
	m := &Manager{cfg: cfg, narStore: narStore, store: store, executor: executor, host: host, instances: map[string]*runtimeInstance{}, delegations: map[string]serviceDelegation{}, paused: map[string]bool{}, wake: make(chan struct{}, 1), deadlineWake: make(chan struct{}, 1), statusWake: make(chan struct{}, 1)}
	// Organization, user, assignment and package changes drive reconciliation.
	if source, ok := store.(interface{ OnServiceInputsChanged(func()) }); ok {
		source.OnServiceInputsChanged(m.Wake)
	}
	if narStore != nil {
		narStore.OnChange(m.Wake)
	}
	return m
}

func (m *Manager) Wake() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *Manager) signalStatus() {
	select {
	case m.statusWake <- struct{}{}:
	default:
	}
}

// releaseLocked ends an operation on an instance and resumes what it deferred.
func (m *Manager) releaseLocked(item *runtimeInstance) {
	item.busy = false
	if item.reconcileDeferred {
		item.reconcileDeferred = false
		m.Wake()
	}
	if item.statusDeferred {
		item.statusDeferred = false
		m.signalStatus()
	}
	m.signalDeadline()
}

func (m *Manager) signalDeadline() {
	select {
	case m.deadlineWake <- struct{}{}:
	default:
	}
}

func (m *Manager) nextDeadline() (time.Time, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var next time.Time
	for _, item := range m.instances {
		if (item.public.State == StateFailed || item.public.State == StateUnhealthy) && !item.retryAt.IsZero() && !m.paused[item.public.ID] && !item.busy {
			if next.IsZero() || item.retryAt.Before(next) {
				next = item.retryAt
			}
		}
		if item.public.State != StateRunning || item.busy {
			continue
		}
		for _, due := range item.nextTimers {
			if due.IsZero() {
				continue
			}
			if next.IsZero() || due.Before(next) {
				next = due
			}
		}
	}
	return next, !next.IsZero()
}

// Run does nothing while nothing changes, apart from the safety resync.
func (m *Manager) Run(stop <-chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if watcher, ok := m.cfg.Controller.(containerWatcher); ok {
		go m.watchContainers(ctx, watcher)
	}
	var timer *time.Timer
	var timerC <-chan time.Time
	resetTimer := func() {
		deadline, ok := m.nextDeadline()
		if !ok {
			if timer != nil {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
			}
			timerC = nil
			return
		}
		delay := time.Until(deadline)
		if delay < time.Millisecond {
			delay = time.Millisecond
		}
		if timer == nil {
			timer = time.NewTimer(delay)
		} else {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(delay)
		}
		timerC = timer.C
	}
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()

	var reconcile, status pendingWork
	var reconciledAt time.Time
	runReconcile := func() {
		reconciledAt = time.Now()
		if err := m.reconcileTick(); err != nil {
			reconcile.retry(m.cfg.ReconcileInterval)
		} else {
			reconcile.backoff = 0
		}
		// Orphans and revoked containers only show up in the inventory.
		status.schedule(statusSettle)
		resetTimer()
	}
	resync := time.NewTimer(m.cfg.ReconcileInterval)
	defer resync.Stop()
	runReconcile()

	for {
		select {
		case now := <-timerC:
			m.tick(now.UTC())
			resetTimer()
		case <-m.deadlineWake:
			resetTimer()
		case <-m.wake:
			reconcile.schedule(time.Until(reconciledAt.Add(reconcileSpacing)))
		case <-m.statusWake:
			status.schedule(statusSettle)
		case <-reconcile.C:
			reconcile.C = nil
			runReconcile()
		case <-status.C:
			status.C = nil
			if err := m.syncContainerStatus(); err != nil {
				status.retry(m.cfg.ReconcileInterval)
			} else {
				status.backoff = 0
			}
			resetTimer()
		case <-resync.C:
			reconcile.schedule(0)
			resync.Reset(m.cfg.ReconcileInterval)
		case <-stop:
			m.shutdown()
			return
		}
	}
}

const (
	reconcileSpacing = time.Second
	statusSettle     = 250 * time.Millisecond
	watchSpacing     = 500 * time.Millisecond
	watchRetryMax    = 30 * time.Second
)

// pendingWork is a coalescing one-shot timer: repeated requests keep the
// earliest due time, and nothing runs while nothing is requested.
type pendingWork struct {
	C       <-chan time.Time
	timer   *time.Timer
	due     time.Time
	backoff time.Duration
}

func (p *pendingWork) schedule(delay time.Duration) {
	delay = max(delay, 0)
	due := time.Now().Add(delay)
	if p.C != nil && !due.Before(p.due) {
		return
	}
	if p.timer == nil {
		p.timer = time.NewTimer(delay)
	} else {
		p.timer.Reset(delay)
	}
	p.due, p.C = due, p.timer.C
}

func (p *pendingWork) retry(limit time.Duration) {
	p.backoff = nextBackoff(p.backoff, limit)
	p.schedule(p.backoff)
}

func nextBackoff(current, limit time.Duration) time.Duration {
	if current <= 0 {
		return min(time.Second, limit)
	}
	return min(current*2, limit)
}

type containerWatcher interface {
	WaitForChange(context.Context, string) (servicecontroller.ChangeNotice, error)
}

// watchContainers turns engine events into status synchronizations. A lost
// connection restarts without cursor, which reports a change and lists again.
func (m *Manager) watchContainers(ctx context.Context, watcher containerWatcher) {
	cursor := ""
	var backoff time.Duration
	for ctx.Err() == nil {
		started := time.Now()
		notice, err := watcher.WaitForChange(ctx, cursor)
		var pause time.Duration
		if err != nil {
			backoff = nextBackoff(backoff, watchRetryMax)
			cursor, pause = "", backoff
		} else {
			backoff, cursor = 0, notice.Cursor
			if notice.Changed {
				m.signalStatus()
			}
			pause = watchSpacing - time.Since(started)
		}
		if pause > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(pause):
			}
		}
	}
}

func (m *Manager) Status() Status {
	m.mu.RLock()
	defer m.mu.RUnlock()
	defs := append([]Definition(nil), m.defs...)
	items := make([]Instance, 0, len(m.instances))
	counts := map[string]int{}
	for _, item := range m.instances {
		items = append(items, item.public)
		counts[item.public.State]++
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return Status{Protocol: Protocol, Definitions: defs, Instances: items, Counts: counts}
}

// The existing SettingsStore is the only durable persistence for NService
// lifecycle intent. Only explicit stops are recorded; absence means that the
// service follows the normal automatic/administrator start contract.
func lifecycleSettingKey(instanceID string) string {
	digest := sha256.Sum256([]byte(instanceID))
	return "instance-" + hex.EncodeToString(digest[:])
}

func (m *Manager) persistedStop(parent context.Context, instanceID string) (bool, error) {
	if m.store == nil {
		return false, errors.New("service runtime store is unavailable")
	}
	record, found, err := m.store.Setting(parent, store.SettingScopeSystem, "", lifecycleSettingsNamespace, lifecycleSettingKey(instanceID))
	if err != nil {
		return false, err
	}
	if !found {
		return false, nil
	}
	value, ok := record.Value.(map[string]any)
	return ok && value["instanceId"] == instanceID && value["desiredState"] == desiredStopped, nil
}

func (m *Manager) setDesiredState(parent context.Context, instanceID, desired string) error {
	if m.store == nil {
		return errors.New("service runtime store is unavailable")
	}
	if desired == desiredStopped {
		_, err := m.store.SetSetting(parent, store.SettingScopeSystem, "", lifecycleSettingsNamespace, lifecycleSettingKey(instanceID), map[string]any{"instanceId": instanceID, "desiredState": desiredStopped})
		return err
	}
	if desired == desiredRunning {
		return m.store.DeleteSetting(parent, store.SettingScopeSystem, "", lifecycleSettingsNamespace, lifecycleSettingKey(instanceID))
	}
	return errors.New("invalid desired service state")
}

func (m *Manager) Reconcile(parent context.Context) error {
	if m.narStore == nil || m.store == nil {
		return errors.New("service runtime dependencies are unavailable")
	}
	services, err := m.narStore.ServiceComponents(true)
	if err != nil {
		return err
	}
	defs := make([]Definition, 0, len(services))
	desired := map[string]narstore.ResolvedComponent{}
	contexts := map[string]Instance{}
	for _, resolved := range services {
		if resolved.Document == nil || resolved.Document.Service == nil {
			continue
		}
		spec := resolved.Document.Service
		execution := serviceExecution(spec)
		imageApproved := true
		if spec.Runtime == "system-image" {
			// A missing or changed immutable distribution pin revokes runtime
			// authority, even if the existing Docker container remains healthy.
			imageApproved = false
			if resolved.Managed && m.cfg.SystemImage != nil {
				_, imageApproved = m.cfg.SystemImage(resolved.Document.ID, resolved.Component.SHA256)
			}
		}
		defs = append(defs, Definition{BundleID: resolved.BundleID, BundleVersion: resolved.BundleVersion, ServiceID: resolved.Document.ID, ServiceVersion: resolved.Document.Version, Name: resolved.Document.Metadata.Name, Runtime: spec.Runtime, Execution: execution, Scope: spec.Scope, Start: spec.Start, Restart: spec.Restart, Timers: len(spec.Timers), Subscriptions: len(spec.Subscriptions), Supported: m.supportsService(spec) && imageApproved})
		if !imageApproved {
			continue
		}
		// Container services are durable organization infrastructure, not app
		// callbacks. Reconcile them even when no workspace is connected.
		if execution != "container" && spec.Start != "automatic" {
			continue
		}
		available, readErr := m.contextsFor(parent, resolved)
		if readErr != nil {
			return readErr
		}
		for _, ctx := range available {
			desired[ctx.ID] = resolved
			contexts[ctx.ID] = ctx
		}
	}
	sort.Slice(defs, func(i, j int) bool { return defs[i].ServiceID < defs[j].ServiceID })
	activeServices := map[string]bool{}
	for _, resolved := range services {
		if resolved.Document != nil {
			activeServices[resolved.Document.ID] = true
		}
	}
	m.mu.Lock()
	stopped := make(map[string]bool, len(desired))
	for id := range desired {
		v, err := m.persistedStop(parent, id)
		if err != nil {
			m.mu.Unlock()
			return err
		}
		stopped[id] = v
	}
	m.defs = defs
	var toStop []*runtimeInstance
	var intentCleanupErr error
	var toRemove []*runtimeInstance
	for id, item := range m.instances {
		_, desiredNow := desired[id]
		if !activeServices[item.public.ServiceID] || (item.public.Automatic && !desiredNow) {
			if item.public.Execution == "container" {
				toRemove = append(toRemove, item)
			} else if item.public.State == StateRunning || item.public.State == StateStarting {
				toStop = append(toStop, item)
			}
			item.hostToken = ""
			if item.deployCancel != nil {
				item.deployCancel()
			}
			// A removed service must not retain an administrator's old stop
			// intent. Otherwise reinstalling the same signed service later
			// would unexpectedly inherit a stale stopped state.
			if m.store != nil {
				if err := m.setDesiredState(parent, id, desiredRunning); err != nil {
					intentCleanupErr = errors.Join(intentCleanupErr, fmt.Errorf("clear retired service lifecycle intent %q: %w", id, err))
				}
			}
			delete(m.instances, id)
			delete(m.paused, id)
		}
	}
	var toStart []*runtimeInstance
	for id, resolved := range desired {
		// Evaluate under m.mu to serialize with explicit Start/Stop writes.
		// Reading the setting before taking the lock could resurrect a stale
		// stop request and overwrite a newer administrator action.
		if stopped[id] {
			m.paused[id] = true
			if existing, ok := m.instances[id]; ok {
				existing.public.DesiredState = desiredStopped
				if existing.public.State != StateStopped {
					// A persisted stop may have been written by another Core
					// worker. Reconciliation must enforce it on live instances.
					if existing.public.Execution == "container" || existing.public.State == StateRunning {
						toStop = append(toStop, existing)
					}
					existing.hostToken = ""
					if existing.deployCancel != nil {
						existing.deployCancel()
					}
					existing.public.State = StateStopped
					existing.public.UpdatedAt = time.Now().UTC()
					m.resetRetryLocked(existing)
				}
				continue
			}
			ctx := contexts[id]
			ri := m.newRuntimeInstance(resolved, ctx, true)
			ri.public.State = StateStopped
			ri.public.DesiredState = desiredStopped
			m.instances[id] = ri
			continue
		}
		delete(m.paused, id)
		if existing, ok := m.instances[id]; ok {
			imageChanged := false
			if resolved.Document.Service.Runtime == "system-image" && m.cfg.SystemImage != nil {
				approved, _ := m.cfg.SystemImage(resolved.Document.ID, resolved.Component.SHA256)
				// A pending retry already redeploys with the approved image.
				imageChanged = existing.retryAt.IsZero() && existing.public.ContainerImage != approved.Reference
			}
			if existing.public.ServiceVersion == resolved.Document.Version && existing.public.BundleVersion == resolved.BundleVersion && !imageChanged {
				continue
			}
			// A new bundle version must roll forward its organization containers.
			// Deployment preserves the previous healthy container on failure.
			if existing.busy {
				existing.reconcileDeferred = true
				continue
			}
			existing.service = resolved
			existing.public.ServiceVersion = resolved.Document.Version
			existing.public.BundleVersion = resolved.BundleVersion
			existing.public.State = StateStarting
			existing.busy = serviceExecution(resolved.Document.Service) == "container"
			toStart = append(toStart, existing)
			continue
		}
		ctx := contexts[id]
		ri := m.newRuntimeInstance(resolved, ctx, true)
		ri.busy = ri.public.Execution == "container"
		m.instances[id] = ri
		toStart = append(toStart, ri)
	}
	m.reconciled = true
	m.mu.Unlock()
	for _, item := range toRemove {
		// Removing the bundle/organization assignment revokes the token and
		// removes the Docker container, its private network and unused image.
		// Serialize after any in-flight deployment for the same instance.
		if m.cfg.Controller != nil {
			go func(item *runtimeInstance) {
				item.operationMu.Lock()
				defer item.operationMu.Unlock()
				m.mu.RLock()
				defer m.mu.RUnlock()
				if m.instances[item.public.ID] != nil {
					return
				} // re-assigned meanwhile
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				_ = m.cfg.Controller.Action(ctx, item.public.ServiceID, item.public.ID, "remove")
			}(item)
		}
	}
	for _, item := range toStop {
		if item.public.Execution == "container" {
			// Revocation must invalidate the Core token immediately and stop the
			// corresponding Docker container without executing legacy callbacks.
			item.hostToken = ""
			if m.cfg.Controller != nil {
				go func(item *runtimeInstance) {
					item.operationMu.Lock()
					defer item.operationMu.Unlock()
					ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
					defer cancel()
					_ = m.cfg.Controller.Action(ctx, item.public.ServiceID, item.public.ID, "stop")
				}(item)
			}
		} else {
			go m.invoke(item, "onStop", "reconcile", nil, nil)
		}
	}
	for _, item := range toStart {
		if item.public.Execution == "container" {
			// A Docker image build may take minutes; never block reconciliation,
			// HTTP serving or discovery of other organizations on it.
			go m.activate(item)
		} else {
			m.activate(item)
		}
	}
	m.signalDeadline()
	return intentCleanupErr
}

func (m *Manager) Start(parent context.Context, serviceID, organizationID, userID string) (Instance, error) {
	resolved, err := m.narStore.ServiceComponent(strings.TrimSpace(serviceID), true)
	if err != nil {
		return Instance{}, err
	}
	if resolved.Document != nil && resolved.Document.Service != nil && resolved.Document.Service.Scope == "organization" {
		if strings.TrimSpace(organizationID) == "" || strings.TrimSpace(userID) != "" {
			return Instance{}, errors.New("organization service requires explicit organizationId and no userId")
		}
	}
	contexts, err := m.contextsFor(parent, resolved)
	if err != nil {
		return Instance{}, err
	}
	var selected *Instance
	for i := range contexts {
		ctx := contexts[i]
		if organizationID != "" && ctx.OrganizationID != strings.TrimSpace(organizationID) {
			continue
		}
		if userID != "" && ctx.UserID != strings.TrimSpace(userID) {
			continue
		}
		selected = &ctx
		break
	}
	if selected == nil {
		return Instance{}, errors.New("no valid service scope context found")
	}
	m.mu.Lock()
	if err := m.setDesiredState(parent, selected.ID, desiredRunning); err != nil {
		m.mu.Unlock()
		return Instance{}, fmt.Errorf("persist service start intent: %w", err)
	}
	delete(m.paused, selected.ID)
	if current, ok := m.instances[selected.ID]; ok {
		current.public.DesiredState = desiredRunning
		shouldActivate := current.public.State == StateStopped || current.public.State == StateFailed || current.public.State == StateUnsupported
		if shouldActivate {
			current.public.State = StateStarting
			current.public.LastError = ""
			current.public.UpdatedAt = time.Now().UTC()
			m.resetRetryLocked(current)
		}
		m.mu.Unlock()
		if shouldActivate {
			m.activate(current)
		}
		m.mu.RLock()
		result := current.public
		m.mu.RUnlock()
		return result, nil
	}
	ri := m.newRuntimeInstance(resolved, *selected, false)
	m.instances[selected.ID] = ri
	m.mu.Unlock()
	m.activate(ri)
	m.mu.RLock()
	result := ri.public
	m.mu.RUnlock()
	return result, nil
}

// StartAsync requests a durable service start and returns immediately. App
// dependency orchestration polls readiness rather than holding a single Core
// request open while Docker builds an image.
func (m *Manager) StartAsync(parent context.Context, serviceID, organizationID, userID string, retryFailed ...bool) (Instance, error) {
	if m == nil || m.narStore == nil {
		return Instance{}, errors.New("service runtime dependencies are unavailable")
	}
	resolved, err := m.narStore.ServiceComponent(strings.TrimSpace(serviceID), true)
	if err != nil {
		return Instance{}, err
	}
	if resolved.Document != nil && resolved.Document.Service != nil && resolved.Document.Service.Scope == "organization" {
		if strings.TrimSpace(organizationID) == "" || strings.TrimSpace(userID) != "" {
			return Instance{}, errors.New("organization service requires explicit organizationId and no userId")
		}
	}
	contexts, err := m.contextsFor(parent, resolved)
	if err != nil {
		return Instance{}, err
	}
	var selected *Instance
	for i := range contexts {
		ctx := contexts[i]
		if organizationID != "" && ctx.OrganizationID != strings.TrimSpace(organizationID) {
			continue
		}
		if userID != "" && ctx.UserID != strings.TrimSpace(userID) {
			continue
		}
		selected = &ctx
		break
	}
	if selected == nil {
		return Instance{}, errors.New("no valid service scope context found")
	}

	m.mu.Lock()
	stopped, readErr := m.persistedStop(parent, selected.ID)
	if readErr != nil {
		m.mu.Unlock()
		return Instance{}, readErr
	}
	if m.paused[selected.ID] || stopped {
		m.mu.Unlock()
		return Instance{}, fmt.Errorf("service instance %q is administratively stopped", selected.ID)
	}
	if current, ok := m.instances[selected.ID]; ok {
		retryFailure := len(retryFailed) == 0 || retryFailed[0]
		shouldActivate := current.public.State == StateStopped || (current.public.State == StateFailed && retryFailure)
		if shouldActivate {
			current.public.State = StateStarting
			current.public.LastError = ""
			current.public.UpdatedAt = time.Now().UTC()
			m.resetRetryLocked(current)
			current.busy = current.public.Execution == "container"
		}
		result := current.public
		m.mu.Unlock()
		if shouldActivate {
			go m.activate(current)
		}
		return result, nil
	}
	ri := m.newRuntimeInstance(resolved, *selected, false)
	ri.busy = ri.public.Execution == "container"
	m.instances[selected.ID] = ri
	result := ri.public
	m.mu.Unlock()
	go m.activate(ri)
	return result, nil
}

// EnsureRunning starts a service instance if necessary and waits until the
// controller reports it running. The context bounds the caller's wait; an
// already-requested durable service start may finish if the caller disconnects.
func (m *Manager) EnsureRunning(ctx context.Context, serviceID, organizationID, userID string) (Instance, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if m == nil || m.narStore == nil {
		return Instance{}, errors.New("service runtime dependencies are unavailable")
	}
	serviceID = strings.TrimSpace(serviceID)
	resolved, err := m.narStore.ServiceComponent(serviceID, true)
	if err != nil || resolved.Document == nil || resolved.Document.Service == nil {
		return Instance{}, fmt.Errorf("required service %q is not installed and enabled", serviceID)
	}
	switch resolved.Document.Service.Scope {
	case "installation":
		organizationID, userID = "", ""
	case "organization":
		organizationID = strings.TrimSpace(organizationID)
		userID = ""
		if organizationID == "" {
			return Instance{}, fmt.Errorf("service %s requires an organization context", serviceID)
		}
	case "user":
		organizationID, userID = strings.TrimSpace(organizationID), strings.TrimSpace(userID)
		if organizationID == "" || userID == "" {
			return Instance{}, fmt.Errorf("service %s requires an organization and user context", serviceID)
		}
	default:
		return Instance{}, fmt.Errorf("service %s has an unsupported scope", serviceID)
	}

	instance, err := m.StartAsync(ctx, serviceID, organizationID, userID)
	if err != nil {
		return Instance{}, err
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		current := instance
		for _, candidate := range m.Status().Instances {
			if candidate.ID == instance.ID {
				current = candidate
				break
			}
		}
		switch current.State {
		case StateRunning:
			return current, nil
		case StateFailed, StateUnsupported, StateStopped:
			reason := strings.TrimSpace(current.LastError)
			if reason == "" {
				reason = current.State
			}
			return current, fmt.Errorf("service %s did not become ready: %s", serviceID, reason)
		}
		select {
		case <-ctx.Done():
			return current, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (m *Manager) Stop(parent context.Context, instanceID string) (Instance, error) {
	instanceID = strings.TrimSpace(instanceID)
	m.mu.Lock()
	item, ok := m.instances[instanceID]
	if !ok {
		m.mu.Unlock()
		return Instance{}, fmt.Errorf("service instance %q not found", instanceID)
	}
	if err := m.setDesiredState(parent, instanceID, desiredStopped); err != nil {
		m.mu.Unlock()
		return Instance{}, fmt.Errorf("persist service stop intent: %w", err)
	}
	m.paused[instanceID] = true
	item.public.DesiredState = desiredStopped
	cancelDeploy := item.deployCancel
	isContainer := item.service.Document != nil && item.service.Document.Service != nil && serviceExecution(item.service.Document.Service) == "container"
	item.public.State = StateStopped
	item.public.UpdatedAt = time.Now().UTC()
	m.resetRetryLocked(item)
	if isContainer {
		item.busy = true
		item.hostToken = ""
	}
	m.mu.Unlock()
	if cancelDeploy != nil {
		cancelDeploy()
	}
	if isContainer {
		item.operationMu.Lock()
		defer item.operationMu.Unlock()
		if m.cfg.Controller == nil {
			err := errors.New("nservice Docker controller is unavailable; container stop could not be verified")
			m.mu.Lock()
			m.releaseLocked(item)
			item.public.State = StateFailed
			item.public.LastError = err.Error()
			item.public.UpdatedAt = time.Now().UTC()
			result := item.public
			m.mu.Unlock()
			return result, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		err := m.cfg.Controller.Action(ctx, item.public.ServiceID, item.public.ID, "stop")
		m.mu.Lock()
		m.releaseLocked(item)
		item.public.UpdatedAt = time.Now().UTC()
		if err != nil {
			m.recordFailureLocked(item, err, time.Now().UTC())
		} else {
			item.public.ContainerHealth = "stopped"
		}
		m.mu.Unlock()
		if err != nil {
			return Instance{}, err
		}
	} else {
		_, _ = m.invokeSync(item, "onStop", "stop", nil, nil)
	}
	m.signalDeadline()
	m.mu.RLock()
	result := item.public
	m.mu.RUnlock()
	return result, nil
}

func (m *Manager) Restart(parent context.Context, instanceID string) (Instance, error) {
	instanceID = strings.TrimSpace(instanceID)
	m.mu.Lock()
	item, ok := m.instances[instanceID]
	if !ok {
		m.mu.Unlock()
		return Instance{}, fmt.Errorf("service instance %q not found", instanceID)
	}
	isContainer := item.service.Document != nil && item.service.Document.Service != nil && serviceExecution(item.service.Document.Service) == "container"
	if err := m.setDesiredState(parent, instanceID, desiredRunning); err != nil {
		m.mu.Unlock()
		return Instance{}, fmt.Errorf("persist service restart intent: %w", err)
	}
	item.public.DesiredState = desiredRunning
	delete(m.paused, instanceID)
	wasRunning := item.public.State == StateRunning || item.public.State == StateStarting
	// Stopping revokes the old container token. Restarting that container
	// without a new deployment would leave it permanently unauthenticated.
	needsFreshToken := isContainer && item.hostToken == ""
	m.resetRetryLocked(item)
	if isContainer && !needsFreshToken {
		item.busy = true
	}
	m.mu.Unlock()
	if needsFreshToken {
		m.activate(item)
		m.mu.RLock()
		result := item.public
		m.mu.RUnlock()
		if result.State != StateRunning {
			return Instance{}, fmt.Errorf("service redeployment after token revocation failed: %s", result.LastError)
		}
		return result, nil
	}
	if isContainer {
		item.operationMu.Lock()
		defer item.operationMu.Unlock()
		if m.cfg.Controller == nil {
			err := errors.New("nservice Docker controller is unavailable; restart could not be verified")
			m.mu.Lock()
			m.releaseLocked(item)
			m.recordFailureLocked(item, err, time.Now().UTC())
			result := item.public
			m.mu.Unlock()
			return result, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		err := m.cfg.Controller.Action(ctx, item.public.ServiceID, item.public.ID, "restart")
		if err == nil {
			status, getErr := m.cfg.Controller.Get(ctx, item.public.ServiceID, item.public.ID)
			if getErr != nil {
				err = fmt.Errorf("read service state after restart: %w", getErr)
			} else {
				m.applyContainerStatus(item, status)
				m.mu.RLock()
				ready := item.public.State == StateRunning
				stateError := item.public.LastError
				m.mu.RUnlock()
				if !ready {
					if stateError == "" {
						stateError = "service did not become healthy after restart"
					}
					err = errors.New(stateError)
				}
			}
		}
		m.mu.Lock()
		m.releaseLocked(item)
		item.public.UpdatedAt = time.Now().UTC()
		if err != nil {
			m.recordFailureLocked(item, err, time.Now().UTC())
		}
		result := item.public
		m.mu.Unlock()
		if err != nil {
			return Instance{}, err
		}
		return result, nil
	}
	if wasRunning {
		_, _ = m.invokeSync(item, "onStop", "restart", nil, nil)
	}
	m.mu.Lock()
	item.public.State = StateStarting
	item.public.LastError = ""
	item.public.UpdatedAt = time.Now().UTC()
	m.resetRetryLocked(item)
	m.mu.Unlock()
	m.activate(item)
	m.mu.RLock()
	result := item.public
	m.mu.RUnlock()
	return result, nil
}

func (m *Manager) HandleEvent(event protocol.Event) {
	m.mu.RLock()
	items := make([]*runtimeInstance, 0)
	for _, item := range m.instances {
		// Container services must never reach the legacy Core executor through
		// the callback event dispatcher, even when their NAR has old fields.
		if item.public.State != StateRunning || item.public.Execution != "callback" || !m.cfg.allowLegacyCallback {
			continue
		}
		if item.public.OrganizationID != "" && event.OrganizationID != "" && item.public.OrganizationID != event.OrganizationID {
			continue
		}
		if item.public.UserID != "" {
			if data, ok := event.Data.(map[string]any); ok {
				if uid, _ := data["userId"].(string); uid != "" && uid != item.public.UserID {
					continue
				}
			}
		}
		for _, sub := range item.service.Document.Service.Subscriptions {
			if sub.Event == event.Topic {
				items = append(items, item)
				break
			}
		}
	}
	m.mu.RUnlock()
	for _, item := range items {
		for _, sub := range item.service.Document.Service.Subscriptions {
			if sub.Event == event.Topic {
				e := event
				go m.invoke(item, sub.Handler, "event", &e, nil)
			}
		}
	}
}

func (m *Manager) contextsFor(parent context.Context, resolved narstore.ResolvedComponent) ([]Instance, error) {
	doc := resolved.Document
	if doc == nil || doc.Service == nil {
		return nil, nil
	}
	base := Instance{BundleID: resolved.BundleID, BundleVersion: resolved.BundleVersion, ServiceID: doc.ID, ServiceVersion: doc.Version, Name: doc.Metadata.Name, Runtime: doc.Service.Runtime, Execution: serviceExecution(doc.Service), Scope: doc.Service.Scope, Restart: doc.Service.Restart}
	makeID := func(org, user string) string {
		id := "service:" + doc.ID
		if org != "" {
			id += ":org:" + org
		}
		if user != "" {
			id += ":user:" + user
		}
		return id
	}
	out := []Instance{}
	switch doc.Service.Scope {
	case "installation":
		base.ID = makeID("", "")
		out = append(out, base)
	case "organization":
		orgs, err := m.store.ListOrganizations(parent)
		if err != nil {
			return nil, err
		}
		for _, org := range orgs {
			var orgCondition1 bool
			var orgReadErr1 error
			orgCondition1 = !org.Enabled
			if !orgCondition1 {
				orgCondition1, orgReadErr1 = m.store.OrganizationBundleAllowed(parent, org.ID, resolved.BundleID)
				if orgReadErr1 != nil {
					return nil, orgReadErr1
				}
				orgCondition1 = !orgCondition1
			}
			if orgCondition1 {
				continue
			}
			x := base
			x.OrganizationID = org.ID
			x.ID = makeID(org.ID, "")
			out = append(out, x)
		}
	case "user":
		users, err := m.store.ListUsers(parent)
		if err != nil {
			return nil, err
		}
		for _, user := range users {
			if !user.Enabled {
				continue
			}
			orgs, err := m.store.ListUserOrganizations(parent, user.ID)
			if err != nil {
				return nil, err
			}
			for _, org := range orgs {
				var orgCondition2 bool
				var orgReadErr2 error
				orgCondition2 = !org.Enabled
				if !orgCondition2 {
					orgCondition2, orgReadErr2 = m.store.OrganizationBundleAllowed(parent, org.ID, resolved.BundleID)
					if orgReadErr2 != nil {
						return nil, orgReadErr2
					}
					orgCondition2 = !orgCondition2
				}
				if orgCondition2 {
					continue
				}
				x := base
				x.OrganizationID = org.ID
				x.UserID = user.ID
				x.ID = makeID(org.ID, user.ID)
				out = append(out, x)
			}
		}
	}
	return out, nil
}

func (m *Manager) newRuntimeInstance(resolved narstore.ResolvedComponent, ctx Instance, automatic bool) *runtimeInstance {
	now := time.Now().UTC()
	ctx.Automatic = automatic
	ctx.DesiredState = desiredRunning
	ctx.UpdatedAt = now
	ctx.State = StateStarting
	return &runtimeInstance{public: ctx, service: resolved, nextTimers: map[string]time.Time{}}
}

func serviceExecution(spec *nar.ServiceSpec) string {
	if spec == nil || strings.TrimSpace(spec.Execution) == "" {
		return "callback"
	}
	return strings.TrimSpace(spec.Execution)
}

func newServiceToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate service instance token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

func (m *Manager) clearRetryLocked(item *runtimeInstance) {
	if item == nil {
		return
	}
	item.retryAt = time.Time{}
	item.public.NextRetryAt = time.Time{}
}

func (m *Manager) resetRetryLocked(item *runtimeInstance) {
	m.clearRetryLocked(item)
	if item != nil {
		item.retryAttempt = 0
	}
}

func (m *Manager) scheduleRetryLocked(item *runtimeInstance, now time.Time) bool {
	if item == nil || m.paused[item.public.ID] || (item.public.Restart != "always" && item.public.Restart != "on-failure") {
		m.clearRetryLocked(item)
		return false
	}
	if item.retryAttempt < 31 {
		item.retryAttempt++
	}
	delay := m.cfg.RestartBackoffMin
	for n := uint32(1); n < item.retryAttempt && delay < m.cfg.RestartBackoffMax; n++ {
		if delay > m.cfg.RestartBackoffMax/2 {
			delay = m.cfg.RestartBackoffMax
			break
		}
		delay *= 2
	}
	if delay > m.cfg.RestartBackoffMax {
		delay = m.cfg.RestartBackoffMax
	}
	item.retryAt = now.Add(delay)
	item.public.NextRetryAt = item.retryAt
	m.signalDeadline()
	return true
}

func (m *Manager) recordFailureLocked(item *runtimeInstance, err error, now time.Time) {
	if item == nil {
		return
	}
	item.public.State = StateFailed
	item.public.Failures++
	item.public.ConsecutiveFailures++
	item.public.LastFailureAt = now
	item.public.LastError = "service failed"
	if err != nil {
		item.public.LastError = err.Error()
	}
	item.public.UpdatedAt = now
	m.scheduleRetryLocked(item, now)
}

func (m *Manager) activateContainer(item *runtimeInstance) {
	item.operationMu.Lock()
	defer item.operationMu.Unlock()
	m.mu.RLock()
	stopped := m.paused[item.public.ID] || m.instances[item.public.ID] != item
	m.mu.RUnlock()
	if stopped {
		m.mu.Lock()
		m.releaseLocked(item)
		m.mu.Unlock()
		return
	}
	if m.cfg.Controller == nil || item.service.Document == nil || item.service.Document.Service == nil || item.service.Document.Service.Container == nil {
		m.mu.Lock()
		item.public.State = StateUnsupported
		item.public.LastError = "container service execution is not available in this build"
		item.public.UpdatedAt = time.Now().UTC()
		m.releaseLocked(item)
		m.mu.Unlock()
		return
	}
	m.mu.RLock()
	token := item.hostToken
	m.mu.RUnlock()
	hadToken := token != ""
	var tokenErr error
	if token == "" {
		token, tokenErr = newServiceToken()
	}
	if tokenErr != nil {
		m.mu.Lock()
		m.recordFailureLocked(item, tokenErr, time.Now().UTC())
		m.releaseLocked(item)
		m.mu.Unlock()
		m.signalDeadline()
		return
	}
	m.mu.Lock()
	item.public.State = StateStarting
	item.public.LastError = ""
	item.public.UpdatedAt = time.Now().UTC()
	item.busy = true
	item.hostToken = token
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	m.mu.Lock()
	item.deployCancel = cancel
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		item.deployCancel = nil
		m.mu.Unlock()
		cancel()
	}()
	artifact, err := m.narStore.ServiceArtifact(item.public.ServiceID)
	var deployment servicecontroller.Deployment
	if err == nil {
		binding := servicecontroller.SystemImageBinding{}
		if doc, decodeErr := nar.Decode(artifact); decodeErr == nil && doc.Service != nil && doc.Service.Runtime == "system-image" {
			sum := sha256.Sum256(artifact)
			if m.cfg.SystemImage == nil {
				err = errors.New("system-image runtime has no Core distribution authorization")
			} else if approved, ok := m.cfg.SystemImage(item.public.ServiceID, hex.EncodeToString(sum[:])); ok {
				binding = approved
			} else {
				err = errors.New("system-image artifact is not pinned by the active distribution")
			}
		}
		if err == nil {
			deployment, err = m.cfg.Controller.Deploy(ctx, artifact, servicecontroller.DeploymentContext{InstanceID: item.public.ID, OrganizationID: item.public.OrganizationID, UserID: item.public.UserID, ServiceToken: token, StartNow: true, SystemImage: binding})
		}
	}
	if err == nil && (deployment.Service.Health != "healthy" || deployment.Service.NetworkIsolation == "failed") {
		// Manual services reach this path only after an explicit Start request;
		// StartNow asks the controller to start the candidate regardless of manifest default.
		if !item.public.Automatic {
			err = m.cfg.Controller.Action(ctx, item.public.ServiceID, item.public.ID, "start")
			if err == nil {
				deployment.Service, err = m.cfg.Controller.Get(ctx, item.public.ServiceID, item.public.ID)
			}
		} else {
			err = fmt.Errorf("container service was not started by the controller (status %q)", deployment.Service.Status)
		}
	}
	m.mu.RLock()
	stopped = m.paused[item.public.ID] || m.instances[item.public.ID] != item
	m.mu.RUnlock()
	if stopped {
		m.mu.Lock()
		m.releaseLocked(item)
		item.hostToken = ""
		item.public.State = StateStopped
		item.public.DesiredState = desiredStopped
		item.public.UpdatedAt = time.Now().UTC()
		m.mu.Unlock()
		return // Stop owns the serialized controller action after deployment.
	}
	if err != nil {
		// The controller keeps the previous healthy deployment if a candidate
		// fails. Preserve the matching token and state when that old container
		// is still healthy; otherwise fail closed and invalidate the credential.
		var previous servicecontroller.ServiceStatus
		previousOK := false
		if hadToken {
			if status, getErr := m.cfg.Controller.Get(context.Background(), item.public.ServiceID, item.public.ID); getErr == nil && status.Health == "healthy" && status.NetworkIsolation != "failed" {
				previous = status
				previousOK = true
			}
		}
		m.mu.Lock()
		m.releaseLocked(item)
		now := time.Now().UTC()
		if previousOK {
			m.applyContainerStatusLocked(item, previous)
			item.public.Failures++
			item.public.LastFailureAt = now
			item.public.LastError = err.Error()
			if item.public.State != StateRunning {
				item.public.ConsecutiveFailures++
				m.scheduleRetryLocked(item, now)
			}
		} else {
			item.hostToken = ""
			m.recordFailureLocked(item, err, now)
		}
		item.public.UpdatedAt = now
		m.mu.Unlock()
		m.signalDeadline()
		return
	}
	m.mu.Lock()
	m.releaseLocked(item)
	m.applyContainerStatusLocked(item, deployment.Service)
	now := time.Now().UTC()
	item.public.LastSuccessAt = now
	item.public.UpdatedAt = now
	if item.public.State == StateRunning {
		item.public.ConsecutiveFailures = 0
		item.retryAttempt = 0
		m.clearRetryLocked(item)
	} else if item.public.State == StateFailed || item.public.State == StateUnhealthy {
		item.public.Failures++
		item.public.ConsecutiveFailures++
		item.public.LastFailureAt = now
		m.scheduleRetryLocked(item, now)
	}
	m.mu.Unlock()
	m.signalDeadline()
}

func (m *Manager) applyContainerStatus(item *runtimeInstance, status servicecontroller.ServiceStatus) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.applyContainerStatusLocked(item, status)
}

func (m *Manager) applyContainerStatusLocked(item *runtimeInstance, status servicecontroller.ServiceStatus) {
	// Never promote a stale, cross-tenant, or previous-version container to
	// running merely because Docker reports that its process is healthy.
	if status.ID != item.public.ServiceID || status.InstanceID != item.public.ID || status.Version != item.public.ServiceVersion || status.Scope != item.public.Scope || status.OrganizationID != item.public.OrganizationID || status.UserID != item.public.UserID {
		item.public.State = StateFailed
		item.public.LastError = "service controller returned mismatched instance identity or version"
		item.public.UpdatedAt = time.Now().UTC()
		return
	}
	item.public.ContainerID = status.ContainerID
	item.public.ContainerName = status.ContainerName
	item.public.ContainerImage = status.Image
	item.public.ContainerNetwork = status.NetworkName
	item.public.ContainerHost = status.HostID
	item.public.ContainerHealth = status.Health
	item.public.LastHealthCheckAt = time.Now().UTC()
	lower := strings.ToLower(strings.TrimSpace(status.Status))
	health := strings.ToLower(strings.TrimSpace(status.Health))
	switch {
	case status.NetworkIsolation != "verified" || health == "isolation-failed":
		item.public.State = StateFailed
		item.public.LastError = "service network isolation is not verified"
		if status.IsolationError != "" {
			item.public.LastError += ": " + status.IsolationError
		}
	case health == "unhealthy":
		item.public.State = StateUnhealthy
		item.public.LastError = "service healthcheck is unhealthy"
	case health == "starting":
		item.public.State = StateStarting
		item.public.LastError = ""
	case health == "healthy" && (strings.HasPrefix(lower, "up ") || lower == "running" || lower == "healthy"):
		item.public.State = StateRunning
		item.public.LastError = ""
		item.public.ConsecutiveFailures = 0
		item.retryAttempt = 0
		m.clearRetryLocked(item)
	case strings.HasPrefix(lower, "up ") || lower == "running":
		// A running process without a verified healthcheck is not API-ready.
		item.public.State = StateStarting
		item.public.LastError = "service healthcheck has not confirmed readiness"
	case strings.HasPrefix(lower, "created") || strings.HasPrefix(lower, "exited") || strings.HasPrefix(lower, "stopped"):
		if m.paused[item.public.ID] || !item.public.Automatic {
			item.public.State = StateStopped
		} else {
			item.public.State = StateFailed
			item.public.LastError = "service container is not running: " + status.Status
		}
	default:
		item.public.State = StateFailed
		item.public.LastError = "unrecognized service container status: " + status.Status
	}
	item.public.UpdatedAt = time.Now().UTC()
}

func (m *Manager) syncContainerStatus() error {
	if m.cfg.Controller == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	statuses, err := m.cfg.Controller.List(ctx)
	if err != nil {
		return err
	}
	byInstance := make(map[string]servicecontroller.ServiceStatus, len(statuses))
	for _, status := range statuses {
		byInstance[status.InstanceID] = status
	}
	m.mu.Lock()
	changed := false
	for id, item := range m.instances {
		if item.public.Execution != "container" || m.paused[id] {
			continue
		}
		if item.busy {
			item.statusDeferred = true
			continue
		}
		status, ok := byInstance[id]
		if !ok {
			if item.public.State == StateRunning || item.public.State == StateStarting || item.public.State == StateUnhealthy {
				m.recordFailureLocked(item, errors.New("service container disappeared from controller inventory"), time.Now().UTC())
				changed = true
			}
		} else {
			previousState := item.public.State
			m.applyContainerStatusLocked(item, status)
			if (item.public.State == StateFailed || item.public.State == StateUnhealthy) && previousState != item.public.State {
				now := time.Now().UTC()
				item.public.Failures++
				item.public.ConsecutiveFailures++
				item.public.LastFailureAt = now
				item.public.UpdatedAt = now
			}
		}
		if (item.public.State == StateFailed || item.public.State == StateUnhealthy) && item.public.Automatic && item.retryAt.IsZero() {
			// Recreate missing or crashed containers without waiting for an app.
			// The Docker restart policy handles ordinary process crashes; this
			// also recovers containers lost entirely from the Docker inventory.
			if m.scheduleRetryLocked(item, time.Now().UTC()) {
				changed = true
			}
		}
	}
	// A container can outlive a Core restart. Only remove orphans after a
	// successful reconciliation has established the active organization map.
	// Prior to that, conservatively stop possible orphans, but never delete.
	var revoked []servicecontroller.ServiceStatus
	var removed []servicecontroller.ServiceStatus
	for id, status := range byInstance {
		if m.paused[id] && controllerStatusMayBeActive(status.Status) {
			revoked = append(revoked, status)
			continue
		}
		if _, active := m.instances[id]; !active && status.Scope == "organization" {
			if m.reconciled {
				removed = append(removed, status)
			} else if controllerStatusMayBeActive(status.Status) {
				revoked = append(revoked, status)
			}
		}
	}
	m.mu.Unlock()
	for _, status := range removed {
		go func(status servicecontroller.ServiceStatus) {
			m.mu.RLock()
			defer m.mu.RUnlock()
			if m.instances[status.InstanceID] != nil {
				return
			} // assignment restored
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_ = m.cfg.Controller.Action(ctx, status.ID, status.InstanceID, "remove")
		}(status)
	}
	for _, status := range revoked {
		go func(status servicecontroller.ServiceStatus) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			_ = m.cfg.Controller.Action(ctx, status.ID, status.InstanceID, "stop")
		}(status)
	}
	if changed {
		m.signalDeadline()
	}
	return nil
}

func controllerStatusMayBeActive(status string) bool {
	s := strings.ToLower(strings.TrimSpace(status))
	return s != "" && !strings.HasPrefix(s, "created") && !strings.HasPrefix(s, "exited") && !strings.HasPrefix(s, "stopped") && !strings.HasPrefix(s, "dead")
}

// HostCall authorizes the per-instance credential injected into one isolated
// service container, then dispatches only through the existing Core capability
// checks. Tokens are never returned through status APIs.
func (m *Manager) HostCall(ctx context.Context, token, method string, params map[string]any) (any, error) {
	provided := []byte(strings.TrimSpace(token))
	if len(provided) < 32 {
		return nil, ErrInvalidServiceToken
	}
	m.mu.RLock()
	if delegated, ok := m.delegations[string(provided)]; ok {
		item := m.instances[delegated.instanceID]
		if item == nil || item.hostToken == "" || item.hostToken != delegated.generation || item.public.State != StateRunning || delegated.ctx.Err() != nil || m.host == nil {
			m.mu.RUnlock()
			return nil, ErrInvalidServiceToken
		}
		selected, host := item.public, m.host
		m.mu.RUnlock()
		callCtx, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(delegated.ctx, cancel)
		defer func() { stop(); cancel() }()
		if delegated.ctx.Err() != nil {
			return nil, ErrInvalidServiceToken
		}
		return host(context.WithValue(callCtx, delegationContextKey{}, delegated.authority), selected, strings.TrimSpace(method), params)
	}
	var selected Instance
	var found bool
	for _, item := range m.instances {
		if item.hostToken == "" || subtle.ConstantTimeCompare(provided, []byte(item.hostToken)) != 1 {
			continue
		}
		if item.public.State != StateStarting && item.public.State != StateRunning {
			m.mu.RUnlock()
			return nil, ErrInvalidServiceToken
		}
		if item.service.Document == nil || item.service.Document.Service == nil || serviceExecution(item.service.Document.Service) != "container" {
			m.mu.RUnlock()
			return nil, ErrInvalidServiceToken
		}
		selected = item.public
		found = true
		break
	}
	host := m.host
	m.mu.RUnlock()
	if !found || host == nil {
		return nil, ErrInvalidServiceToken
	}
	return host(ctx, selected, strings.TrimSpace(method), params)
}

func (m *Manager) supportsService(spec *nar.ServiceSpec) bool {
	if spec == nil {
		return false
	}
	if serviceExecution(spec) == "container" {
		return m.cfg.Controller != nil && nar.SupportedContainerRuntime(spec.Runtime) && spec.Container != nil && spec.Container.NetworkPolicy == "core-only"
	}
	// Legacy callbacks are disabled in production because they would execute
	// inside the Core container's network namespace.
	return serviceExecution(spec) == "callback" && m.cfg.allowLegacyCallback && m.executor != nil && m.executor.Supports(spec.Runtime)
}

func (m *Manager) activate(item *runtimeInstance) {
	if item != nil && item.service.Document != nil && item.service.Document.Service != nil && serviceExecution(item.service.Document.Service) == "container" {
		m.activateContainer(item)
		return
	}
	m.mu.Lock()
	if item.service.Document == nil || item.service.Document.Service == nil || !m.supportsService(item.service.Document.Service) {
		item.public.State = StateUnsupported
		if item.service.Document != nil && item.service.Document.Service != nil && serviceExecution(item.service.Document.Service) == "container" {
			item.public.LastError = "container service execution is not available in this build"
		} else if item.service.Document != nil && item.service.Document.Service != nil && serviceExecution(item.service.Document.Service) == "callback" {
			item.public.LastError = "legacy callback execution is disabled until isolated service containers are available"
		} else {
			item.public.LastError = "service execution is not available"
		}
		item.public.UpdatedAt = time.Now().UTC()
		m.mu.Unlock()
		m.signalDeadline()
		return
	}
	item.public.State = StateStarting
	item.public.UpdatedAt = time.Now().UTC()
	item.busy = true
	m.mu.Unlock()
	_, err := m.invokeSync(item, "onStart", "start", nil, nil)
	now := time.Now().UTC()
	m.mu.Lock()
	m.releaseLocked(item)
	if err != nil {
		m.recordFailureLocked(item, err, now)
		m.mu.Unlock()
		m.signalDeadline()
		return
	}
	item.public.State = StateRunning
	item.public.StartedAt = now
	item.public.LastSuccessAt = now
	item.public.LastError = ""
	item.public.UpdatedAt = now
	item.public.ConsecutiveFailures = 0
	item.retryAttempt = 0
	m.clearRetryLocked(item)
	item.nextTimers = map[string]time.Time{}
	for _, timer := range item.service.Document.Service.Timers {
		item.nextTimers[timer.ID] = now.Add(time.Duration(timer.EveryMs) * time.Millisecond)
	}
	m.mu.Unlock()
	m.signalDeadline()
}

func (m *Manager) tick(now time.Time) {
	m.mu.Lock()
	var calls []struct {
		item    *runtimeInstance
		handler string
	}
	var restarts []*runtimeInstance
	for _, item := range m.instances {
		if (item.public.State == StateFailed || item.public.State == StateUnhealthy) && !item.retryAt.IsZero() && !now.Before(item.retryAt) && !m.paused[item.public.ID] && !item.busy {
			m.clearRetryLocked(item)
			item.public.State = StateStarting
			item.public.AutomaticRestarts++
			item.public.UpdatedAt = now
			item.busy = item.public.Execution == "container"
			restarts = append(restarts, item)
			continue
		}
		if item.public.State != StateRunning || item.busy {
			continue
		}
		for _, timer := range item.service.Document.Service.Timers {
			due := item.nextTimers[timer.ID]
			if !due.IsZero() && !now.Before(due) {
				item.busy = true
				item.nextTimers[timer.ID] = now.Add(time.Duration(timer.EveryMs) * time.Millisecond)
				calls = append(calls, struct {
					item    *runtimeInstance
					handler string
				}{item, timer.Handler})
				break
			}
		}
	}
	m.mu.Unlock()
	for _, item := range restarts {
		go m.activate(item)
	}
	for _, call := range calls {
		go func(c struct {
			item    *runtimeInstance
			handler string
		}) {
			m.invoke(c.item, c.handler, "timer", nil, nil)
			m.mu.Lock()
			m.releaseLocked(c.item)
			m.mu.Unlock()
			m.signalDeadline()
		}(call)
	}
}

func (m *Manager) invoke(item *runtimeInstance, callback, reason string, event *protocol.Event, payload map[string]any) {
	_, _ = m.invokeSync(item, callback, reason, event, payload)
}

func (m *Manager) invokeSync(item *runtimeInstance, callback, reason string, event *protocol.Event, payload map[string]any) (any, error) {
	// This is the last safety boundary before running code in the Core process.
	// Never dispatch container services or disabled legacy callbacks here.
	if item == nil || item.service.Document == nil || item.service.Document.Service == nil || serviceExecution(item.service.Document.Service) != "callback" || !m.cfg.allowLegacyCallback || m.executor == nil {
		return nil, errors.New("Core callback execution is disabled for this service")
	}
	item.callMu.Lock()
	defer item.callMu.Unlock()
	m.mu.Lock()
	item.public.Invocations++
	item.public.LastCallbackAt = time.Now().UTC()
	item.public.UpdatedAt = item.public.LastCallbackAt
	snapshot := item.public
	m.mu.Unlock()
	ctx := context.Background()
	timeout := time.Duration(item.service.Document.Service.CallbackTimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	var cancel context.CancelFunc
	ctx, cancel = context.WithTimeout(ctx, timeout)
	defer cancel()
	result, err := m.executor.Invoke(ctx, Invocation{Instance: snapshot, Service: item.service, Callback: callback, Reason: reason, Event: event, Payload: payload}, m.host)
	m.mu.Lock()
	defer m.mu.Unlock()
	item.public.LastCallbackAt = time.Now().UTC()
	item.public.UpdatedAt = item.public.LastCallbackAt
	if err != nil {
		item.public.Failures++
		item.public.LastError = err.Error()
		return nil, err
	}
	item.public.LastSuccessAt = item.public.LastCallbackAt
	item.public.LastError = ""
	return result, nil
}

func (m *Manager) shutdown() {
	m.mu.RLock()
	items := make([]*runtimeInstance, 0, len(m.instances))
	for _, item := range m.instances {
		if item.public.State == StateRunning {
			items = append(items, item)
		}
	}
	m.mu.RUnlock()
	for _, item := range items {
		if item.public.Execution == "container" {
			// The Core process may restart independently. Organization services
			// remain alive under Docker's restart policy and will be reconciled
			// with fresh Core credentials after the next Core startup.
			continue
		}
		_, _ = m.invokeSync(item, "onStop", "shutdown", nil, nil)
	}
}

// ContainerDiagnostics returns a read-only observation for an already registered
// service instance. Org-scoped authorization is enforced by the Core caller.
func (m *Manager) ContainerDiagnostics(ctx context.Context, instanceID string) (servicecontroller.ServiceDiagnostics, error) {
	m.mu.RLock()
	item, ok := m.instances[instanceID]
	if !ok || item.public.Execution != "container" || m.cfg.Controller == nil {
		m.mu.RUnlock()
		return servicecontroller.ServiceDiagnostics{}, errors.New("container service instance not found")
	}
	expected := item.public
	controller := m.cfg.Controller
	m.mu.RUnlock()
	inspector, ok := controller.(servicecontroller.DiagnosticController)
	if !ok {
		return servicecontroller.ServiceDiagnostics{}, errors.New("service controller does not support diagnostics")
	}
	result, err := inspector.Diagnostics(ctx, expected.ServiceID, expected.ID)
	if err != nil {
		// Failed image builds have no container to inspect. The Core still
		// owns the authenticated instance and its original deployment error.
		// Never fabricate Docker metrics or a successful container state.
		if expected.State == StateFailed && expected.ContainerID == "" && expected.LastError != "" {
			return servicecontroller.ServiceDiagnostics{
				Service: servicecontroller.ServiceStatus{
					ID: expected.ServiceID, InstanceID: expected.ID,
					Version: expected.ServiceVersion, Scope: expected.Scope,
					OrganizationID: expected.OrganizationID, UserID: expected.UserID,
				},
				RuntimeState: expected.State, LastError: expected.LastError,
				ObservedAt: time.Now().UTC(),
			}, nil
		}
		return servicecontroller.ServiceDiagnostics{}, err
	}
	result.RuntimeState = expected.State
	result.LastError = expected.LastError
	result.ContainerObserved = true
	if result.Service.ID != expected.ServiceID || result.Service.InstanceID != expected.ID || result.Service.Version != expected.ServiceVersion || result.Service.Scope != expected.Scope || result.Service.OrganizationID != expected.OrganizationID || result.Service.UserID != expected.UserID {
		return servicecontroller.ServiceDiagnostics{}, errors.New("controller returned an unexpected service identity")
	}
	return result, nil
}

// ContainerLogs never accepts an arbitrary container ID from the caller.
func (m *Manager) ContainerLogs(ctx context.Context, instanceID string, tail int) (string, error) {
	m.mu.RLock()
	item, ok := m.instances[instanceID]
	if !ok || item.public.Execution != "container" || m.cfg.Controller == nil {
		m.mu.RUnlock()
		return "", errors.New("container service instance not found")
	}
	expected := item.public
	serviceID, id := expected.ServiceID, expected.ID
	controller := m.cfg.Controller
	m.mu.RUnlock()
	if tail < 1 || tail > 2000 {
		return "", errors.New("tail must be between 1 and 2000")
	}
	// Prove the controller resolves the exact registered container before reading.
	got, err := controller.Get(ctx, serviceID, id)
	if err != nil {
		return "", err
	}
	if got.InstanceID != id || got.ID != serviceID || got.Version != expected.ServiceVersion || got.Scope != expected.Scope || got.OrganizationID != expected.OrganizationID || got.UserID != expected.UserID {
		return "", errors.New("controller returned an unexpected service identity")
	}
	return controller.Logs(ctx, serviceID, id, tail)
}

// A reconciliation tick is an independent bounded background operation.
func (m *Manager) reconcileTick() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return m.Reconcile(ctx)
}
