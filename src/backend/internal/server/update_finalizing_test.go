package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nelvi/internal/buildinfo"
	"nelvi/internal/config"
	"nelvi/internal/jobqueue"
	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/store"
)

func TestFinalizingTargetsInstalledDerivedImages(t *testing.T) {
	ref := func(c string) string { return "nelvi-native-build:" + strings.Repeat(c, 64) }
	base := "sha256:" + strings.Repeat("a", 64)
	records := []narstore.NativeImageRecord{{Reference: ref("1"), Status: "ready", BaseImageID: base}, {Reference: ref("2"), Status: "ready", BaseImageID: "old"}}
	refs := []narstore.NativeImageReference{{Reference: ref("2"), InstallationID: "second"}, {Reference: ref("1"), InstallationID: "first"}, {Reference: ref("2"), InstallationID: "duplicate"}, {Reference: ref("3"), Rollback: true}, {Reference: ref("4"), Pending: true}, {Reference: "external-image"}}
	tasks, err := finalizingTargets(records, refs, base, false)
	if err != nil || len(tasks) != 2 || tasks[0].Reference != ref("1") || !tasks[0].Done || tasks[1].Reference != ref("2") || tasks[1].Done {
		t.Fatalf("unexpected inventory: %+v %v", tasks, err)
	}
	missing := append(refs, narstore.NativeImageReference{Reference: ref("5")})
	if _, err = finalizingTargets(records, missing, base, false); err == nil {
		t.Fatal("missing current approval accepted")
	}
	if deferred, err := finalizingTargets(records, missing, "", true); err != nil || len(deferred) != 3 {
		t.Fatalf("a deferred Native Runtime refresh must not require approvals: %+v %v", deferred, err)
	}
}

func TestFinalizingEmptyInventoryIsPersistentlyCompleted(t *testing.T) {
	s, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), EventReplayCapacity: 32}, testStore(t))
	if err != nil {
		t.Fatal(err)
	}
	st := pendingCoreUpdate{ID: "12345678-1234-4234-8234-123456789abc", TargetRelease: runningReleaseArtifact(), Finalization: &updateFinalization{Release: buildinfo.Version}}
	if err := s.writePendingUpdate(st); err != nil {
		t.Fatal(err)
	}
	s.updateTick()
	result, err := s.readPendingUpdate()
	if err != nil || !result.Completed || result.Finalization == nil || !result.Finalization.Planned || len(result.Finalization.Tasks) != 0 {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestFinalizingNativeUpdatePlan(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	calls := 0
	ready := false
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/v1/native-runtime/update" || r.Header.Get("Authorization") != "Bearer "+token {
			t.Errorf("unexpected native update request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if !ready {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, `{"status":"current","sessionRecordVersion":1}`)
	}))
	defer endpoint.Close()
	s := &Server{cfg: config.Config{ServiceControllerURL: endpoint.URL, ServiceControllerToken: token}}
	ctx := context.Background()
	plan := []byte(fmt.Sprintf(`{"schema":"nelvi.host-runtime-plan/v1","instance":"test","release":%q,"nativeRuntimeContract":"nelvi.native-runtime/v2"}`, runningReleaseArtifact()))
	if err := s.checkNativeUpdatePlan(ctx, plan); err == nil || calls != 1 {
		t.Fatalf("unavailable manager: %v, %d", err, calls)
	}
	ready = true
	if err := s.checkNativeUpdatePlan(ctx, plan); err != nil || calls != 2 {
		t.Fatalf("verified manager: %v, %d", err, calls)
	}
	if err := s.checkNativeUpdatePlan(ctx, []byte(`{"schema":"nelvi.host-runtime-plan/v1","instance":"test","nativeRuntimeDisabled":true}`)); err != nil || calls != 2 {
		t.Fatalf("disabled native runtime: %v, %d", err, calls)
	}
	if err := s.checkNativeUpdatePlan(ctx, []byte(`{}`)); err == nil || calls != 2 {
		t.Fatalf("invalid host plan: %v, %d", err, calls)
	}
}

