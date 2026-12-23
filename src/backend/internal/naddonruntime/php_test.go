package naddonruntime

import (
	"context"
	"os/exec"
	"testing"
	"time"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
)

func TestPHPExecutorRunsNARAddonOperationAndHostBridge(t *testing.T) {
	php, err := exec.LookPath("php")
	if err != nil {
		t.Skip("php CLI unavailable")
	}
	code := `<?php
$r=json_decode(trim(fgets(STDIN)),true,64,JSON_THROW_ON_ERROR);
echo json_encode(['protocol'=>'nelvi.naddon/1','type'=>'host.call','id'=>'c1','method'=>'data.set','params'=>['key'=>'seen','value'=>$r['input']]],JSON_THROW_ON_ERROR),"\n";
$host=json_decode(trim(fgets(STDIN)),true,64,JSON_THROW_ON_ERROR);
echo json_encode(['protocol'=>'nelvi.naddon/1','type'=>'result','result'=>['handler'=>$r['handler'],'host'=>$host['result']]],JSON_THROW_ON_ERROR),"\n";`
	doc := nar.NewDocument(nar.FormatAddon, "com.example.test.addon", "1.0.0", "Test Addon")
	doc.Resources = []nar.Resource{nar.NewResource("addon.main", "php", "application/x-httpd-php", []byte(code))}
	doc.Addon = &nar.AddonSpec{Runtime: "php", Entry: "addon.main", Protocol: Protocol, MemoryMB: 64, TimeoutMs: 5000, Commands: []nar.AddonCommand{{ID: "run", Handler: "run"}}}
	if err := doc.Validate(); err != nil {
		t.Fatal(err)
	}
	resolved := narstore.ResolvedComponent{BundleID: "com.example.bundle", Component: narstore.Component{ID: doc.ID, Kind: "addon", Format: nar.FormatAddon, Version: doc.Version}, Document: doc}
	executor := NewPHPExecutor(PHPConfig{Binary: php, TempDir: t.TempDir(), DefaultTimeout: 5 * time.Second, DefaultMemory: 64, MaxConcurrent: 1})
	result, err := executor.Invoke(context.Background(), Invocation{Addon: resolved, Kind: "command", OperationID: "run", Handler: "run", RequestID: "req1", Input: map[string]any{"x": "y"}}, func(ctx context.Context, inv Invocation, method string, params map[string]any) (any, error) {
		if method != "data.set" || params["key"] != "seen" {
			t.Fatalf("unexpected host call %s %#v", method, params)
		}
		return map[string]any{"ok": true}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	out, ok := result.(map[string]any)
	if !ok || out["handler"] != "run" {
		t.Fatalf("unexpected result %#v", result)
	}
}
