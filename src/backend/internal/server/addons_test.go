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

func writePHPAddonBundle(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "addon-test")
	codeDir := filepath.Join(dir, "addons", "echo")
	if err := os.MkdirAll(codeDir, 0700); err != nil {
		t.Fatal(err)
	}
	manifest := `{
  "manifestVersion":"nelvi.bundle/1","id":"example.addontest","name":"Addon Test","version":"1.0.0",
  "requires":{"coreModel":"1","protocol":"nelvi/1"},
  "permissions":[{"id":"example.addontest.run","label":"Run"}],
  "addons":[{"id":"example.addontest.backend","name":"Backend","runtime":"php","protocol":"nelvi.addon/1","entry":"addons/echo/main.php","timeoutMs":3000,"memoryMb":64}],
  "commands":[{"id":"example.addontest.echo","version":"1.0.0","label":"Echo","permission":"example.addontest.run","execution":"addon","addon":"example.addontest.backend","idempotent":true,"input":{"fields":[{"id":"message","label":"Message","type":"string","required":true}]},"output":{"fields":[{"id":"message","label":"Message","type":"string","required":true},{"id":"runtime","label":"Runtime","type":"string","required":true}]},"emits":["example.addontest.echoed"]}],
  "events":[{"id":"example.addontest.echoed","version":"1.0.0","label":"Echoed","permission":"example.addontest.run","payload":{"fields":[{"id":"message","label":"Message","type":"string","required":true},{"id":"runtime","label":"Runtime","type":"string","required":true}]}}]
}`
	if err := os.WriteFile(filepath.Join(dir, "nelvi-bundle.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	php := `<?php $r=json_decode(trim(fgets(STDIN)),true,32,JSON_THROW_ON_ERROR); echo json_encode(["protocol"=>"nelvi.addon/1","type"=>"result","requestId"=>$r["requestId"],"result"=>["message"=>$r["input"]["message"],"runtime"=>"php"]],JSON_THROW_ON_ERROR),"\n";`
	if err := os.WriteFile(filepath.Join(codeDir, "main.php"), []byte(php), 0600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestAddonCommandExecutesThroughPHPAndReplaysIdempotently(t *testing.T) {
	if _, err := os.Stat("/usr/bin/php"); err != nil {
		t.Skip("php unavailable")
	}
	dataStore := testStore(t)
	bundleRoot := writePHPAddonBundle(t)
	s, err := newTestServer(t, config.Config{BundleDir: bundleRoot, DataDir: t.TempDir(), EventReplayCapacity: 32, CommandAuditRetention: 100, AddonPHPBinary: "/usr/bin/php", AddonDefaultTimeout: 5 * time.Second, AddonDefaultMemoryMB: 64, AddonMaxConcurrent: 2, AddonAuditRetention: 100}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	admin := mustListUsers(t, dataStore)[0]
	rawParams, _ := json.Marshal(map[string]any{"command": "example.addontest.echo", "input": map[string]any{"message": "hello"}})
	rc := &requestContext{Context: context.Background(), server: s, client: &client{clientName: "test/1", clientInfo: protocol.ClientInfo{Name: "test", Version: "1", Kind: "web"}}, request: protocol.Request{ID: "req-addon-1", Method: "commands.execute", Params: rawParams}, traceID: "trace-addon", startedAt: time.Now().UTC()}
	meta := store.MutationMeta{Scope: admin.ID, Key: "addon-key-1", Operation: "commands.execute", Fingerprint: "addon-fp-1", IdempotencyTTL: time.Hour}
	response := s.executeRegisteredCommand(rc, admin, "example.addontest.echo", map[string]any{"message": "hello"}, meta)
	if !response.OK {
		t.Fatalf("addon command failed: %#v", response)
	}
	result := response.Result.(map[string]any)
	if result["message"] != "hello" || result["runtime"] != "php" {
		t.Fatalf("unexpected result %#v", result)
	}
	if mustS1fCommandAuditCount(t, dataStore) != 1 || mustS1fAddonAuditCount(t, dataStore) != 1 {
		t.Fatalf("audit counts command=%d addon=%d", mustS1fCommandAuditCount(t, dataStore), mustS1fAddonAuditCount(t, dataStore))
	}
	response = s.executeRegisteredCommand(rc, admin, "example.addontest.echo", map[string]any{"message": "hello"}, meta)
	if !response.OK {
		t.Fatalf("replay failed: %#v", response)
	}
	if mustS1fCommandAuditCount(t, dataStore) != 1 || mustS1fAddonAuditCount(t, dataStore) != 1 {
		t.Fatalf("replay executed addon again command=%d addon=%d", mustS1fCommandAuditCount(t, dataStore), mustS1fAddonAuditCount(t, dataStore))
	}
}
