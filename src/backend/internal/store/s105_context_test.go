package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"nelvi/internal/lockservice"
)

func TestS105CancelledOperationsDoNotMutate(t *testing.T) {
	db, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	live := context.Background()
	initial, _, err := db.EnqueueJob(live, EnqueueJobInput{Type: "context.test", OwnerID: "system:test"}, MutationMeta{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(live)
	cancel()
	operations := map[string]func(context.Context) error{
		"setting": func(c context.Context) error {
			_, e := db.SetSetting(c, SettingScopeSystem, "", "contexttest", "value", "test")
			return e
		},
		"folder": func(c context.Context) error {
			_, e := db.CreateFolder(c, FileCreateInput{Name: "cancelled", Path: "/cancelled", ParentPath: "/", Scope: FileScopeSystem})
			return e
		},
		"identity": func(c context.Context) error {
			_, e := db.CreateUser(c, "cancelled", "Cancelled", "user", "Password123!")
			return e
		},
		"compose": func(c context.Context) error {
			_, e := db.CreateComposeSite(c, DefaultOrganizationID, "Cancelled", "cancelled")
			return e
		},
		"claim": func(c context.Context) error {
			_, _, e := db.ClaimJobLease(c, initial.ID, time.Now().UTC(), "worker", time.Minute)
			return e
		},
		"cancelJob": func(c context.Context) error { _, e := db.RequestJobCancel(c, initial.ID); return e },
	}
	for name, op := range operations {
		t.Run(name, func(t *testing.T) {
			if e := op(ctx); !errors.Is(e, context.Canceled) {
				t.Fatalf("cancelled operation: %v", e)
			}
		})
	}
	if _, found, e := db.Setting(live, SettingScopeSystem, "", "contexttest", "value"); e != nil || found {
		t.Fatalf("setting mutated: %v %v", found, e)
	}
	if _, found, e := db.FileByPath(live, "/cancelled"); e != nil || found {
		t.Fatalf("file mutated: %v %v", found, e)
	}
	if _, found, e := db.UserByUsername(live, "cancelled"); e != nil || found {
		t.Fatalf("user mutated: %v %v", found, e)
	}
	job, found, e := db.WorkerJob(live, initial.ID)
	if e != nil || !found || job.State != JobQueued || job.CancelRequested {
		t.Fatalf("job mutated: %+v %v", job, e)
	}
}

func TestS105LostGuardPreventsCommitAcrossStore(t *testing.T) {
	db, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	live := context.Background()
	job, _, err := db.EnqueueJob(live, EnqueueJobInput{Type: "context.test", OwnerID: "system:test"}, MutationMeta{})
	if err != nil {
		t.Fatal(err)
	}
	lost := errors.New("S105 guard lost")
	ops := map[string]func(context.Context) error{
		"settings": func(c context.Context) error {
			_, e := db.SetSetting(c, SettingScopeSystem, "", "contexttest", "value", "test")
			return e
		},
		"file": func(c context.Context) error {
			_, e := db.CreateFolder(c, FileCreateInput{Name: "lost", Path: "/lost", ParentPath: "/", Scope: FileScopeSystem})
			return e
		},
		"claim": func(c context.Context) error {
			_, _, e := db.ClaimJobLease(c, job.ID, time.Now().UTC(), "worker", time.Minute)
			return e
		},
	}
	for name, op := range ops {
		t.Run(name, func(t *testing.T) {
			g := lockservice.NewGuard(live, func() {}, time.Hour, func(context.Context) error { return lost })
			defer g.Release()
			if e := op(g.Context()); !errors.Is(e, lost) {
				t.Fatalf("guard failure: %v", e)
			}
		})
	}
	if _, found, e := db.Setting(live, SettingScopeSystem, "", "contexttest", "value"); e != nil || found {
		t.Fatalf("setting mutated: %v %v", found, e)
	}
	if _, found, e := db.FileByPath(live, "/lost"); e != nil || found {
		t.Fatalf("file mutated: %v %v", found, e)
	}
	current, found, e := db.WorkerJob(live, job.ID)
	if e != nil || !found || current.State != JobQueued {
		t.Fatalf("job mutated: %+v %v", current, e)
	}
}

func TestS105LocalLockWaitRespectsCallerDeadline(t *testing.T) {
	db, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.mu.AcquireWrite(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer db.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = db.SetSetting(ctx, SettingScopeSystem, "", "contexttest", "value", true)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline ignored: %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("caller deadline did not bound lock acquisition")
	}
}