func TestFinalizingWorkerWaitsForDurableJobBinding(t *testing.T) {
	for _, apk := range []bool{false, true} {
		t.Run(fmt.Sprintf("apk=%t", apk), func(t *testing.T) {
			s := &Server{cfg: config.Config{DataDir: t.TempDir()}}
			in := finalizingIntent{OperationID: "test-operation", Reference: "test-reference", ProviderID: "test-provider", APK: apk}
			task := finalizingTask{Reference: in.Reference}
			f := &updateFinalization{Release: buildinfo.Version, Planned: true}
			if apk {
				task.APK = &nar.NativeAPKPublication{ProviderID: in.ProviderID}
			} else {
				in.Base = "sha256:" + strings.Repeat("a", 64)
				f.Base, f.ProviderID = in.Base, in.ProviderID
			}
			f.Tasks = []finalizingTask{task}
			marker := pendingCoreUpdate{ID: in.OperationID, TargetRelease: runningReleaseArtifact(), Finalization: f}
			if err := s.writePendingUpdate(marker); err != nil {
				t.Fatal(err)
			}
			job := store.WorkerJob{ID: "test-job", Type: finalizingJobType}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			_, err := s.awaitFinalizingJobBinding(ctx, job, in)
			cancel()
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("unbound job returned before durable binding: %v", err)
			}
			ctx, cancel = context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			result := make(chan error, 1)
			go func() {
				_, err := s.awaitFinalizingJobBinding(ctx, job, in)
				result <- err
			}()
			select {
			case err := <-result:
				t.Fatalf("worker returned before binding: %v", err)
			case <-time.After(30 * time.Millisecond):
			}
			f.Tasks[0].JobID = job.ID
			if err := s.writePendingUpdate(marker); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-result:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("worker did not observe durable binding")
			}
			foreign := job
			foreign.ID = "foreign-job"
			if _, err := s.awaitFinalizingJobBinding(ctx, foreign, in); err == nil {
				t.Fatal("foreign job acquired binding")
			}
			marker.Completed = true
			if err := s.writePendingUpdate(marker); err != nil {
				t.Fatal(err)
			}
			if _, err := s.awaitFinalizingJobBinding(ctx, job, in); err == nil {
				t.Fatal("completed update authorized a job")
			}
		})
	}
}

type finalizingQueueFixture struct {
	jobqueue.Queue
	enqueueErr error
	keys       []string
	job        store.WorkerJob
	retried    []string
}

func (q *finalizingQueueFixture) Enqueue(_ context.Context, _ store.EnqueueJobInput, meta store.MutationMeta) (store.WorkerJob, bool, error) {
	q.keys = append(q.keys, meta.Key)
	return q.job, false, q.enqueueErr
}

func (q *finalizingQueueFixture) Get(_ context.Context, id string) (store.WorkerJob, bool, error) {
	return q.job, q.job.ID == id, nil
}

func (q *finalizingQueueFixture) Retry(_ context.Context, id string) (store.WorkerJob, error) {
	q.retried = append(q.retried, id)
	return store.WorkerJob{ID: id, State: store.JobQueued}, nil
}

func TestFinalizingEnqueueFailureKeepsExactIntent(t *testing.T) {
	s, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), EventReplayCapacity: 32}, testStore(t))
	if err != nil {
		t.Fatal(err)
	}
	st := pendingCoreUpdate{ID: "12345678-1234-4234-8234-123456789abc", TargetRelease: runningReleaseArtifact(), Finalization: &updateFinalization{Release: buildinfo.Version, Planned: true, Tasks: []finalizingTask{{Reference: "test-reference"}}}}
	q := &finalizingQueueFixture{Queue: s.jobs, enqueueErr: errors.New("temporary queue failure")}
	s.jobs = q
	if err := s.writePendingUpdate(st); err != nil {
		t.Fatal(err)
	}
	s.updateTick()
	saved, err := s.readPendingUpdate()
	if err != nil || saved.Completed || saved.Finalization.Error != "" || saved.Finalization.Tasks[0].JobID != "" {
		t.Fatalf("temporary error poisoned update: %+v, %v", saved, err)
	}
	q.enqueueErr = nil
	q.job.ID = "durable-job"
	s.updateTick()
	saved, err = s.readPendingUpdate()
	if err != nil || saved.Finalization.Error != "" || saved.Finalization.Tasks[0].JobID != q.job.ID || len(q.keys) != 2 || q.keys[0] != q.keys[1] {
		t.Fatalf("enqueue did not recover exact intent: %+v, %v", saved, err)
	}

	q.enqueueErr = store.ErrIdempotencyConflict
	if err := s.writePendingUpdate(st); err != nil {
		t.Fatal(err)
	}
	s.updateTick()
	saved, err = s.readPendingUpdate()
	if err != nil || saved.Finalization.Error != "FINALIZING_ENQUEUE_IDENTITY_CONFLICT" {
		t.Fatalf("integrity conflict not preserved: %+v, %v", saved, err)
	}
}

