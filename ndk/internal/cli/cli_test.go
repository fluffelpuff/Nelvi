package cli

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"nelvi/internal/nar"
	"nelvi/internal/narsource"
)

func call(t *testing.T, args ...string) string {
	t.Helper()
	var output bytes.Buffer
	if err := Run(args, &output); err != nil {
		t.Fatalf("ndk %v: %v", args, err)
	}
	return output.String()
}
func TestProjectLifecycle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "hello")
	call(t, "create", "--id", "org.example.hello", "--name", "Hello & Friends", dir)
	if _, err := os.Stat(filepath.Join(dir, ".vscode", "tasks.json")); err != nil {
		t.Fatal(err)
	}
	tasks, err := os.ReadFile(filepath.Join(dir, ".vscode", "tasks.json"))
	if err != nil || !json.Valid(tasks) || !strings.Contains(string(tasks), "NDK: Preview") || !strings.Contains(string(tasks), "NDK: Doctor") || !strings.Contains(string(tasks), "NDK: Verify Artifact") || !strings.Contains(string(tasks), "NDK: Resolve Service Dependencies") {
		t.Fatalf("missing or invalid NDK VS Code tasks: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".vscode", "extensions.json")); err != nil {
		t.Fatal("missing VS Code extension recommendation", err)
	}
	call(t, "validate", dir)
	if err := Run([]string{"create", dir}, &bytes.Buffer{}); err == nil {
		t.Fatal("create must not overwrite projects")
	}
	call(t, "build", "--source", dir)
	artifact := filepath.Join(dir, "dist", "org.example.hello.napp")
	sourceBytes, sourceDoc, err := narsource.BuildAppBytes(dir)
	if err != nil {
		t.Fatal(err)
	}
	artifactBytes, err := os.ReadFile(artifact)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sourceBytes, artifactBytes) {
		t.Fatal("NDK output differs from canonical Nelvi Core NAR builder")
	}
	if sourceDoc.ID != "org.example.hello" {
		t.Fatal("unexpected source app ID")
	}
	doc, err := nar.ReadFile(artifact)
	if err != nil {
		t.Fatal(err)
	}
	if doc.ID != "org.example.hello" || len(doc.App.Windows) != 1 {
		t.Fatalf("unexpected app document: %+v", doc)
	}
	call(t, "validate", artifact)
	if !strings.Contains(call(t, "inspect", artifact), "org.example.hello") {
		t.Fatal("inspect missing ID")
	}
	priv := filepath.Join(t.TempDir(), "private.key")
	pub := filepath.Join(filepath.Dir(priv), "public.key")
	call(t, "keygen", "--private", priv, "--public", pub)
	orphanPrivate := filepath.Join(t.TempDir(), "must-not-remain.key")
	if err := Run([]string{"keygen", "--private", orphanPrivate, "--public", pub}, &bytes.Buffer{}); err == nil {
		t.Fatal("keygen accepted an existing public key path")
	}
	if _, err := os.Stat(orphanPrivate); !os.IsNotExist(err) {
		t.Fatalf("keygen left a private key behind after public-key creation failed: %v", err)
	}
	if err := Run([]string{"keygen", "--private", priv, "--public", priv}, &bytes.Buffer{}); err == nil {
		t.Fatal("keygen accepted identical private and public key paths")
	}
	if err := Run([]string{"keygen", "--private", priv}, &bytes.Buffer{}); err == nil {
		t.Fatal("keygen overwrote key")
	}
	info, err := os.Stat(priv)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		t.Errorf("private key exposed: %s", info.Mode())
	}
	content, err := os.ReadFile(pub)
	if err != nil {
		t.Fatal(err)
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(content)))
	if err != nil || len(key) != 32 {
		t.Fatalf("invalid public key %v", err)
	}
	if err := Run([]string{"validate", "--require-signature", artifact}, &bytes.Buffer{}); err == nil {
		t.Fatal("validate --require-signature accepted an unsigned artifact")
	}
	call(t, "sign", "--key", priv, "--key-id", "dev-key", artifact)
	verified := call(t, "verify", "--public-key", pub, "--key-id", "dev-key", artifact)
	if !strings.Contains(verified, "Signature: valid (Ed25519)") || !strings.Contains(verified, "Publisher trust: not evaluated") {
		t.Fatalf("verify did not report cryptographic validity and separate trust: %s", verified)
	}
	wrongPrivate := filepath.Join(t.TempDir(), "wrong.key")
	wrongPublic := filepath.Join(filepath.Dir(wrongPrivate), "wrong.pub")
	call(t, "keygen", "--private", wrongPrivate, "--public", wrongPublic)
	if err := Run([]string{"verify", "--public-key", wrongPublic, artifact}, &bytes.Buffer{}); err == nil {
		t.Fatal("verify accepted a valid signature from a different publisher key")
	}
	call(t, "validate", "--require-signature", artifact)
	doc, err = nar.ReadFile(artifact)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Signature == nil || doc.Signature.KeyID != "dev-key" {
		t.Fatal("signature missing")
	}
	call(t, "validate", artifact)
	raw, err := os.ReadFile(artifact)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 0x01
	if err := os.WriteFile(artifact, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Run([]string{"validate", artifact}, &bytes.Buffer{}); err == nil {
		t.Fatal("tampering went undetected")
	}
	if err := Run([]string{"verify", artifact}, &bytes.Buffer{}); err == nil {
		t.Fatal("verify accepted a tampered signed artifact")
	}
}
func TestInvalidProjectAndArtifact(t *testing.T) {
	parent := t.TempDir()
	if err := Run([]string{"create", filepath.Join(parent, "Hello With Spaces")}, &bytes.Buffer{}); err == nil {
		t.Fatal("accepted invalid name")
	}
	file := filepath.Join(parent, "not.napp")
	if err := os.WriteFile(file, []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Run([]string{"validate", file}, &bytes.Buffer{}); err == nil {
		t.Fatal("accepted invalid artifact")
	}
	dir := filepath.Join(parent, "hello")
	call(t, "create", "--id", "org.example.hello", dir)
	escaped := filepath.Join(parent, "outside.nxsh")
	if err := os.WriteFile(escaped, []byte("component Main() {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(dir, "app.json"))
	if err != nil {
		t.Fatal(err)
	}
	content = bytes.Replace(content, []byte(`"ui/main.nxsh"`), []byte(`"../outside.nxsh"`), 1)
	if err := os.WriteFile(filepath.Join(dir, "app.json"), content, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Run([]string{"build", "--source", dir}, &bytes.Buffer{}); err == nil {
		t.Fatal("accepted escaping source path")
	}
}

func TestLLMExportCLI(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Nelvi-LMM-Kit.zip")
	result := call(t, "llm", "export", "--output", path)
	if !strings.Contains(result, "Nelvi 1.0.0 LLM kit:") || !strings.Contains(result, "SHA-256:") {
		t.Fatal("missing CLI export proof", result)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if err := Run([]string{"llm", "export", "--output", path}, &bytes.Buffer{}); err == nil {
		t.Fatal("LLM export overwrote an existing file")
	}
	if err := Run([]string{"llm", "other"}, &bytes.Buffer{}); err == nil {
		t.Fatal("unexpected unsupported LLM command")
	}
}

func TestCreateExplicitRuntimeTargets(t *testing.T) {
	for _, tc := range []struct {
		target string
		guest  bool
	}{
		{"workspace", false}, {"compose", false}, {"compose", true}, {"both", false},
	} {
		dir := filepath.Join(t.TempDir(), "my-app")
		args := []string{"--target", tc.target}
		if tc.guest {
			args = append(args, "--guest-access")
		}
		args = append(args, dir)
		if err := create(args, io.Discard); err != nil {
			t.Fatalf("create %s guest=%v: %v", tc.target, tc.guest, err)
		}
		manifest, err := narsource.ReadAppManifest(dir)
		if err != nil {
			t.Fatal(err)
		}
		if manifest.GuestAccess != tc.guest {
			t.Fatal("guest permission silently changed")
		}
		built, err := narsource.BuildApp(dir)
		if err != nil {
			t.Fatal(err)
		}
		wanted := []string{tc.target}
		if tc.target == "both" {
			wanted = []string{"workspace", "compose"}
		}
		if !reflect.DeepEqual(built.App.Targets, wanted) {
			t.Fatalf("wrong targets: got=%v want=%v", built.App.Targets, wanted)
		}
	}
	for _, args := range [][]string{{"--target", "invalid"}, {"--target", "workspace", "--guest-access"}} {
		if err := create(append(args, filepath.Join(t.TempDir(), "invalid")), io.Discard); err == nil {
			t.Fatalf("invalid create args accepted: %v", args)
		}
	}
}

func TestNServiceProjectLifecycleAcrossSourceRuntimes(t *testing.T) {
	for _, runtimeName := range []string{"go", "node", "python", "php"} {
		t.Run(runtimeName, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "example-service")
			call(t, "create", "--type", "service", "--runtime", runtimeName, "--id", "org.example."+runtimeName, "--name", "Example Service", dir)
			if _, err := os.Stat(filepath.Join(dir, "service.json")); err != nil {
				t.Fatal("missing service.json", err)
			}
			tasks, err := os.ReadFile(filepath.Join(dir, ".vscode", "tasks.json"))
			if err != nil {
				t.Fatal("missing NDK service tasks", err)
			}
			if !json.Valid(tasks) || !strings.Contains(string(tasks), "NDK: Verify Artifact") || !strings.Contains(string(tasks), "NDK: Resolve Dependencies") {
				t.Fatalf("service tasks are missing NDK tooling commands or invalid JSON: %s", tasks)
			}
			if _, err := os.Stat(filepath.Join(dir, "service-artifacts", "README.md")); err != nil {
				t.Fatal("missing service dependency artifact directory", err)
			}
			if runtimeName == "go" {
				writeGoServiceSDKTransferTest(t, dir)
			}
			if err := checkServiceSource(dir, runtimeName); err != nil {
				t.Fatalf("local %s service source check failed: %v", runtimeName, err)
			}
			if runtimeName != "go" {
				runServiceSDKTransferSmoke(t, runtimeName, dir)
			}
			call(t, "validate", dir)
			if doctor := call(t, "doctor", "--source", dir); !strings.Contains(doctor, "format=nelvi.service") {
				t.Fatalf("doctor did not recognize service project: %s", doctor)
			}
			if doctorJSON := call(t, "doctor", "--source", dir, "--json"); !strings.Contains(doctorJSON, `"runtime-toolchain"`) || !strings.Contains(doctorJSON, `"status": "ok"`) {
				t.Fatalf("doctor JSON report is missing service runtime checks: %s", doctorJSON)
			}
			output := call(t, "build", "--source", dir)
			if !strings.Contains(output, "Format: nelvi.service") {
				t.Fatalf("build did not produce service artifact: %s", output)
			}
			artifact := filepath.Join(dir, "dist", "org.example."+runtimeName+nar.ExtensionService)
			if _, err := os.Stat(artifact); err != nil {
				t.Fatal("missing service artifact", err)
			}
			call(t, "validate", artifact)
			doc, err := nar.ReadFile(artifact)
			if err != nil {
				t.Fatal(err)
			}
			if doc.Service == nil || doc.Service.Runtime != runtimeName || doc.Service.Container.APIPort != 7070 {
				t.Fatalf("unexpected generated service contract: %#v", doc.Service)
			}
			if !strings.Contains(call(t, "inspect", artifact), `"runtime": "`+runtimeName+`"`) {
				t.Fatal("inspect omitted runtime")
			}
			if runtimeName == "go" {
				cmd := exec.Command("go", "test", "./...")
				cmd.Dir = dir
				if raw, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("generated Go SDK/template does not compile: %v\n%s", err, raw)
				}
			}
		})
	}
}

func writeGoServiceSDKTransferTest(t *testing.T, project string) {
	t.Helper()
	path := filepath.Join(project, "sdk", "nelvi", "client_test.go")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	body := `package nelvi

import (
    "bytes"
    "context"
    "encoding/json"
    "io"
    "net/http"
    "net/http/httptest"
    "strings"
    "testing"
)

func TestGeneratedFileServiceSDKTransfer(t *testing.T) {
    var uploaded string
    mux := http.NewServeMux()
    mux.HandleFunc("/_nelvi/internal/services/host-call", func(w http.ResponseWriter, r *http.Request) {
        if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer service-token" { http.Error(w, "invalid host-call auth", 401); return }
        var call struct { Method string ` + "`json:\"method\"`" + `; Params map[string]any ` + "`json:\"params\"`" + ` }
        if err := json.NewDecoder(r.Body).Decode(&call); err != nil { t.Error(err); return }
        var result any
        switch call.Method {
        case "files.roots": result = map[string]any{"items": []any{}}
        case "files.list": result = map[string]any{"items": []any{}}
        case "files.upload.create": result = map[string]any{"uploadUrl": "/_nelvi/internal/files/upload", "method": "PUT", "transferToken": "upload-token"}
        case "files.download.create": result = map[string]any{"downloadUrl": "/_nelvi/internal/files/download", "transferToken": "download-token", "file": map[string]any{"id": "file-1"}}
        default: http.Error(w, "unknown method", http.StatusBadRequest); return
        }
        w.Header().Set("Content-Type", "application/json")
        _ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
    })
    mux.HandleFunc("/_nelvi/internal/files/upload", func(w http.ResponseWriter, r *http.Request) {
        if r.Header.Get("Authorization") != "NelviFile upload-token" { http.Error(w, "bad upload token", 401); return }
        raw, err := io.ReadAll(r.Body); if err != nil { http.Error(w, err.Error(), 400); return }
        uploaded = string(raw)
        w.WriteHeader(http.StatusCreated)
        _ = json.NewEncoder(w).Encode(map[string]any{"id": "uploaded-file"})
    })
    mux.HandleFunc("/_nelvi/internal/files/download", func(w http.ResponseWriter, r *http.Request) {
        if r.Header.Get("Authorization") != "NelviFile download-token" { http.Error(w, "bad download token", 401); return }
        _, _ = io.WriteString(w, "downloaded-body")
    })
    server := httptest.NewServer(mux); defer server.Close()
    t.Setenv("NELVI_CORE_URL", server.URL+"/_nelvi/internal/services/host-call")
    t.Setenv("NELVI_FILE_SERVICE_URL", server.URL)
    t.Setenv("NELVI_SERVICE_TOKEN", "service-token")
    client, err := NewClient(); if err != nil { t.Fatal(err) }
    if _, err := client.FileRoots(context.Background()); err != nil { t.Fatal(err) }
    t.Setenv("NELVI_FILE_SERVICE_URL", "")
    withoutFileCapability, err := NewClient(); if err != nil { t.Fatal(err) }
    if _, err := withoutFileCapability.UploadFile(context.Background(), "exports/no.txt", strings.NewReader("x"), 1, "", false); err == nil { t.Fatal("upload did not fail closed without the File Service endpoint") }
    t.Setenv("NELVI_FILE_SERVICE_URL", server.URL)
    client, err = NewClient(); if err != nil { t.Fatal(err) }
    content := "uploaded-body"
    result, err := client.UploadFile(context.Background(), "exports/test.txt", strings.NewReader(content), int64(len(content)), "", false)
    if err != nil { t.Fatal(err) }
    if uploaded != content || result["id"] != "uploaded-file" { t.Fatalf("upload result=%#v body=%q", result, uploaded) }
    var output bytes.Buffer
    file, err := client.DownloadFile(context.Background(), map[string]any{"path": "exports/test.txt"}, 0, &output)
    if err != nil { t.Fatal(err) }
    if output.String() != "downloaded-body" || file["id"] != "file-1" { t.Fatalf("download file=%#v body=%q", file, output.String()) }
}
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func runServiceSDKTransferSmoke(t *testing.T, runtimeName, project string) {
	t.Helper()
	var mu sync.Mutex
	uploaded := ""
	mux := http.NewServeMux()
	mux.HandleFunc("/_nelvi/internal/services/host-call", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer service-token" {
			http.Error(w, "invalid host-call auth", 401)
			return
		}
		var request struct {
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		var result any
		switch request.Method {
		case "files.upload.create":
			result = map[string]any{"uploadUrl": "/_nelvi/internal/files/upload", "method": "PUT", "transferToken": "upload-token"}
		case "files.download.create":
			result = map[string]any{"downloadUrl": "/_nelvi/internal/files/download", "transferToken": "download-token", "file": map[string]any{"id": "file-1"}}
		default:
			http.Error(w, "unsupported host call", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
	})
	mux.HandleFunc("/_nelvi/internal/files/upload", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "NelviFile upload-token" {
			http.Error(w, "invalid upload ticket", 401)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		mu.Lock()
		uploaded = string(body)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "uploaded-file"})
	})
	mux.HandleFunc("/_nelvi/internal/files/download", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "NelviFile download-token" {
			http.Error(w, "invalid download ticket", 401)
			return
		}
		_, _ = io.WriteString(w, "downloaded-body")
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	var testFile, executable string
	var body string
	switch runtimeName {
	case "node":
		testFile = filepath.Join(project, "sdk-transfer-test.mjs")
		body = `import { NelviClient } from "./sdk/nelvi.mjs";
import { PassThrough } from "node:stream";
const client = new NelviClient();
const upload = await client.uploadFile("exports/test.txt", Buffer.from("uploaded-body"), 13);
if (upload.id !== "uploaded-file") throw new Error("upload response mismatch");
const output = new PassThrough(); const chunks = []; output.on("data", chunk => chunks.push(chunk));
const file = await client.downloadFile({path:"exports/test.txt"}, output);
if (file.id !== "file-1" || Buffer.concat(chunks).toString() !== "downloaded-body") throw new Error("download response mismatch");
`
		executable = "node"
	case "python":
		testFile = filepath.Join(project, "sdk_transfer_test.py")
		body = `import io
from sdk.nelvi import NelviClient
client = NelviClient()
upload = client.upload_file("exports/test.txt", io.BytesIO(b"uploaded-body"), 13)
assert upload["id"] == "uploaded-file"
output = io.BytesIO()
file = client.download_file({"path": "exports/test.txt"}, output)
assert file["id"] == "file-1"
assert output.getvalue() == b"downloaded-body"
`
		executable = "python3"
	case "php":
		testFile = filepath.Join(project, "sdk-transfer-test.php")
		body = `<?php
declare(strict_types=1);
require __DIR__ . '/sdk/Nelvi.php';
$client = new NelviClient();
$upload = $client->uploadFile('exports/test.txt', 'uploaded-body');
if (($upload['id'] ?? '') !== 'uploaded-file') throw new RuntimeException('upload response mismatch');
$output = fopen('php://temp', 'w+b');
$file = $client->downloadFile(['path' => 'exports/test.txt'], $output);
rewind($output); $content = stream_get_contents($output);
if (($file['id'] ?? '') !== 'file-1' || $content !== 'downloaded-body') throw new RuntimeException('download response mismatch');
fclose($output);
`
		executable = "php"
	default:
		t.Fatalf("unsupported SDK transfer smoke runtime %s", runtimeName)
	}
	if err := os.WriteFile(testFile, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(executable, filepath.Base(testFile))
	cmd.Dir = project
	cmd.Env = append(os.Environ(),
		"NELVI_CORE_URL="+server.URL+"/_nelvi/internal/services/host-call",
		"NELVI_FILE_SERVICE_URL="+server.URL,
		"NELVI_SERVICE_TOKEN=service-token",
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s SDK File Service transfer smoke failed: %v\\n%s", runtimeName, err, output)
	}
	mu.Lock()
	actual := uploaded
	mu.Unlock()
	if actual != "uploaded-body" {
		t.Fatalf("%s SDK upload body mismatch: %q", runtimeName, actual)
	}
}

func TestNServiceDependencyResolutionUsesCanonicalNARValidation(t *testing.T) {
	root := t.TempDir()
	targetDir := filepath.Join(root, "target-service")
	callerDir := filepath.Join(root, "caller-service")
	call(t, "create", "--type", "service", "--runtime", "go", "--id", "org.example.target", targetDir)
	call(t, "create", "--type", "service", "--runtime", "go", "--id", "org.example.caller", callerDir)

	targetManifest, err := narsource.ReadServiceManifest(targetDir)
	if err != nil {
		t.Fatal(err)
	}
	callerManifest, err := narsource.ReadServiceManifest(callerDir)
	if err != nil {
		t.Fatal(err)
	}
	targetPermission := "org.example.target.invoke"
	callerManifest.Permissions = append(callerManifest.Permissions, "nelvi.services.invoke", targetPermission)
	callerManifest.Service.ServiceDependencies = []nar.ServiceDependency{{ServiceID: "org.example.target", Version: "0.1.0", Methods: []string{"ping"}}}
	writeManifest := func(dir string, value narsource.ServiceManifest) {
		t.Helper()
		raw, err := json.MarshalIndent(value, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "service.json"), append(raw, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeManifest(targetDir, targetManifest)
	writeManifest(callerDir, callerManifest)
	call(t, "build", "--source", targetDir)
	artifactDir := filepath.Join(root, "artifacts")
	if err := os.MkdirAll(artifactDir, 0o755); err != nil {
		t.Fatal(err)
	}
	targetArtifact := filepath.Join(targetDir, "dist", "org.example.target.nservice")
	targetBytes, err := os.ReadFile(targetArtifact)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artifactDir, "target.nservice"), targetBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	output := call(t, "dependencies", "--source", callerDir, "--artifacts", artifactDir)
	if !strings.Contains(output, "RESOLVED org.example.caller -> org.example.target @ 0.1.0") {
		t.Fatalf("dependency was not resolved: %s", output)
	}
	jsonOutput := call(t, "dependencies", "--source", callerDir, "--artifacts", artifactDir, "--json")
	if !strings.Contains(jsonOutput, `"status": "resolved"`) {
		t.Fatalf("dependency JSON report missing resolved state: %s", jsonOutput)
	}

	callerManifest.Service.ServiceDependencies[0].Methods = []string{"not-exposed"}
	writeManifest(callerDir, callerManifest)
	if err := Run([]string{"dependencies", "--source", callerDir, "--artifacts", artifactDir}, &bytes.Buffer{}); err == nil {
		t.Fatal("dependency resolver accepted an API method not exposed by the target")
	}
	callerManifest.Service.ServiceDependencies[0].Methods = []string{"ping"}
	callerManifest.Service.ServiceDependencies[0].Version = "9.9.9"
	writeManifest(callerDir, callerManifest)
	if err := Run([]string{"dependencies", "--source", callerDir, "--artifacts", artifactDir}, &bytes.Buffer{}); err == nil {
		t.Fatal("dependency resolver accepted a missing exact service version")
	}
	callerManifest.Service.ServiceDependencies[0].Version = ""
	writeManifest(callerDir, callerManifest)
	second := filepath.Join(artifactDir, "target-copy.nservice")
	if err := os.WriteFile(second, targetBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Run([]string{"dependencies", "--source", callerDir, "--artifacts", artifactDir}, &bytes.Buffer{}); err == nil {
		t.Fatal("dependency resolver silently chose between duplicate candidate artifacts")
	}
}

func TestNServiceSDKExposesExistingFileServiceContract(t *testing.T) {
	for _, marker := range []string{"files.roots", "files.list", "files.stat", "files.folder.create", "files.upload.create", "files.download.create", "files.versions.list", "files.versions.restore", "NELVI_FILE_SERVICE_URL", "nelvi.files.use"} {
		if !strings.Contains(goServiceSDK+nodeServiceSDK+pythonServiceSDK+phpServiceSDK+serviceProjectReadme("test", "go", "org.example.test"), marker) {
			t.Fatalf("generated service SDK/documentation is missing File Service contract marker %q", marker)
		}
	}
}

func TestNServiceProjectRejectsUnsupportedTemplateRuntimeAndPreview(t *testing.T) {
	parent := t.TempDir()
	if err := Run([]string{"create", "--type", "service", "--runtime", "binary", filepath.Join(parent, "binary-service")}, &bytes.Buffer{}); err == nil {
		t.Fatal("binary template should require a manually supplied executable")
	}
	serviceDir := filepath.Join(parent, "go-service")
	call(t, "create", "--type", "service", "--runtime", "go", serviceDir)
	if err := Run([]string{"dev", "--source", serviceDir, "--preview"}, &bytes.Buffer{}); err == nil {
		t.Fatal("service project must not be sent to the app UI preview")
	}
	if err := Run([]string{"build", "--source", serviceDir, "--output", filepath.Join(parent, "wrong.napp")}, &bytes.Buffer{}); err == nil {
		t.Fatal("service project accepted .napp output")
	}
}
