package server

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"
)

const (
	healthOK          = "ok"
	healthUnknown     = "unknown"
	healthSuspect     = "suspect"
	healthUnavailable = "unavailable"
	healthRecovering  = "recovering"
)

type healthTransition struct {
	Name  string
	From  string
	To    string
	Error string
}

type healthDependencyState struct {
	name        string
	required    bool
	backend     string
	probe       func(context.Context) error
	status      string
	lastError   string
	lastChecked time.Time
	failures    int
	nextProbe   time.Time
}

type healthManager struct {
	mu           sync.RWMutex
	deps         map[string]*healthDependencyState
	wake         chan struct{}
	timeout      time.Duration
	minBackoff   time.Duration
	maxBackoff   time.Duration
	onTransition func(healthTransition)
}

func newHealthManager(timeout, minBackoff, maxBackoff time.Duration) *healthManager {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	if minBackoff <= 0 {
		minBackoff = time.Second
	}
	if maxBackoff < minBackoff {
		maxBackoff = 30 * time.Second
	}
	return &healthManager{
		deps:       map[string]*healthDependencyState{},
		wake:       make(chan struct{}, 1),
		timeout:    timeout,
		minBackoff: minBackoff,
		maxBackoff: maxBackoff,
	}
}

func (m *healthManager) register(name string, required bool, backend string, probe func(context.Context) error) {
	if m == nil || name == "" || probe == nil {
		return
	}
	m.mu.Lock()
	m.deps[name] = &healthDependencyState{name: name, required: required, backend: backend, probe: probe, status: healthUnknown}
	m.mu.Unlock()
}

func (m *healthManager) setTransitionCallback(callback func(healthTransition)) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.onTransition = callback
	m.mu.Unlock()
}

func (m *healthManager) probeAll(parent context.Context) {
	if m == nil {
		return
	}
	m.mu.RLock()
	names := make([]string, 0, len(m.deps))
	for name := range m.deps {
		names = append(names, name)
	}
	m.mu.RUnlock()
	sort.Strings(names)
	var wg sync.WaitGroup
	for _, name := range names {
		name := name
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.probeOne(parent, name)
		}()
	}
	wg.Wait()
}

func (m *healthManager) observe(name string, err error) {
	if err == nil {
		m.observeSuccess(name)
		return
	}
	m.observeFailure(name, err)
}

func (m *healthManager) observeSuccess(name string) {
	if m == nil {
		return
	}
	now := time.Now().UTC()
	var transition *healthTransition
	m.mu.Lock()
	dep := m.deps[name]
	if dep != nil {
		from := dep.status
		dep.status = healthOK
		dep.lastError = ""
		dep.lastChecked = now
		dep.failures = 0
		dep.nextProbe = time.Time{}
		if from != healthOK {
			t := healthTransition{Name: name, From: from, To: healthOK}
			transition = &t
		}
	}
	callback := m.onTransition
	m.mu.Unlock()
	if transition != nil && callback != nil {
		callback(*transition)
	}
}

func (m *healthManager) observeFailure(name string, err error) {
	if m == nil || err == nil {
		return
	}
	now := time.Now().UTC()
	var transition *healthTransition
	m.mu.Lock()
	dep := m.deps[name]
	if dep != nil {
		dep.lastError = err.Error()
		// Preserve an existing recovery deadline. Repeated application failures must
		// not defeat backoff by constantly forcing immediate probes.
		if dep.status == healthOK || dep.status == healthUnknown {
			from := dep.status
			dep.status = healthSuspect
			dep.nextProbe = now
			t := healthTransition{Name: name, From: from, To: healthSuspect, Error: err.Error()}
			transition = &t
		}
	}
	callback := m.onTransition
	m.mu.Unlock()
	if transition != nil && callback != nil {
		callback(*transition)
	}
	m.wakeRecovery()
}

