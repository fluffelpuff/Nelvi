package workerruntime

import (
	"context"
	"os/exec"
	"testing"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/store"
)

func TestPHPExecutorRunsWorkerProgressHostAndResult(t *testing.T) {
	if _, err := exec.LookPath("php"); err != nil {
		t.Skip("php CLI is unavailable")
	}
	code := `<?php
$req = json_decode(trim(fgets(STDIN)), true);
echo json_encode(["protocol"=>"nelvi.worker/1","type"=>"progress","progress"=>["percent"=>25,"phase"=>"prepare","message"=>"started"]]) . "\n";
echo json_encode(["protocol"=>"nelvi.worker/1","type"=>"host.call","id"=>"1","method"=>"data.set","params"=>["key"=>"last","value"=>$req["input"]["value"]]]) . "\n";
$host = json_decode(trim(fgets(STDIN)), true);
echo json_encode(["protocol"=>"nelvi.worker/1","type"=>"result","result"=>["value"=>$req["input"]["value"],"host"=>$host["result"]]]) . "\n";
?>`
	doc := nar.NewDocument(nar.FormatApp, "com.example.worker", "1.0.0", "Worker App")
	doc.Resources = []nar.Resource{
		nar.NewResource("ui.main", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test")),
		nar.NewResource("worker.run", "php", "application/x-httpd-php", []byte(code)),
	}
	worker := nar.WorkerDefinition{ID: "run", Runtime: "php", Entry: "worker.run", Idempotent: true, TimeoutMs: 5000, Retry: nar.RetryPolicy{MaxAttempts: 2, Strategy: "fixed"}}
	doc.App = &nar.AppSpec{Windows: []nar.WindowDefinition{{ID: "main", Title: "Worker", UI: "ui.main", Initial: true, Singleton: true}}, Workers: []nar.WorkerDefinition{worker}}
	if err := doc.Validate(); err != nil {
		t.Fatal(err)
	}
	executor := NewPHPExecutor(PHPConfig{Binary: "php", TempDir: t.TempDir(), DefaultMemory: 64, MaxConcurrent: 1})
	hostCalled := false
	progressCalled := false
	result, execErr := executor.Invoke(context.Background(), Invocation{
		Job:       store.WorkerJob{ID: "job-1", OwnerID: "user-1", OrganizationID: "org-1", Attempts: 1, MaxAttempts: 2},
		Component: narstore.ResolvedComponent{BundleID: "com.example.bundle", Component: narstore.Component{ID: doc.ID, Kind: "app", SHA256: "deadbeef"}, Document: doc},
		Worker:    worker,
		Input:     map[string]any{"value": "hello"},
	}, func(_ context.Context, _ Invocation, method string, params map[string]any) (any, error) {
		hostCalled = true
		if method != "data.set" || params["key"] != "last" || params["value"] != "hello" {
			t.Fatalf("unexpected host call %s %#v", method, params)
		}
		return map[string]any{"revision": float64(1)}, nil
	}, func(progress store.JobProgress) {
		progressCalled = true
		if progress.Percent != 25 || progress.Phase != "prepare" {
			t.Fatalf("unexpected progress %#v", progress)
		}
	})
	if execErr != nil {
		t.Fatal(execErr)
	}
	if !hostCalled || !progressCalled {
		t.Fatalf("host=%v progress=%v", hostCalled, progressCalled)
	}
	out, ok := result.(map[string]any)
	if !ok || out["value"] != "hello" {
		t.Fatalf("unexpected result %#v", result)
	}
}

func TestPHPExecutorCarriesRetryableWorkerError(t *testing.T) {
	if _, err := exec.LookPath("php"); err != nil {
		t.Skip("php CLI is unavailable")
	}
	code := `<?php
$req = json_decode(trim(fgets(STDIN)), true);
echo json_encode(["protocol"=>"nelvi.worker/1","type"=>"result","error"=>["code"=>"REMOTE_BUSY","message"=>"try again","retryable"=>true]]) . "\n";
?>`
	doc := nar.NewDocument(nar.FormatAddon, "com.example.worker.error", "1.0.0", "Worker Error")
	doc.Resources = []nar.Resource{
		nar.NewResource("addon.main", "php", "application/x-httpd-php", []byte(`<?php echo "ready\n";`)),
		nar.NewResource("worker.run", "php", "application/x-httpd-php", []byte(code)),
	}
	worker := nar.WorkerDefinition{ID: "run", Runtime: "php", Entry: "worker.run", Idempotent: true, Retry: nar.RetryPolicy{MaxAttempts: 3, Strategy: "exponential"}}
	doc.Addon = &nar.AddonSpec{Runtime: "php", Entry: "addon.main", Protocol: "nelvi.naddon/1", Workers: []nar.WorkerDefinition{worker}}
	if err := doc.Validate(); err != nil {
		t.Fatal(err)
	}
	executor := NewPHPExecutor(PHPConfig{Binary: "php", TempDir: t.TempDir()})
	_, got := executor.Invoke(context.Background(), Invocation{Job: store.WorkerJob{ID: "job-2", OwnerID: "system:test"}, Component: narstore.ResolvedComponent{BundleID: "bundle", Component: narstore.Component{ID: doc.ID, Kind: "addon"}, Document: doc}, Worker: worker}, nil, nil)
	if got == nil || got.Code != "REMOTE_BUSY" || !got.Retryable {
		t.Fatalf("unexpected execution error %#v", got)
	}
}