func TestFinalizingProviderRecoveryReplaysOnlyBoundJob(t *testing.T) {
	s, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), EventReplayCapacity: 32, NativeInstalledProviderEnabled: true, RuntimeProviderTimeout: time.Minute}, testStore(t))
	if err != nil {
		t.Fatal(err)
	}
	local := runtimeprovider.NewLocal()
	s.runtime = local
	base := "sha256:" + strings.Repeat("a", 64)
	intent := finalizingIntent{OperationID: "12345678-1234-4234-8234-123456789abc", Reference: "test-ref", Base: base, ProviderID: "provider"}
	payload, err := json.Marshal(intent)
	if err != nil {
		t.Fatal(err)
	}
	q := &finalizingQueueFixture{Queue: s.jobs, job: store.WorkerJob{ID: "job", Type: finalizingJobType, OwnerID: finalizingOwner, OrganizationID: store.DefaultOrganizationID, Payload: payload, State: store.JobFailed, ErrorCode: finalizingProviderPending}}
	s.jobs = q
	st := pendingCoreUpdate{ID: intent.OperationID, TargetRelease: runningReleaseArtifact(), Finalization: &updateFinalization{Release: buildinfo.Version, Planned: true, ProviderID: intent.ProviderID, Base: base, Tasks: []finalizingTask{{Reference: intent.Reference, JobID: q.job.ID}}}}
	if err := s.writePendingUpdate(st); err != nil {
		t.Fatal(err)
	}
	s.updateTick()
	if saved, err := s.readPendingUpdate(); err != nil || saved.Finalization.Error != "" || len(q.retried) != 0 {
		t.Fatalf("unavailable provider must leave the job pending: %+v, %v", saved, err)
	}
	provider := runtimeprovider.Provider{ID: intent.ProviderID, NodeID: "node", Kind: "native-linux", Version: buildinfo.Version, Endpoint: "http://provider", Capabilities: []string{runtimeprovider.NativeImageBuildCapability}, Metadata: map[string]any{"nativeRuntimeImageId": base}}
	if _, err := local.RegisterProvider(context.Background(), provider); err != nil {
		t.Fatal(err)
	}
	s.updateTick()
	if len(q.retried) != 1 || q.retried[0] != q.job.ID {
		t.Fatalf("bound job not retried: %v", q.retried)
	}
	provider.Metadata["nativeRuntimeImageId"] = "sha256:" + strings.Repeat("b", 64)
	if _, err := local.RegisterProvider(context.Background(), provider); err != nil {
		t.Fatal(err)
	}
	s.updateTick()
	saved, err := s.readPendingUpdate()
	if err != nil || saved.Finalization.Error != "FINALIZING_PROVIDER_IDENTITY_CHANGED" || len(q.retried) != 1 {
		t.Fatalf("changed provider was not rejected: %+v, %v", saved, err)
	}
}

// A recorded failure stays until the host hands the same update over again with
// a higher attempt; the replayed work must not collide with the failed job.
func TestFinalizingFailureCanBeHandedOverAgain(t *testing.T) {
	s, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), EventReplayCapacity: 32}, testStore(t))
	if err != nil {
		t.Fatal(err)
	}
	marker := pendingCoreUpdate{ID: "12345678-1234-4234-8234-123456789abc", TargetRelease: runningReleaseArtifact()}
	if err := s.writePendingUpdate(marker); err != nil {
		t.Fatal(err)
	}
	packages := s.narStore
	s.narStore = nil
	s.updateTick()
	s.narStore = packages
	s.updateTick()
	if got, err := s.readPendingUpdate(); err != nil || got.Completed || got.Finalization.Error != "FINALIZING_DEPENDENCY_UNAVAILABLE" {
		t.Fatalf("failure not kept: %+v %v", got, err)
	}
	marker.Attempt = 1
	if err := s.writePendingUpdate(marker); err != nil {
		t.Fatal(err)
	}
	s.updateTick()
	if got, err := s.readPendingUpdate(); err != nil || !got.Completed || got.Attempt != 1 {
		t.Fatalf("handover did not finish: %+v %v", got, err)
	}

	q := &finalizingQueueFixture{Queue: s.jobs, job: store.WorkerJob{ID: "job"}}
	s.jobs = q
	for attempt := range 2 {
		st := pendingCoreUpdate{ID: marker.ID, TargetRelease: marker.TargetRelease, Attempt: attempt, Finalization: &updateFinalization{Release: buildinfo.Version, Planned: true, Tasks: []finalizingTask{{Reference: "test-reference"}}}}
		if err := s.writePendingUpdate(st); err != nil {
			t.Fatal(err)
		}
		s.updateTick()
	}
	if len(q.keys) != 2 || q.keys[0] == q.keys[1] {
		t.Fatalf("a new attempt must enqueue a new job: %v", q.keys)
	}
}