func (m *healthManager) wakeRecovery() {
	if m == nil {
		return
	}
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *healthManager) probeOne(parent context.Context, name string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	dep := m.deps[name]
	if dep == nil {
		m.mu.Unlock()
		return
	}
	probe := dep.probe
	prior := dep.status
	dep.status = healthRecovering
	dep.nextProbe = time.Time{}
	m.mu.Unlock()

	ctx, cancel := context.WithTimeout(parent, m.timeout)
	err := probe(ctx)
	cancel()
	now := time.Now().UTC()

	var transition *healthTransition
	m.mu.Lock()
	dep = m.deps[name]
	if dep == nil {
		m.mu.Unlock()
		return
	}
	if err == nil {
		dep.status = healthOK
		dep.lastError = ""
		dep.lastChecked = now
		dep.failures = 0
		dep.nextProbe = time.Time{}
		if prior != healthOK {
			t := healthTransition{Name: name, From: prior, To: healthOK}
			transition = &t
		}
	} else {
		dep.status = healthUnavailable
		dep.lastError = err.Error()
		dep.lastChecked = now
		dep.failures++
		dep.nextProbe = now.Add(m.backoff(dep.failures))
		if prior != healthUnavailable {
			t := healthTransition{Name: name, From: prior, To: healthUnavailable, Error: err.Error()}
			transition = &t
		}
	}
	callback := m.onTransition
	m.mu.Unlock()
	if transition != nil && callback != nil {
		callback(*transition)
	}
	if err != nil {
		m.wakeRecovery()
	}
}

func (m *healthManager) backoff(failures int) time.Duration {
	if failures <= 1 {
		return m.minBackoff
	}
	d := m.minBackoff
	for i := 1; i < failures && d < m.maxBackoff; i++ {
		if d > m.maxBackoff/2 {
			d = m.maxBackoff
			break
		}
		d *= 2
	}
	if d > m.maxBackoff {
		return m.maxBackoff
	}
	return d
}

func (m *healthManager) nextDeadline() (time.Time, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var next time.Time
	for _, dep := range m.deps {
		if dep.nextProbe.IsZero() || dep.status == healthOK {
			continue
		}
		if next.IsZero() || dep.nextProbe.Before(next) {
			next = dep.nextProbe
		}
	}
	return next, !next.IsZero()
}

func (m *healthManager) due(now time.Time) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]string, 0)
	for name, dep := range m.deps {
		if dep.status == healthOK || dep.nextProbe.IsZero() || dep.nextProbe.After(now) {
			continue
		}
		result = append(result, name)
	}
	sort.Strings(result)
	return result
}

func (m *healthManager) run(stop <-chan struct{}) {
	if m == nil {
		<-stop
		return
	}
	for {
		next, ok := m.nextDeadline()
		if !ok {
			select {
			case <-stop:
				return
			case <-m.wake:
				continue
			}
		}
		wait := time.Until(next)
		if wait < 0 {
			wait = 0
		}
		timer := time.NewTimer(wait)
		select {
		case <-stop:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return
		case <-m.wake:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			continue
		case <-timer.C:
			for _, name := range m.due(time.Now().UTC()) {
				m.probeOne(context.Background(), name)
			}
		}
	}
}

func (m *healthManager) snapshot() (map[string]dependencyHealth, bool, bool) {
	deps := map[string]dependencyHealth{}
	if m == nil {
		return deps, false, true
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	hardHealthy := true
	degraded := false
	for name, dep := range m.deps {
		status := dep.status
		if status == "" {
			status = healthUnknown
		}
		item := dependencyHealth{
			Status: status, Required: dep.required, Backend: dep.backend,
			LastError: dep.lastError, LastCheckedAt: dep.lastChecked,
		}
		if !dep.nextProbe.IsZero() {
			nextProbe := dep.nextProbe
			item.NextProbeAt = &nextProbe
		}
		deps[name] = item
		if status != healthOK {
			if dep.required {
				hardHealthy = false
			} else {
				degraded = true
			}
		}
	}
	return deps, hardHealthy, degraded
}

func (m *healthManager) has(name string) bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.deps[name]
	return ok
}

var errHealthDependencyMissing = errors.New("health dependency is not registered")

func (m *healthManager) probeNamed(parent context.Context, name string) error {
	if !m.has(name) {
		return errHealthDependencyMissing
	}
	m.probeOne(parent, name)
	return nil
}
