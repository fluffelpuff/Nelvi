package addonruntime

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nelvi/internal/coremodel"
)

func TestPHPAddonInvocationAndHostCall(t *testing.T) {
	if _, err := os.Stat("/usr/bin/php"); err != nil {
		t.Skip("php unavailable")
	}
	root := t.TempDir()
	addonDir := filepath.Join(root, "addons", "echo")
	if err := os.MkdirAll(addonDir, 0o700); err != nil {
		t.Fatal(err)
	}
	code := `<?php
$invoke = json_decode(trim(fgets(STDIN)), true);
$call = ["protocol"=>"nelvi.addon/1","type"=>"host.call","id"=>"c1","method"=>"network.request","params"=>["url"=>"https://example.test/ping","method"=>"GET"]];
echo json_encode($call), "\n"; flush();
$host = json_decode(trim(fgets(STDIN)), true);
$result = ["echo"=>$invoke["input"]["message"],"hostStatus"=>$host["result"]["status"],"secretEnv"=>getenv("NELVI_SECRETS_MASTER_KEY"),"socketAvailable"=>function_exists("fsockopen")];
echo json_encode(["protocol"=>"nelvi.addon/1","type"=>"result","requestId"=>$invoke["requestId"],"result"=>$result]), "\n";
`
	if err := os.WriteFile(filepath.Join(addonDir, "main.php"), []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NELVI_SECRETS_MASTER_KEY", "must-not-leak")
	runner := New(Config{PHPBinary: "/usr/bin/php", TempDir: t.TempDir(), DefaultTimeout: 5 * time.Second, MaxConcurrent: 2})
	res, err := runner.Invoke(context.Background(), Invocation{BundleRoot: root, Addon: coremodel.AddonDefinition{ID: "example.echo.backend", Name: "Echo", Runtime: "php", Protocol: Protocol, Entry: "addons/echo/main.php", TimeoutMs: 3000, MemoryMB: 64}, CommandID: "example.echo.run", RequestID: "req-1", Input: map[string]any{"message": "hello"}}, func(ctx context.Context, method string, params map[string]any) (any, error) {
		return map[string]any{"status": 204}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	value, ok := res.Value.(map[string]any)
	if !ok {
		t.Fatalf("unexpected result %#v", res.Value)
	}
	if value["echo"] != "hello" || value["hostStatus"] != float64(204) {
		t.Fatalf("bad result %#v", value)
	}
	if value["secretEnv"] != false {
		t.Fatalf("host environment leaked: %#v", value["secretEnv"])
	}
	if value["socketAvailable"] != false {
		t.Fatalf("direct socket function remained available: %#v", value["socketAvailable"])
	}
}

func TestSandboxRejectsSymlink(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "addons", "bad")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "main.php")); err != nil {
		t.Fatal(err)
	}
	runner := New(Config{PHPBinary: "/usr/bin/php", TempDir: t.TempDir()})
	_, err := runner.Invoke(context.Background(), Invocation{BundleRoot: root, Addon: coremodel.AddonDefinition{ID: "example.bad.addon", Name: "Bad", Runtime: "php", Protocol: Protocol, Entry: "addons/bad/main.php"}}, nil)
	if err == nil {
		t.Fatal("symlink entry accepted")
	}
}

func TestRunnerCreatesConfiguredTempRoot(t *testing.T) {
	if _, err := os.Stat("/usr/bin/php"); err != nil {
		t.Skip("php unavailable")
	}
	root := t.TempDir()
	addonDir := filepath.Join(root, "addons", "echo")
	if err := os.MkdirAll(addonDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(addonDir, "main.php"), []byte(`<?php $r=json_decode(trim(fgets(STDIN)),true); echo json_encode(["protocol"=>"nelvi.addon/1","type"=>"result","requestId"=>$r["requestId"],"result"=>["ok"=>true]]),"\n";`), 0o600); err != nil {
		t.Fatal(err)
	}
	tempRoot := filepath.Join(t.TempDir(), "mounted-tmp", "nelvi-addons")
	runner := New(Config{PHPBinary: "/usr/bin/php", TempDir: tempRoot, DefaultTimeout: 5 * time.Second, MaxConcurrent: 1})
	if _, err := runner.Invoke(context.Background(), Invocation{BundleRoot: root, Addon: coremodel.AddonDefinition{ID: "example.echo.backend", Name: "Echo", Runtime: "php", Protocol: Protocol, Entry: "addons/echo/main.php", MemoryMB: 64}, CommandID: "example.echo.run", RequestID: "req-temp-root"}, nil); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(tempRoot)
	if err != nil {
		t.Fatalf("configured temp root was not created: %v", err)
	}
	if !info.IsDir() {
		t.Fatal("configured temp root is not a directory")
	}
}
