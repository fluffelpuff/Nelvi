package server

import "context"

import (
	"testing"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

func TestNARSchedulerEnqueuesDurableWorkerOncePerSlot(t *testing.T) {
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), EventReplayCapacity: 64}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	installNARReferenceBundle(t, s)
	now := time.Date(2026, 9, 28, 22, 25, 0, 0, time.UTC)
	s.tickNARScheduler(now)
	jobs := mustS1fListWorkerJobs(t, dataStore, 100, "")
	found := 0
	for _, job := range jobs {
		if job.ComponentID == "com.example.mail.sync" && job.WorkerID == "sync-now" && job.ContextScope == "user" {
			found++
		}
	}
	if found == 0 {
		t.Fatal("scheduled worker job missing")
	}
	s.tickNARScheduler(now.Add(2 * time.Second))
	jobs2 := mustS1fListWorkerJobs(t, dataStore, 100, "")
	if len(jobs2) != len(jobs) {
		t.Fatalf("same schedule slot duplicated job: %d -> %d", len(jobs), len(jobs2))
	}
}

func TestNAREventSubscriptionEnqueuesWorkerIdempotently(t *testing.T) {
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), EventReplayCapacity: 64}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	installNARReferenceBundle(t, s)
	event := protocol.Event{ID: "evt-echo-trigger", Cursor: 42, Topic: "com.example.echo.run", OrganizationID: store.DefaultOrganizationID, Data: map[string]any{"message": "hello"}, Time: time.Now().UTC()}
	if err := s.handleNARWorkerTriggerEvent(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	if err := s.handleNARWorkerTriggerEvent(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	jobs := mustS1fListWorkerJobs(t, dataStore, 100, "")
	found := 0
	for _, job := range jobs {
		if job.ComponentID == "com.example.echo.addon" && job.WorkerID == "echo" {
			found++
		}
	}
	if found != 1 {
		t.Fatalf("event worker jobs=%d want=1", found)
	}
}

func TestPersistentNotificationSurvivesWithoutConnectedClient(t *testing.T) {
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), EventReplayCapacity: 64}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	base := mustListUsers(t, dataStore)[0]
	items, err := s.createNotifications(context.Background(), notificationCreateContext{OrganizationID: store.DefaultOrganizationID, Title: "Sync complete", Body: "3 records updated", Tone: "success", BundleID: "com.example.product", ComponentID: "com.example.mail.sync"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) == 0 {
		t.Fatal("notification was not persisted")
	}
	history := mustS1fListNotifications(t, dataStore, base.ID, store.DefaultOrganizationID, 100, false)
	if len(history) != 1 || history[0].Title != "Sync complete" || history[0].ReadAt.IsZero() == false {
		t.Fatalf("unexpected notification history %#v", history)
	}
	if _, err := dataStore.MarkNotificationRead(context.Background(), history[0].ID, base.ID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	history = mustS1fListNotifications(t, dataStore, base.ID, store.DefaultOrganizationID, 100, true)
	if len(history) != 0 {
		t.Fatal("read notification still returned as unread")
	}
}

func TestNextNARScheduleDeadlineUsesRealScheduleDeadline(t *testing.T) {
	now := time.Date(2026, 10, 2, 18, 0, 1, 250000000, time.UTC)
	defs := []narScheduleDefinition{
		{Schedule: nar.WorkerSchedule{ID: "fast", EveryMs: 5000}},
		{Schedule: nar.WorkerSchedule{ID: "cron", Cron: "15 19 * * *"}},
	}
	next, ok := nextNARScheduleDeadline(defs, now)
	if !ok {
		t.Fatal("expected a next schedule deadline")
	}
	want := time.Date(2026, 10, 2, 18, 0, 5, 0, time.UTC)
	if !next.Equal(want) {
		t.Fatalf("next=%s want=%s", next, want)
	}
	if _, ok := nextNARScheduleDeadline(nil, now); ok {
		t.Fatal("empty schedule index must not arm a timer")
	}
}
