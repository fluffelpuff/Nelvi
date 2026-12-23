package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

func writeWorkerBundle(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "worker-test")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{
  "manifestVersion":"nelvi.bundle/1","id":"example.worker","name":"Worker Test","version":"1.0.0",
  "requires":{"coreModel":"1","protocol":"nelvi/1"},
  "permissions":[{"id":"example.worker.read","label":"Read"},{"id":"example.worker.write","label":"Write"}],
  "entities":[{"id":"example.worker.item","version":"1.0.0","label":"Item","pluralLabel":"Items","permissions":{"read":"example.worker.read","create":"example.worker.write","update":"example.worker.write","delete":"example.worker.write"},"fields":[{"id":"name","label":"Name","type":"string","required":true}]}],
  "commands":[{"id":"example.worker.create","version":"1.0.0","label":"Create async","permission":"example.worker.write","execution":"worker","idempotent":true,"priority":10,"timeoutMs":5000,"retry":{"maxAttempts":3,"strategy":"exponential"},"input":{"fields":[{"id":"name","label":"Name","type":"string","required":true}]},"output":{"additionalProperties":true},"handler":{"kind":"entity.create","entityType":"example.worker.item"}}]
}`
	if err := os.WriteFile(filepath.Join(dir, "nelvi-bundle.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestWorkerCommandQueuesAndExecutesPersistently(t *testing.T) {
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{
		BundleDir: writeWorkerBundle(t), DataDir: t.TempDir(), EventReplayCapacity: 32,
		CommandAuditRetention: 100, WorkerConcurrency: 1, WorkerPollInterval: 5 * time.Millisecond,
		WorkerDefaultTimeout: 5 * time.Second, WorkerBaseBackoff: 5 * time.Millisecond, WorkerMaxBackoff: 50 * time.Millisecond,
		WorkerJobRetention: time.Hour,
	}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	admin := mustListUsers(t, dataStore)[0]
	params, _ := json.Marshal(map[string]any{"command": "example.worker.create", "input": map[string]any{"name": "queued"}})
	rc := &requestContext{Context: context.Background(), server: s, client: &client{clientName: "test/1", clientInfo: protocol.ClientInfo{Name: "test", Version: "1", Kind: "web"}}, request: protocol.Request{ID: "req-worker-1", Method: "commands.execute", Params: params, IdempotencyKey: "enqueue-worker-1"}, traceID: "trace-worker", startedAt: time.Now().UTC()}
	meta, metaErr := s.mutationMeta(rc.request, admin)
	if metaErr != nil {
		t.Fatalf("mutation meta: %#v", metaErr)
	}
	response := s.executeRegisteredCommand(rc, admin, "example.worker.create", map[string]any{"name": "queued"}, meta)
	if !response.OK {
		t.Fatalf("enqueue failed: %#v", response)
	}
	outer, ok := response.Result.(map[string]any)
	if !ok {
		t.Fatalf("unexpected result %#v", response.Result)
	}
	jobMap, ok := outer["job"].(JobView)
	if !ok {
		t.Fatalf("missing job %#v", outer)
	}
	jobID := jobMap.ID
	if jobID == "" {
		t.Fatalf("missing job id %#v", jobMap)
	}

	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { s.workers.Run(stop); close(done) }()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		job, _ := mustS1fWorkerJob(t, dataStore, jobID)
		if job.State == store.JobSuccess {
			if got := mustS1fEntityCounts(t, dataStore)["example.worker.item"]; got != 1 {
				t.Fatalf("entity count=%d", got)
			}
			if mustS1fCommandAuditCount(t, dataStore) != 1 {
				t.Fatalf("command audit=%d", mustS1fCommandAuditCount(t, dataStore))
			}
			close(stop)
			<-done
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(stop)
	<-done
	job, _ := mustS1fWorkerJob(t, dataStore, jobID)
	t.Fatalf("worker job did not succeed: %#v", job)
}

func TestWorkerEnqueueIdempotencyReturnsSameJob(t *testing.T) {
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: writeWorkerBundle(t), DataDir: t.TempDir(), EventReplayCapacity: 32, WorkerJobRetention: time.Hour}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	admin := mustListUsers(t, dataStore)[0]
	params, _ := json.Marshal(map[string]any{"command": "example.worker.create", "input": map[string]any{"name": "same"}})
	request := protocol.Request{ID: "req-worker-idem", Method: "commands.execute", Params: params, IdempotencyKey: "worker-enqueue-key"}
	rc := &requestContext{Context: context.Background(), server: s, client: &client{clientName: "test", clientInfo: protocol.ClientInfo{Name: "test", Version: "1", Kind: "web"}}, request: request, traceID: "trace", startedAt: time.Now().UTC()}
	meta, _ := s.mutationMeta(request, admin)
	first := s.executeRegisteredCommand(rc, admin, "example.worker.create", map[string]any{"name": "same"}, meta)
	second := s.executeRegisteredCommand(rc, admin, "example.worker.create", map[string]any{"name": "same"}, meta)
	if !first.OK || !second.OK {
		t.Fatalf("enqueue failed first=%#v second=%#v", first, second)
	}
	firstID := resultObject(t, first.Result)["job"].(map[string]any)["id"]
	secondID := resultObject(t, second.Result)["job"].(map[string]any)["id"]
	if firstID != secondID {
		t.Fatalf("idempotency created two jobs: %v != %v", firstID, secondID)
	}
	if mustS1fWorkerCounts(t, dataStore)["total"] != 1 {
		t.Fatalf("job count=%d", mustS1fWorkerCounts(t, dataStore)["total"])
	}
}

func TestTerminalJobRemovalAPI(t *testing.T) {
	data := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), DataDir: t.TempDir(), EventReplayCapacity: 32}, data)
	if err != nil {
		t.Fatal(err)
	}
	admin, ok := mustContextualUserRead(t, data, mustListUsers(t, data)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("missing admin context")
	}
	makeJob := func(org string) store.WorkerJob {
		t.Helper()
		j, _, e := s.jobs.Enqueue(context.Background(), store.EnqueueJobInput{OrganizationID: org, OwnerID: admin.ID, Type: "command"}, store.MutationMeta{})
		if e != nil {
			t.Fatal(e)
		}
		return j
	}
	dead := makeJob(admin.OrganizationID)
	if _, err = s.jobs.Cancel(context.Background(), dead.ID); err != nil {
		t.Fatal(err)
	}
	active := makeJob(admin.OrganizationID)
	foreign := makeJob("other-org")
	if _, err = s.jobs.Cancel(context.Background(), foreign.ID); err != nil {
		t.Fatal(err)
	}
	call := func(user store.PublicUser, app, method string, params any) protocol.Response {
		t.Helper()
		raw, e := json.Marshal(params)
		if e != nil {
			t.Fatal(e)
		}
		req := protocol.Request{ID: "remove-test", Method: method, Params: raw}
		if app != "" {
			req.Context = &protocol.ClientContext{AppID: app}
		}
		rc := &requestContext{Context: context.Background(), server: s, request: req}
		if denied := s.authorizeAppContext(context.Background(), req, user); denied != nil {
			return *denied
		}
		result, handled := s.dispatchWorkers(rc, user)
		if !handled {
			t.Fatal("not handled")
		}
		return result.response
	}
	member, err := data.CreateUser(context.Background(), "job-member", "Job Member", "user", "Password123!")
	if err != nil {
		t.Fatal(err)
	}
	member, ok = mustContextualUserRead(t, data, member.ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("member missing")
	}
	if result := call(member, "", "jobs.remove", map[string]string{"id": dead.ID}); result.OK {
		t.Fatal("non-manager removed job")
	}
	if result := call(admin, "nelvi.admin-center", "jobs.remove", map[string]string{"id": active.ID}); result.OK || result.Error.Code != "JOB_STATE_CONFLICT" {
		t.Fatalf("active job result %#v", result)
	}
	if result := call(admin, "nelvi.admin-center", "jobs.remove", map[string]string{"id": foreign.ID}); result.OK || result.Error.Code != "JOB_NOT_FOUND" {
		t.Fatalf("foreign job result %#v", result)
	}
	if result := call(admin, "nelvi.admin-center", "jobs.remove", map[string]string{"id": dead.ID}); !result.OK {
		t.Fatalf("remove failed %#v", result)
	}
	if result := call(admin, "nelvi.admin-center", "jobs.get", map[string]string{"id": dead.ID}); result.OK || result.Error.Code != "JOB_NOT_FOUND" {
		t.Fatalf("removed job still visible %#v", result)
	}
	second := makeJob(admin.OrganizationID)
	if _, err = s.jobs.Cancel(context.Background(), second.ID); err != nil {
		t.Fatal(err)
	}
	if result := call(admin, "nelvi.admin-center", "jobs.clear-terminal", map[string]any{}); !result.OK || result.Result.(map[string]any)["removed"] != 1 {
		t.Fatalf("bulk result %#v", result)
	}
	for _, id := range []string{active.ID, foreign.ID} {
		if _, ok := mustS1fGet(t, s.jobs, id); !ok {
			t.Fatalf("unrelated job removed: %s", id)
		}
	}
}
