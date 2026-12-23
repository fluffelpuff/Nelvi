package serviceruntime

import (
	"context"
	"os/exec"
	"testing"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
)

func TestPHPExecutorRunsCallbackAndHostBridge(t *testing.T) {
	if _, err := exec.LookPath("php"); err != nil {
		t.Skip("php CLI is unavailable")
	}
	code := `<?php
$req = json_decode(trim(fgets(STDIN)), true);
echo json_encode(["protocol"=>"nelvi.service/1","type"=>"host.call","id"=>"1","method"=>"data.set","params"=>["key"=>"status","value"=>$req["callback"]]]) . "\n";
$host = json_decode(trim(fgets(STDIN)), true);
echo json_encode(["protocol"=>"nelvi.service/1","type"=>"result","result"=>["callback"=>$req["callback"],"host"=>$host["result"]]]) . "\n";
?>`
	doc := nar.NewDocument(nar.FormatService, "com.example.php", "1.0.0", "PHP Service")
	doc.Resources = []nar.Resource{nar.NewResource("service.main", "php", "application/x-httpd-php", []byte(code))}
	doc.Service = &nar.ServiceSpec{Runtime: "php", Entry: "service.main", Scope: "installation", Start: "manual", Restart: "never", CallbackTimeoutMs: 2000}
	if err := doc.Validate(); err != nil {
		t.Fatal(err)
	}
	executor := NewPHPExecutor(PHPConfig{Binary: "php", TempDir: t.TempDir(), DefaultMemory: 64, MaxConcurrent: 1})
	called := false
	result, err := executor.Invoke(context.Background(), Invocation{
		Instance: Instance{ID: "service:com.example.php", ServiceID: doc.ID, BundleID: "com.example.bundle", Runtime: "php", Scope: "installation"},
		Service:  narstore.ResolvedComponent{Document: doc, BundleID: "com.example.bundle", BundleVersion: "1.0.0"},
		Callback: "onStart", Reason: "start",
	}, func(_ context.Context, _ Instance, method string, params map[string]any) (any, error) {
		called = true
		if method != "data.set" || params["key"] != "status" || params["value"] != "onStart" {
			t.Fatalf("unexpected host call: %s %#v", method, params)
		}
		return map[string]any{"revision": float64(1)}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("PHP callback did not use host bridge")
	}
	out, ok := result.(map[string]any)
	if !ok || out["callback"] != "onStart" {
		t.Fatalf("unexpected PHP result: %#v", result)
	}
}
