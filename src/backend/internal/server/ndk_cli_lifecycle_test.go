package server

import "context"

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

// This integration gate compiles and executes the actual standalone NDK CLI,
// not just narsource.BuildApp. It is opt-in for CI because building the nested
// Go module on every normal backend unit-test run would increase latency.
// Run: NELVI_NDK_INTEGRATION=1 go test -C src/backend ./internal/server -run TestNDKBuiltArtifactCompleteLifecycle -count=1
func TestNDKBuiltArtifactCompleteLifecycle(t *testing.T) {
	if os.Getenv("NELVI_NDK_INTEGRATION") != "1" {
		t.Skip("enable NELVI_NDK_INTEGRATION=1 for the standalone NDK/Core integration gate")
	}
	root, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "ndk")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	compile := exec.Command("go", "-C", filepath.Join(root, "ndk"), "build", "-o", binary, "./cmd/ndk")
	compile.Env = append(os.Environ(), "GOWORK=off")
	if output, err := compile.CombinedOutput(); err != nil {
		t.Fatalf("build NDK CLI: %v\n%s", err, output)
	}
	runNDK := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(binary, args...)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("ndk %s: %v\n%s", strings.Join(args, " "), err, output)
		}
		return string(output)
	}
	const appID = "org.example.cli.integration"
	project := filepath.Join(t.TempDir(), "integration")
	runNDK("create", "--id", appID, "--name", "CLI Integration", project)
	outputPath := filepath.Join(project, "dist", appID+".napp")
	makeArtifact := func(version string) ([]byte, string) {
		t.Helper()
		manifestPath := filepath.Join(project, "app.json")
		manifestRaw, err := os.ReadFile(manifestPath)
		if err != nil {
			t.Fatal(err)
		}
		var manifest map[string]any
		if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
			t.Fatal(err)
		}
		manifest["version"] = version
		updated, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(manifestPath, updated, 0o600); err != nil {
			t.Fatal(err)
		}
		runNDK("validate", project)
		runNDK("build", "--source", project, "--output", outputPath)
		runNDK("validate", outputPath)
		if !strings.Contains(runNDK("inspect", outputPath), appID) {
			t.Fatal("NDK inspection did not identify the built package")
		}
		raw, err := os.ReadFile(outputPath)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := nar.Decode(raw)
		if err != nil || doc.ID != appID || doc.Version != version {
			t.Fatalf("invalid NDK-built NAR: %v %#v", err, doc)
		}
		sha := sha256.Sum256(raw)
		return raw, hex.EncodeToString(sha[:])
	}

	data := testStore(t)
	s, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), EventReplayCapacity: 32}, data)
	if err != nil {
		t.Fatal(err)
	}
	admin, ok := mustContextualUserRead(t, data, mustListUsers(t, data)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("technical admin unavailable")
	}
	upload := func(raw []byte, sha string) string {
		t.Helper()
		blob, err := s.fileBlobs.Put(bytes.NewReader(raw), int64(nar.MaxArtifactBytes))
		if err != nil {
			t.Fatal(err)
		}
		filename := appID + "-" + sha[:12] + ".napp"
		file, err := data.CreateFile(context.Background(), store.FileCreateInput{
			Kind: store.FileKindFile, Name: filename, Path: "/" + filename, ParentPath: "/", Scope: store.FileScopeTemp,
			OrganizationID: admin.OrganizationID, OwnerID: admin.ID, OwnerUsername: admin.Username,
			Size: blob.Size, SHA256: blob.SHA256, BlobKey: blob.BlobKey,
		})
		if err != nil {
			t.Fatal(err)
		}
		return file.ID
	}
	expectOK := func(method string, params map[string]any) protocol.Response {
		t.Helper()
		response := dispatchNARTest(t, s, admin, method, params)
		if !response.OK {
			t.Fatalf("%s: %+v", method, response.Error)
		}
		return response
	}
	rawV1, shaV1 := makeArtifact("0.1.0")
	fileV1 := upload(rawV1, shaV1)
	inspectV1 := expectOK("nar.artifacts.inspect", map[string]any{"fileId": fileV1}).Result.(map[string]any)
	if inspectV1["operation"] != "install" || inspectV1["currentSha256"] != "" || inspectV1["canInstall"] != true {
		t.Fatalf("new package must be installable: %#v", inspectV1)
	}
	expectOK("nar.artifacts.install", map[string]any{"fileId": fileV1, "expectedSha256": shaV1, "expectedCurrentSha256": ""})
	if !mustOrganizationBundleAllowedRead(t, data, admin.OrganizationID, appID) {
		t.Fatal("install did not grant package to the operator's organization")
	}
	if _, err := s.appCatalog(context.Background(), admin); err != nil {
		t.Fatalf("NDK application not available in launch catalog: %v", err)
	}
	component, err := s.narStore.AppComponent(appID, true)
	if err != nil || component.Document.App == nil {
		t.Fatalf("NDK package is not launchable: %v", err)
	}
	// The real NDK-produced UI must be available through the shell-only RPC.
	getAppResource := func() bool {
		return testAppResourceRPC(t, s, admin, "apps.resources.get", appID, "ui.main").OK
	}
	if !getAppResource() {
		t.Fatal("NDK-built app UI cannot be loaded over WebSocket")
	}
	rawV2, shaV2 := makeArtifact("0.2.0")
	fileV2 := upload(rawV2, shaV2)
	previewV2 := expectOK("nar.artifacts.inspect", map[string]any{"fileId": fileV2}).Result.(map[string]any)
	if previewV2["operation"] != "update" || previewV2["currentSha256"] != shaV1 || previewV2["currentVersion"] != "0.1.0" {
		t.Fatalf("NDK update preview incorrect: %#v", previewV2)
	}
	expectOK("nar.artifacts.install", map[string]any{"fileId": fileV2, "expectedSha256": shaV2, "expectedCurrentSha256": shaV1})
	installed, exists, err := s.narStore.Get(appID)
	if err != nil || !exists || installed.Version != "0.2.0" || installed.RollbackVersion != "0.1.0" {
		t.Fatalf("update and rollback metadata: %+v %v", installed, err)
	}
	// A stale inspection must never downgrade the now-upgraded package.
	stale := dispatchNARTest(t, s, admin, "nar.artifacts.install", map[string]any{"fileId": fileV1, "expectedSha256": shaV1, "expectedCurrentSha256": ""})
	if stale.OK || stale.Error == nil || stale.Error.Code != "NAR_INSTALLATION_CHANGED" {
		t.Fatalf("stale NDK installation was not rejected: %#v", stale)
	}
	expectOK("nar.installations.disable", map[string]any{"id": appID})
	if getAppResource() {
		t.Fatal("disabled NDK app resource still accessible")
	}
	expectOK("nar.installations.enable", map[string]any{"id": appID})
	if !getAppResource() {
		t.Fatal("enabled NDK app resource unavailable")
	}
	expectOK("nar.installations.rollback", map[string]any{"id": appID})
	rolledBack, _, err := s.narStore.Get(appID)
	if err != nil || rolledBack.Version != "0.1.0" {
		t.Fatalf("NDK rollback failed: %+v %v", rolledBack, err)
	}
	expectOK("nar.installations.uninstall", map[string]any{"id": appID, "deleteArtifacts": true})
	if mustOrganizationBundleAllowedRead(t, data, admin.OrganizationID, appID) || getAppResource() {
		t.Fatal("uninstalled NDK app retained access or organization grant")
	}
}
