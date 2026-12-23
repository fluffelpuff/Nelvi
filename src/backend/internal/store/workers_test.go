package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestWorkerLeasePreventsPrematureRecoveryAndExpires(t *testing.T) {
	s, _, err := Open(filepath.Join(t.TempDir(), "data"), "admin", "very-secure-password")
	if err != nil {
		t.Fatal(err)
	}
	admin := mustListUsers(t, s)[0]
	job, _, err := s.EnqueueJob(context.Background(), EnqueueJobInput{Type: "command", OwnerID: admin.ID, CommandID: "test", Payload: map[string]any{}, MaxAttempts: 2}, MutationMeta{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	claimed, ok, err := s.ClaimNextJobLease(context.Background(), now, "worker-a", time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim ok=%v err=%v", ok, err)
	}
	if claimed.ID != job.ID || claimed.LeaseOwner != "worker-a" || !claimed.LeaseExpiresAt.After(now) {
		t.Fatalf("bad lease %#v", claimed)
	}
	recovered, err := s.RecoverExpiredWorkerJobs(context.Background(), now.Add(30*time.Second))
	if err != nil || recovered != 0 {
		t.Fatalf("premature recovery=%d err=%v", recovered, err)
	}
	recovered, err = s.RecoverExpiredWorkerJobs(context.Background(), now.Add(2*time.Minute))
	if err != nil || recovered != 1 {
		t.Fatalf("expired recovery=%d err=%v", recovered, err)
	}
	current, _ := mustS1fWorkerJob(t, s, job.ID)
	if current.State != JobRetry || current.LeaseOwner != "" || !current.LeaseExpiresAt.IsZero() {
		t.Fatalf("bad recovered job %#v", current)
	}
}

func TestWorkerLeaseOwnerRequiredForMutation(t *testing.T) {
	s, _, err := Open(filepath.Join(t.TempDir(), "data"), "admin", "very-secure-password")
	if err != nil {
		t.Fatal(err)
	}
	admin := mustListUsers(t, s)[0]
	job, _, err := s.EnqueueJob(context.Background(), EnqueueJobInput{Type: "command", OwnerID: admin.ID, CommandID: "test", Payload: map[string]any{}, MaxAttempts: 1}, MutationMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.ClaimNextJobLease(context.Background(), time.Now().UTC(), "worker-a", time.Minute); err != nil || !ok {
		t.Fatalf("claim ok=%v err=%v", ok, err)
	}
	if _, err := s.CompleteJobLease(context.Background(), job.ID, "worker-b", map[string]any{"ok": true}); !errors.Is(err, ErrJobLeaseConflict) {
		t.Fatalf("expected lease conflict, got %v", err)
	}
	if _, err := s.RenewJobLease(context.Background(), job.ID, "worker-a", time.Now().UTC(), time.Minute); err != nil {
		t.Fatalf("renew: %v", err)
	}
	if _, err := s.CompleteJobLease(context.Background(), job.ID, "worker-a", map[string]any{"ok": true}); err != nil {
		t.Fatalf("complete: %v", err)
	}
}

func TestRemoveTerminalWorkerJobs(t *testing.T) {
	dir := t.TempDir()
	s, _, err := Open(dir, "admin", "very-secure-password")
	if err != nil {
		t.Fatal(err)
	}
	owner := mustListUsers(t, s)[0].ID
	const org = "organization-a"
	const other = "organization-b"
	meta := MutationMeta{OrganizationID: org, Scope: owner + ":" + org, Key: "native-install:test", Operation: "native.image.install", Fingerprint: "test", IdempotencyTTL: time.Hour}
	nativeInput := EnqueueJobInput{OrganizationID: org, Type: "native-image-install", OwnerID: owner, Payload: map[string]string{"artifact": "pinned"}, MaxAttempts: 2}
	dead, _, err := s.EnqueueJob(context.Background(), nativeInput, meta)
	if err != nil {
		t.Fatal(err)
	}
	claim := func(id string) {
		t.Helper()
		if _, ok, e := s.ClaimJobLease(context.Background(), id, time.Now().Add(time.Minute), "worker", time.Minute); e != nil || !ok {
			t.Fatalf("claim %s: %v %v", id, ok, e)
		}
	}
	for i := 0; i < 2; i++ {
		claim(dead.ID)
		dead, err = s.FailJobLease(context.Background(), dead.ID, "worker", "503", "provider unavailable", true, time.Second, time.Second)
		if err != nil {
			t.Fatal(err)
		}
	}
	if dead.State != JobDead || !JobCanRemove(dead) || !JobCanRetry(dead) || JobCanCancel(dead) {
		t.Fatalf("unexpected dead job: %#v", dead)
	}
	makeJob := func(scope string) WorkerJob {
		t.Helper()
		j, _, e := s.EnqueueJob(context.Background(), EnqueueJobInput{OrganizationID: scope, Type: "command", OwnerID: owner, MaxAttempts: 2}, MutationMeta{})
		if e != nil {
			t.Fatal(e)
		}
		return j
	}
	queued := makeJob(org)
	running := makeJob(org)
	claim(running.ID)
	retrying := makeJob(org)
	claim(retrying.ID)
	if _, err = s.FailJobLease(context.Background(), retrying.ID, "worker", "503", "retry", true, time.Second, time.Second); err != nil {
		t.Fatal(err)
	}
	cancelled := makeJob(org)
	if _, err = s.RequestJobCancel(context.Background(), cancelled.ID); err != nil {
		t.Fatal(err)
	}
	failed := makeJob(org)
	claim(failed.ID)
	if _, err = s.FailJobLease(context.Background(), failed.ID, "worker", "FAILED", "failed", false, time.Second, time.Second); err != nil {
		t.Fatal(err)
	}
	finished := makeJob(org)
	claim(finished.ID)
	if _, err = s.CompleteJobLease(context.Background(), finished.ID, "worker", map[string]bool{"ok": true}); err != nil {
		t.Fatal(err)
	}
	foreign := makeJob(other)
	if _, err = s.RequestJobCancel(context.Background(), foreign.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.AppendBundleAudit(context.Background(), "test", nil, BundleAuditContext{OrganizationID: org, UserID: owner}); err != nil {
		t.Fatal(err)
	}
	for _, j := range []WorkerJob{queued, running, retrying} {
		if _, e := s.RemoveTerminalWorkerJobs(context.Background(), org, j.ID, false); !errors.Is(e, ErrJobStateConflict) {
			t.Fatalf("active job removed: %v", e)
		}
	}
	if _, e := s.RemoveTerminalWorkerJobs(context.Background(), org, foreign.ID, false); !errors.Is(e, ErrJobNotFound) {
		t.Fatalf("foreign job visible: %v", e)
	}
	if _, e := s.RemoveTerminalWorkerJobs(context.Background(), "", "", true); e == nil {
		t.Fatal("unscoped bulk allowed")
	}
	if _, e := s.RemoveTerminalWorkerJobs(context.Background(), org, "", false); e == nil {
		t.Fatal("empty selector allowed")
	}
	removed, err := s.RemoveTerminalWorkerJobs(context.Background(), org, dead.ID, false)
	if err != nil || len(removed) != 1 || removed[0].ID != dead.ID {
		t.Fatalf("single remove: %#v %v", removed, err)
	}
	if _, e := s.RetryJob(context.Background(), dead.ID); !errors.Is(e, ErrJobNotFound) {
		t.Fatalf("deleted job retried: %v", e)
	}
	fresh, replayed, err := s.EnqueueJob(context.Background(), nativeInput, meta)
	if err != nil || replayed || fresh.ID == dead.ID {
		t.Fatalf("new native attempt blocked: %v %v %v", fresh.ID, replayed, err)
	}
	removed, err = s.RemoveTerminalWorkerJobs(context.Background(), org, "", true)
	if err != nil || len(removed) != 3 {
		t.Fatalf("bulk remove: %#v %v", removed, err)
	}
	if len(mustS1fListBundleAudit(t, s, 10)) != 1 {
		t.Fatal("audit removed")
	}
	s, _, err = Open(dir, "admin", "very-secure-password")
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range []WorkerJob{dead, cancelled, failed, finished} {
		if _, ok := mustS1fWorkerJob(t, s, j.ID); ok {
			t.Fatalf("removed job persisted: %s", j.ID)
		}
	}
	for _, j := range []WorkerJob{queued, running, retrying, foreign, fresh} {
		if _, ok := mustS1fWorkerJob(t, s, j.ID); !ok {
			t.Fatalf("unrelated job lost: %s", j.ID)
		}
	}
}

func TestRemoveTerminalWorkerJobRacesRetry(t *testing.T) {
	s, _, err := Open(t.TempDir(), "admin", "very-secure-password")
	if err != nil {
		t.Fatal(err)
	}
	j, _, err := s.EnqueueJob(context.Background(), EnqueueJobInput{OrganizationID: "org", OwnerID: mustListUsers(t, s)[0].ID, Type: "command"}, MutationMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.RequestJobCancel(context.Background(), j.ID); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	removed := make(chan error, 1)
	retried := make(chan error, 1)
	go func() {
		<-start
		_, e := s.RemoveTerminalWorkerJobs(context.Background(), "org", j.ID, false)
		removed <- e
	}()
	go func() { <-start; _, e := s.RetryJob(context.Background(), j.ID); retried <- e }()
	close(start)
	r, d := <-removed, <-retried
	if r == nil {
		if !errors.Is(d, ErrJobNotFound) {
			t.Fatalf("retry after remove: %v", d)
		}
	} else if d == nil {
		if !errors.Is(r, ErrJobStateConflict) {
			t.Fatalf("remove after retry: %v", r)
		}
	} else {
		t.Fatalf("neither mutation succeeded: %v %v", r, d)
	}
}
