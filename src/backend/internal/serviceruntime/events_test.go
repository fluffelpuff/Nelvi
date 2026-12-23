package serviceruntime

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"nelvi/internal/nar"
	"nelvi/internal/servicecontroller"
	"nelvi/internal/store"
)

type watchedController struct {
	fakeContainerController
	lists   atomic.Int32
	changes chan struct{}
}

func (c *watchedController) List(context.Context) ([]servicecontroller.ServiceStatus, error) {
	c.lists.Add(1)
	return nil, nil
}

func (c *watchedController) WaitForChange(ctx context.Context, cursor string) (servicecontroller.ChangeNotice, error) {
	if cursor == "" {
		return servicecontroller.ChangeNotice{Cursor: "1", Changed: true}, nil
	}
	select {
	case <-c.changes:
		return servicecontroller.ChangeNotice{Cursor: "2", Changed: true}, nil
	case <-ctx.Done():
		return servicecontroller.ChangeNotice{}, ctx.Err()
	}
}

func run(t *testing.T, m *Manager) {
	t.Helper()
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		m.Run(stop)
		close(done)
	}()
	t.Cleanup(func() {
		close(stop)
		<-done
	})
}

func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRunListsContainersOnlyAfterChanges(t *testing.T) {
	ns, repo := testDependencies(t)
	controller := &watchedController{changes: make(chan struct{})}
	run(t, New(Config{Controller: controller}, ns, repo, nil, nil))
	waitFor(t, "initial synchronization", func() bool { return controller.lists.Load() > 0 })
	time.Sleep(time.Second)
	idle := controller.lists.Load()
	time.Sleep(3 * time.Second)
	if got := controller.lists.Load(); got != idle {
		t.Fatalf("idle runtime listed containers %d more times", got-idle)
	}
	controller.changes <- struct{}{}
	waitFor(t, "synchronization after a container event", func() bool { return controller.lists.Load() > idle })
}

func TestStateAndPackageChangesReconcileWithoutExplicitWake(t *testing.T) {
	ns, repo := testDependencies(t)
	m := New(Config{allowLegacyCallback: true}, ns, repo, &fakeExecutor{}, nil)
	run(t, m)
	inst := installServiceBundle(t, ns, nar.ServiceSpec{Runtime: "php", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "never", CallbackTimeoutMs: 1000})
	waitFor(t, "definition of the installed package", func() bool { return len(m.Status().Definitions) == 1 })
	if _, err := repo.AssignOrganizationBundle(context.Background(), store.DefaultOrganizationID, inst.ID, inst.BundleID, true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "instance of the assigned organization", func() bool { return len(m.Status().Instances) == 1 })
}
