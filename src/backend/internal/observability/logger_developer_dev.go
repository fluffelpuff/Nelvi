//go:build nelvi_dev

package observability

import (
	"regexp"
	"strings"
	"sync"
	"time"
)

// Only structured metadata leaves the Logger. Never forward arbitrary log
// fields, raw text, headers, request bodies or error strings.
type DeveloperLogRecord struct {
	At    time.Time `json:"at"`
	Level string    `json:"level"`
	Event string    `json:"event"`
}
type developerLogSubscriber struct {
	organization string
	records      chan DeveloperLogRecord
	dropped      uint64
}
type developerLogState struct {
	mu          sync.Mutex
	subscribers map[*developerLogSubscriber]struct{}
}

var developerLogIdentifier = regexp.MustCompile(`^[a-zA-Z0-9._: -]{1,120}$`)

// Global infrastructure events contain no tenant-specific information in
// their event names. All other events must be explicitly organization scoped.
func globalDeveloperLogEvent(event string) bool {
	switch event {
	case "update.native.build_failed", "health.dependency_recovered", "health.dependency_degraded", "cluster.heartbeat_failed", "native.images.collected", "native.images.collection_deferred", "terminal.startup_cleanup_failed":
		return true
	}
	return false
}

// Subscribe only for the lifetime of an authenticated DEV stream. Slow
// consumers drop records instead of blocking the normal logging path.
func (l *Logger) SubscribeDeveloperLogs(organization string) (<-chan DeveloperLogRecord, func() uint64, func()) {
	sub := &developerLogSubscriber{organization: organization, records: make(chan DeveloperLogRecord, 128)}
	l.developerLogState.mu.Lock()
	if l.subscribers == nil {
		l.subscribers = make(map[*developerLogSubscriber]struct{})
	}
	l.subscribers[sub] = struct{}{}
	l.developerLogState.mu.Unlock()
	takeDropped := func() uint64 {
		l.developerLogState.mu.Lock()
		defer l.developerLogState.mu.Unlock()
		dropped := sub.dropped
		sub.dropped = 0
		return dropped
	}
	stop := func() {
		l.developerLogState.mu.Lock()
		defer l.developerLogState.mu.Unlock()
		if _, ok := l.subscribers[sub]; ok {
			delete(l.subscribers, sub)
			close(sub.records)
		}
	}
	return sub.records, takeDropped, stop
}
func (l *developerLogState) publishDeveloperLog(level, event string, fields map[string]any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.subscribers) == 0 {
		return
	}
	level = strings.ToLower(strings.TrimSpace(level))
	event = strings.TrimSpace(event)
	if level != "info" && level != "warn" && level != "error" && level != "debug" {
		return
	}
	if !developerLogIdentifier.MatchString(event) {
		return
	}
	organization, _ := fields["organizationId"].(string)
	if organization == "" && !globalDeveloperLogEvent(event) {
		return
	}
	record := DeveloperLogRecord{At: time.Now().UTC(), Level: level, Event: event}
	for sub := range l.subscribers {
		if organization != "" && organization != sub.organization {
			continue
		}
		select {
		case sub.records <- record:
		default:
			sub.dropped++
		}
	}
}
