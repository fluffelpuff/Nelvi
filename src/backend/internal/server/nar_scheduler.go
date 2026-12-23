package server

import (
	"nelvi/internal/authz"

	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"nelvi/internal/eventbus"
	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

type narScheduleContext struct{ OrganizationID, UserID, Username string }

type narScheduleDefinition struct {
	Component narstore.ResolvedComponent
	Schedule  nar.WorkerSchedule
	Worker    nar.WorkerDefinition
}

type narEventWorkerDefinition struct {
	Component    narstore.ResolvedComponent
	Subscription nar.WorkerEventSubscription
	Worker       nar.WorkerDefinition
}

func componentSchedules(doc *nar.Document) []nar.WorkerSchedule {
	if doc == nil {
		return nil
	}
	switch doc.Format {
	case nar.FormatApp:
		if doc.App != nil {
			return doc.App.Schedules
		}
	case nar.FormatService:
		if doc.Service != nil {
			return doc.Service.Schedules
		}
	case nar.FormatAddon:
		if doc.Addon != nil {
			return doc.Addon.Schedules
		}
	}
	return nil
}
func componentWorkerSubscriptions(doc *nar.Document) []nar.WorkerEventSubscription {
	if doc == nil {
		return nil
	}
	switch doc.Format {
	case nar.FormatApp:
		if doc.App != nil {
			return doc.App.WorkerSubscriptions
		}
	case nar.FormatService:
		if doc.Service != nil {
			return doc.Service.WorkerSubscriptions
		}
	case nar.FormatAddon:
		if doc.Addon != nil {
			return doc.Addon.WorkerSubscriptions
		}
	}
	return nil
}

func (s *Server) loadNARRuntimeDefinitions() ([]narScheduleDefinition, []narEventWorkerDefinition, error) {
	components, err := s.narStore.Components(true)
	if err != nil {
		return nil, nil, err
	}
	schedules := []narScheduleDefinition{}
	eventWorkers := []narEventWorkerDefinition{}
	for _, component := range components {
		resolved, err := s.narStore.ResolvedComponent(component.ID, true)
		if err != nil {
			continue
		}
		for _, schedule := range componentSchedules(resolved.Document) {
			worker, ok := findComponentWorker(resolved.Document, schedule.WorkerID)
			if ok {
				schedules = append(schedules, narScheduleDefinition{resolved, schedule, worker})
			}
		}
		for _, sub := range componentWorkerSubscriptions(resolved.Document) {
			worker, ok := findComponentWorker(resolved.Document, sub.WorkerID)
			if ok {
				eventWorkers = append(eventWorkers, narEventWorkerDefinition{resolved, sub, worker})
			}
		}
	}
	sort.Slice(schedules, func(i, j int) bool {
		if schedules[i].Component.Component.ID != schedules[j].Component.Component.ID {
			return schedules[i].Component.Component.ID < schedules[j].Component.Component.ID
		}
		return schedules[i].Schedule.ID < schedules[j].Schedule.ID
	})
	sort.Slice(eventWorkers, func(i, j int) bool {
		if eventWorkers[i].Component.Component.ID != eventWorkers[j].Component.Component.ID {
			return eventWorkers[i].Component.Component.ID < eventWorkers[j].Component.Component.ID
		}
		if eventWorkers[i].Subscription.Event != eventWorkers[j].Subscription.Event {
			return eventWorkers[i].Subscription.Event < eventWorkers[j].Subscription.Event
		}
		return eventWorkers[i].Subscription.WorkerID < eventWorkers[j].Subscription.WorkerID
	})
	return schedules, eventWorkers, nil
}

func (s *Server) loadNARScheduleDefinitions() ([]narScheduleDefinition, error) {
	schedules, _, err := s.loadNARRuntimeDefinitions()
	return schedules, err
}

func (s *Server) refreshNARScheduleIndex() error {
	defs, eventWorkers, err := s.loadNARRuntimeDefinitions()
	if err != nil {
		return err
	}
	s.narScheduleMu.Lock()
	s.narSchedules = append([]narScheduleDefinition(nil), defs...)
	s.narEventWorkers = append([]narEventWorkerDefinition(nil), eventWorkers...)
	s.narScheduleReady = true
	s.narScheduleMu.Unlock()
	return nil
}

func (s *Server) narScheduleDefinitions() ([]narScheduleDefinition, error) {
	s.narScheduleMu.RLock()
	ready := s.narScheduleReady
	defs := append([]narScheduleDefinition(nil), s.narSchedules...)
	s.narScheduleMu.RUnlock()
	if ready {
		return defs, nil
	}
	if err := s.refreshNARScheduleIndex(); err != nil {
		return nil, err
	}
	s.narScheduleMu.RLock()
	defs = append([]narScheduleDefinition(nil), s.narSchedules...)
	s.narScheduleMu.RUnlock()
	return defs, nil
}

func (s *Server) narEventWorkerDefinitions() ([]narEventWorkerDefinition, error) {
	s.narScheduleMu.RLock()
	ready := s.narScheduleReady
	defs := append([]narEventWorkerDefinition(nil), s.narEventWorkers...)
	s.narScheduleMu.RUnlock()
	if ready {
		return defs, nil
	}
	if err := s.refreshNARScheduleIndex(); err != nil {
		return nil, err
	}
	s.narScheduleMu.RLock()
	defs = append([]narEventWorkerDefinition(nil), s.narEventWorkers...)
	s.narScheduleMu.RUnlock()
	return defs, nil
}

func (s *Server) signalNARScheduler() {
	if s.narScheduleWake == nil {
		return
	}
	select {
	case s.narScheduleWake <- struct{}{}:
	default:
	}
}

func nextNARScheduleDeadline(defs []narScheduleDefinition, now time.Time) (time.Time, bool) {
	now = now.UTC()
	var next time.Time
	for _, def := range defs {
		var candidate time.Time
		if def.Schedule.EveryMs > 0 {
			intervalMs := int64(def.Schedule.EveryMs)
			nextSlot := (now.UnixMilli()/intervalMs + 1) * intervalMs
			candidate = time.UnixMilli(nextSlot).UTC()
		} else if strings.TrimSpace(def.Schedule.Cron) != "" {
			cronNext, err := nar.NextCronMatch(def.Schedule.Cron, now)
			if err != nil {
				continue
			}
			candidate = cronNext
		}
		if candidate.IsZero() {
			continue
		}
		if next.IsZero() || candidate.Before(next) {
			next = candidate
		}
	}
	return next, !next.IsZero()
}

func (s *Server) scheduleContexts(parent context.Context, resolved narstore.ResolvedComponent, scope string) ([]narScheduleContext, error) {
	out := []narScheduleContext{}
	switch scope {
	case "installation":
		out = append(out, narScheduleContext{})
	case "organization":
		orgs, err := s.store.ListOrganizations(parent)
		if err != nil {
			return nil, err
		}
		for _, org := range orgs {
			var orgCondition1 bool
			var orgReadErr1 error
			orgCondition1 = org.Enabled
			if orgCondition1 {
				orgCondition1, orgReadErr1 = s.store.OrganizationBundleAllowed(parent, org.ID, resolved.BundleID)
				if orgReadErr1 != nil {
					return nil, orgReadErr1
				}
			}
			if orgCondition1 {
				out = append(out, narScheduleContext{OrganizationID: org.ID})
			}
		}
	case "user":
		users, err := s.store.ListUsers(parent)
		if err != nil {
			return nil, err
		}
		for _, user := range users {
			if !user.Enabled {
				continue
			}
			orgs, err := s.store.ListUserOrganizations(parent, user.ID)
			if err != nil {
				return nil, err
			}
			for _, org := range orgs {
				var orgCondition2 bool
				var orgReadErr2 error
				orgCondition2 = org.Enabled
				if orgCondition2 {
					orgCondition2, orgReadErr2 = s.store.OrganizationBundleAllowed(parent, org.ID, resolved.BundleID)
					if orgReadErr2 != nil {
						return nil, orgReadErr2
					}
				}
				if orgCondition2 {
					out = append(out, narScheduleContext{OrganizationID: org.ID, UserID: user.ID, Username: user.Username})
				}
			}
		}
	}
	return out, nil
}
func scheduleSlot(schedule nar.WorkerSchedule, now time.Time) (string, bool, error) {
	now = now.UTC()
	if schedule.EveryMs > 0 {
		slot := now.UnixMilli() / int64(schedule.EveryMs)
		return fmt.Sprintf("every-%d", slot), true, nil
	}
	ok, err := nar.CronMatches(schedule.Cron, now)
	if err != nil || !ok {
		return "", ok, err
	}
	return "cron-" + now.Format("200601021504"), true, nil
}
func schedulerMarker(resolved narstore.ResolvedComponent, schedule nar.WorkerSchedule, ctx narScheduleContext) (scope, owner, namespace, key string) {
	raw := resolved.BundleID + "|" + resolved.Component.ID + "|" + schedule.ID + "|" + ctx.OrganizationID + "|" + ctx.UserID
	sum := sha256.Sum256([]byte(raw))
	key = "s-" + hex.EncodeToString(sum[:12])
	namespace = "nar.scheduler"
	switch schedule.Scope {
	case "user":
		return store.SettingScopeUser, ctx.UserID, namespace, key
	case "organization":
		return store.SettingScopeOrganization, ctx.OrganizationID, namespace, key
	default:
		return store.SettingScopeSystem, "", namespace, key
	}
}
func (s *Server) tickNARScheduler(now time.Time) {
	parent, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	defs, err := s.narScheduleDefinitions()
	if err != nil {
		s.logger.Error("nar.scheduler.scan_failed", map[string]any{"error": err.Error()})
		return
	}
	for _, def := range defs {
		contexts, readErr := s.scheduleContexts(parent, def.Component, def.Schedule.Scope)
		if readErr != nil {
			s.observeDependency("persistence", readErr)
			return
		}
		for _, ctx := range contexts {
			slot, due, err := scheduleSlot(def.Schedule, now)
			if err != nil || !due {
				continue
			}
			scope, owner, namespace, key := schedulerMarker(def.Component, def.Schedule, ctx)
			guard, lockErr := s.locks.Acquire(parent, "nar.scheduler."+key)
			if lockErr != nil {
				s.observeDependency("locks", lockErr)
				continue
			}
			unlock := guard.Release
			item, ok, readErr := s.store.Setting(guard.Context(), scope, owner, namespace, key)
			if readErr != nil {
				unlock()
				s.observeDependency("persistence", readErr)
				continue
			}
			if ok {
				if value, ok := item.Value.(map[string]any); ok {
					if last, _ := value["slot"].(string); last == slot {
						unlock()
						continue
					}
				}
			}
			fingerprint := def.Component.Component.SHA256 + "|" + def.Schedule.ID + "|" + slot + "|" + ctx.OrganizationID + "|" + ctx.UserID
			ownerID := ctx.UserID
			if ownerID == "" {
				ownerID = "system:nar-scheduler"
			}
			if guard.Context().Err() != nil {
				unlock()
				continue
			}
			_, _, err = s.enqueueNARWorker(guard.Context(), def.Component, def.Worker, map[string]any{"trigger": map[string]any{"type": "schedule", "scheduleId": def.Schedule.ID, "slot": slot, "scheduledAt": now.UTC()}}, narWorkerEnqueueContext{OrganizationID: ctx.OrganizationID, OwnerID: ownerID, OwnerUsername: ctx.Username, ContextScope: def.Schedule.Scope, RequestID: "schedule:" + def.Schedule.ID + ":" + slot, ClientKind: "scheduler", ClientName: "nar-scheduler/" + version}, store.MutationMeta{OrganizationID: ctx.OrganizationID, Scope: "nar-scheduler:" + def.Component.Component.ID, Key: key + ":" + slot, Operation: "nar.schedule", Fingerprint: fingerprint, IdempotencyTTL: 24 * time.Hour, Schedule: &store.ScheduleMarker{Scope: scope, OwnerID: owner, Namespace: namespace, Key: key, Slot: slot, FiredAt: now.UTC()}})
			if err != nil && !errors.Is(err, store.ErrScheduleAlreadyFired) {
				s.logger.Error("nar.scheduler.enqueue_failed", map[string]any{"componentId": def.Component.Component.ID, "scheduleId": def.Schedule.ID, "error": err.Error()})
			}
			unlock()
		}
	}
}
func (s *Server) runNARScheduler(stop <-chan struct{}) {
	now := time.Now().UTC()
	s.tickNARScheduler(now)

	var timer *time.Timer
	var timerC <-chan time.Time
	resetTimer := func() {
		defs, err := s.narScheduleDefinitions()
		if err != nil {
			s.logger.Error("nar.scheduler.index_failed", map[string]any{"error": err.Error()})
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
		deadline, ok := nextNARScheduleDeadline(defs, time.Now().UTC())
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
	resetTimer()
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()

	for {
		select {
		case now = <-timerC:
			s.tickNARScheduler(now.UTC())
			resetTimer()
		case <-s.narScheduleWake:
			s.tickNARScheduler(time.Now().UTC())
			resetTimer()
		case <-stop:
			return
		}
	}
}

func (s *Server) eventWorkerContext(parent context.Context, def narEventWorkerDefinition, event protocol.Event) (narScheduleContext, bool, error) {
	switch def.Subscription.Scope {
	case "installation":
		return narScheduleContext{}, true, nil
	case "organization":
		var orgCondition3 bool
		var orgReadErr3 error
		orgCondition3 = event.OrganizationID == ""
		if !orgCondition3 {
			orgCondition3, orgReadErr3 = s.store.OrganizationBundleAllowed(parent, event.OrganizationID, def.Component.BundleID)
			if orgReadErr3 != nil {
				return narScheduleContext{}, false, orgReadErr3
			}
			orgCondition3 = !orgCondition3
		}
		if orgCondition3 {
			return narScheduleContext{}, false, nil
		}
		return narScheduleContext{OrganizationID: event.OrganizationID}, true, nil
	case "user":
		data, _ := event.Data.(map[string]any)
		userID, _ := data["userId"].(string)
		userID = strings.TrimSpace(userID)
		var orgCondition4 bool
		var orgReadErr4 error
		orgCondition4 = userID == "" || event.OrganizationID == ""
		if !orgCondition4 {
			orgCondition4, orgReadErr4 = s.store.OrganizationBundleAllowed(parent, event.OrganizationID, def.Component.BundleID)
			if orgReadErr4 != nil {
				return narScheduleContext{}, false, orgReadErr4
			}
			orgCondition4 = !orgCondition4
		}
		if orgCondition4 {
			return narScheduleContext{}, false, nil
		}
		user, ok, err := s.store.UserByID(parent, userID)
		if err != nil {
			return narScheduleContext{}, false, err
		}
		if !ok || !user.Enabled {
			return narScheduleContext{}, false, nil
		}
		return narScheduleContext{OrganizationID: event.OrganizationID, UserID: userID, Username: user.Username}, true, nil
	}
	return narScheduleContext{}, false, nil
}
func (s *Server) handleNARWorkerTriggerEvent(parent context.Context, event protocol.Event) error {
	defs, err := s.narEventWorkerDefinitions()
	if err != nil {
		return err
	}
	for _, def := range defs {
		if def.Subscription.Event != event.Topic {
			continue
		}
		ctx, ok, readErr := s.eventWorkerContext(parent, def, event)
		if readErr != nil {
			return readErr
		}
		if !ok {
			continue
		}
		ownerID := ctx.UserID
		if ownerID == "" {
			ownerID = "system:nar-event"
		}
		keyRaw := event.ID + "|" + def.Component.Component.ID + "|" + def.Subscription.WorkerID + "|" + def.Subscription.Scope + "|" + ctx.OrganizationID + "|" + ctx.UserID
		sum := sha256.Sum256([]byte(keyRaw))
		key := "event-" + hex.EncodeToString(sum[:16])
		_, _, err := s.enqueueNARWorker(parent, def.Component, def.Worker, map[string]any{"trigger": map[string]any{"type": "event", "eventId": event.ID, "topic": event.Topic, "cursor": event.Cursor, "time": event.Time, "data": event.Data}}, narWorkerEnqueueContext{OrganizationID: ctx.OrganizationID, OwnerID: ownerID, OwnerUsername: ctx.Username, ContextScope: def.Subscription.Scope, RequestID: "event:" + event.ID, ClientKind: "event", ClientName: "nar-event/" + version}, store.MutationMeta{OrganizationID: ctx.OrganizationID, Scope: "nar-event:" + def.Component.Component.ID, Key: key, Operation: "nar.event.worker", Fingerprint: keyRaw, IdempotencyTTL: 7 * 24 * time.Hour})
		if err != nil && err != store.ErrIdempotencyConflict {
			return err
		}
	}
	return nil
}
func (s *Server) consumeNARWorkerEvents(ctx context.Context) {
	s.consumeEventsWithRetry(ctx, eventbus.ConsumerOptions{Group: "nar-worker-triggers-v1", AfterCursor: 0, BatchSize: 128, PollInterval: s.cfg.EventPollInterval}, func(event protocol.Event) error {
		eventCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return s.handleNARWorkerTriggerEvent(eventCtx, event)
	})
}

func (s *Server) dispatchNARScheduler(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	switch rc.request.Method {
	case "nar.schedules.list":
		permissionAuthority1, permissionAuthorityErr1 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr1 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr1)), true
		}
		if !permissionAuthority1.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority1.User
		if !authz.DecideSnapshot(permissionAuthority1, "nelvi.background.read").Allowed {
			return immediate(permissionDenied(rc.request.ID, "nelvi.background.read")), true
		}
		defs, err := s.narScheduleDefinitions()
		if err != nil {
			return immediate(applicationError(rc.request.ID, "NAR_SCHEDULE_LIST_FAILED", err)), true
		}
		items := make([]ScheduleView, 0, len(defs))
		for _, d := range defs {
			items = append(items, ScheduleView{BundleID: d.Component.BundleID, ComponentID: d.Component.Component.ID, ComponentKind: d.Component.Component.Kind, ScheduleID: d.Schedule.ID, WorkerID: d.Schedule.WorkerID, Scope: d.Schedule.Scope, EveryMs: d.Schedule.EveryMs, Cron: d.Schedule.Cron})
		}
		return immediate(protocol.OK(rc.request.ID, ScheduleListView{Schedules: items})), true
	case "nar.event-subscriptions.list":
		permissionAuthority2, permissionAuthorityErr2 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr2 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr2)), true
		}
		if !permissionAuthority2.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority2.User
		if !authz.DecideSnapshot(permissionAuthority2, "nelvi.background.read").Allowed {
			return immediate(permissionDenied(rc.request.ID, "nelvi.background.read")), true
		}
		defs, err := s.narEventWorkerDefinitions()
		if err != nil {
			return immediate(applicationError(rc.request.ID, "NAR_EVENT_SUBSCRIPTIONS_LIST_FAILED", err)), true
		}
		items := make([]EventSubscriptionView, 0, len(defs))
		for _, d := range defs {
			items = append(items, EventSubscriptionView{BundleID: d.Component.BundleID, ComponentID: d.Component.Component.ID, ComponentKind: d.Component.Component.Kind, Event: d.Subscription.Event, WorkerID: d.Subscription.WorkerID, Scope: d.Subscription.Scope})
		}
		return immediate(protocol.OK(rc.request.ID, EventSubscriptionListView{Subscriptions: items})), true
	}
	return dispatchResult{}, false
}

func (s *Server) narScheduledTaskCount(parent context.Context) int {
	defs, err := s.narScheduleDefinitions()
	if err != nil {
		return 0
	}
	count := 0
	for _, def := range defs {
		contexts, readErr := s.scheduleContexts(parent, def.Component, def.Schedule.Scope)
		if readErr != nil {
			s.observeDependency("persistence", readErr)
			return 0
		}
		count += len(contexts)
	}
	return count
}
