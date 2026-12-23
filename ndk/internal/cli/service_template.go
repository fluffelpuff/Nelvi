package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"nelvi/internal/nar"
	"nelvi/internal/narsource"
)

func createServiceProject(dir, id, name, publisher, runtime string, out io.Writer) error {
	if runtime != "go" && runtime != "node" && runtime != "python" && runtime != "php" {
		return errors.New("service project templates currently support go, node, python and php; use runtime binary for manually packaged executables")
	}
	if _, err := os.Lstat(dir); err == nil {
		return fmt.Errorf("destination already exists: %s", dir)
	} else if !os.IsNotExist(err) {
		return err
	}
	modulePath := "example.com/nelvi/" + strings.ReplaceAll(strings.ToLower(filepath.Base(dir)), "-", "_")
	manifest, files := serviceProjectTemplate(id, name, publisher, runtime, modulePath)
	body, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	files["service.json"] = append(body, '\n')
	files["README.md"] = []byte(serviceProjectReadme(name, runtime, id))
	files[".gitignore"] = []byte("dist/\nservice-artifacts/*.nservice\npublisher.key\n*.private.key\n")
	files["service-artifacts/README.md"] = []byte("Place required dependency .nservice artifacts here for `ndk dependencies` and `ndk dev --artifacts`. Keep publisher private keys outside this directory.\n")
	files[".vscode/tasks.json"] = []byte(fmt.Sprintf(`{"version":"2.0.0","tasks":[{"label":"NDK: Build Service","type":"process","command":"ndk","args":["build"],"group":"build","problemMatcher":[]},{"label":"NDK: Validate Service","type":"process","command":"ndk","args":["validate","."],"problemMatcher":[]},{"label":"NDK: Verify Artifact","type":"process","command":"ndk","args":["verify","dist/%s.nservice"],"problemMatcher":[]},{"label":"NDK: Resolve Dependencies","type":"process","command":"ndk","args":["dependencies","--source",".","--artifacts","service-artifacts"],"problemMatcher":[]},{"label":"NDK: Doctor","type":"process","command":"ndk","args":["doctor"],"problemMatcher":[]}]}`+"\n", id))
	files[".vscode/extensions.json"] = []byte(`{"recommendations":["nelvi.nelvi-ndk"]}` + "\n")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	success := false
	defer func() {
		if !success {
			_ = os.RemoveAll(dir)
		}
	}()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, content, 0o644); err != nil {
			return err
		}
	}
	if _, err := narsource.BuildService(dir); err != nil {
		return fmt.Errorf("generated service template is invalid: %w", err)
	}
	success = true
	_, _ = fmt.Fprintf(out, "Created %s (%s, runtime=%s)\nNext: cd %s && ndk build\n", dir, id, runtime, dir)
	return nil
}

func serviceProjectTemplate(id, name, publisher, runtime, modulePath string) (narsource.ServiceManifest, map[string][]byte) {
	permission := id + ".invoke"
	manifest := narsource.ServiceManifest{
		Schema: narsource.ServiceSourceSchema, ID: id, Name: name, Version: "0.1.0",
		Publisher: publisher, Description: "Container service created with Nelvi NDK",
		Permissions: []string{permission},
		Service: nar.ServiceSpec{
			Execution: "container", Runtime: runtime, Entry: "service.main",
			Scope: "organization", Start: "automatic", Restart: "always",
			MemoryMB: 128, CPUMillis: 500, PIDsLimit: 64,
			APIMethods:    []nar.ServiceAPIMethod{{ID: "ping", Permission: permission}},
			Configuration: []nar.ServiceConfigField{{Key: "environment", Type: "string", Description: "Deployment environment label", Default: "development"}},
			Container: &nar.ServiceContainerSpec{
				Protocol: "nelvi.service/1", NetworkPolicy: "core-only", APIPort: 7070,
				Healthcheck: &nar.ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3},
			},
		},
	}
	files := map[string][]byte{}
	switch runtime {
	case "go":
		manifest.Files = []narsource.ServiceSourceFile{
			{ServiceContainerFile: nar.ServiceContainerFile{Resource: "service.main", Path: "cmd/service/main.go"}, Source: "cmd/service/main.go"},
			{ServiceContainerFile: nar.ServiceContainerFile{Resource: "service.module", Path: "go.mod"}, Source: "go.mod"},
			{ServiceContainerFile: nar.ServiceContainerFile{Resource: "service.sdk", Path: "sdk/nelvi/client.go"}, Source: "sdk/nelvi/client.go"},
		}
		files["go.mod"] = []byte("module " + modulePath + "\n\ngo 1.27.4\n")
		files["sdk/nelvi/client.go"] = []byte(goServiceSDK)
		files["cmd/service/main.go"] = []byte(goServiceMain(modulePath))
	case "node":
		manifest.Files = []narsource.ServiceSourceFile{
			{ServiceContainerFile: nar.ServiceContainerFile{Resource: "service.main", Path: "main.mjs"}, Source: "main.mjs"},
			{ServiceContainerFile: nar.ServiceContainerFile{Resource: "service.sdk", Path: "sdk/nelvi.mjs"}, Source: "sdk/nelvi.mjs"},
			{ServiceContainerFile: nar.ServiceContainerFile{Resource: "service.package", Path: "package.json"}, Source: "package.json"},
		}
		files["package.json"] = []byte("{\n  \"name\": \"" + strings.ReplaceAll(filepath.Base(modulePath), "_", "-") + "\",\n  \"private\": true,\n  \"type\": \"module\"\n}\n")
		files["sdk/nelvi.mjs"] = []byte(nodeServiceSDK)
		files["main.mjs"] = []byte(nodeServiceMain)
	case "python":
		manifest.Files = []narsource.ServiceSourceFile{
			{ServiceContainerFile: nar.ServiceContainerFile{Resource: "service.main", Path: "main.py"}, Source: "main.py"},
			{ServiceContainerFile: nar.ServiceContainerFile{Resource: "service.sdk", Path: "sdk/nelvi.py"}, Source: "sdk/nelvi.py"},
			{ServiceContainerFile: nar.ServiceContainerFile{Resource: "service.sdk.init", Path: "sdk/__init__.py"}, Source: "sdk/__init__.py"},
		}
		files["sdk/__init__.py"] = []byte("from .nelvi import NelviClient, serve\n\n__all__ = [\"NelviClient\", \"serve\"]\n")
		files["sdk/nelvi.py"] = []byte(pythonServiceSDK)
		files["main.py"] = []byte(pythonServiceMain)
	case "php":
		manifest.Files = []narsource.ServiceSourceFile{
			{ServiceContainerFile: nar.ServiceContainerFile{Resource: "service.main", Path: "main.php"}, Source: "main.php"},
			{ServiceContainerFile: nar.ServiceContainerFile{Resource: "service.sdk", Path: "sdk/Nelvi.php"}, Source: "sdk/Nelvi.php"},
		}
		files["sdk/Nelvi.php"] = []byte(phpServiceSDK)
		files["main.php"] = []byte(phpServiceMain)
	}
	return manifest, files
}

func serviceProjectReadme(name, runtime, id string) string {
	return fmt.Sprintf(`# %s — Nelvi Service

This is a container-based .nservice source project created with Nelvi NDK.

## Build and validate

    ndk doctor
    ndk validate .
    ndk build
    ndk keygen --private ../publisher.key --public publisher.pub
    ndk sign --key ../publisher.key --key-id publisher dist/%s.nservice
    ndk verify --public-key publisher.pub --key-id publisher dist/%s.nservice

The artifact is written to dist/%s.nservice.

## Runtime

- Runtime: %s
- API endpoint: POST /v1/invoke on the private service network
- Protocol: nelvi.service/1
- Healthcheck: process liveness

The generated SDK uses the existing authenticated Core host-call endpoint. It
reads NELVI_CORE_URL and NELVI_SERVICE_TOKEN from the environment injected by
the Nelvi service controller. NELVI_FILE_SERVICE_URL is supplied only when the
service declares nelvi.files.use. Never print or persist any service token.
The SDK automatically preserves the short-lived invocation credential for host
calls from an interactive handler. Go handlers must pass their supplied context
to every client call; do not retry an expired or rejected invocation with the
independent service credential. Autonomous work outside a handler uses the
instance credential.

## Service API

The starter exposes the declared ping method. Calls are authorized by the Core
using the method permission declared in service.json. The service API is not
published to the host or public network.

## Extend the service

Add API methods to service.apiMethods, add the matching permissions to the
top-level permissions array, and implement the handlers in the runtime entry
file. Declare Core capabilities, configuration, secrets, workers and service
dependencies in service.json; the canonical NAR validator checks the final
artifact. Do not put secret values in the manifest or source repository.

For File Service access, explicitly add 'nelvi.files.use' to the top-level
permissions array. The controller then supplies 'NELVI_FILE_SERVICE_URL'.
SDK file helpers use the existing 'files.*' Core calls and single-use File
Service transfer tickets. They fail closed when the capability or endpoint is
unavailable.

Use 'ndk dev --check --artifacts ./service-artifacts' to run local runtime
checks and resolve declared service dependencies before each rebuild. This
watches and packages the source; it does not launch a service outside Nelvi's
managed runtime.

The NDK packages source files listed in service.json into the existing NAR v1
resource model. Docker image creation and service deployment remain owned by
Nelvi Core and its existing service controller.
`, name, id, id, id, runtime)
}

const goServiceSDK = `package nelvi

import (
    "bytes"
    "context"
    "encoding/json"
    "errors"
    "fmt"
    "io"
    "net"
    "net/http"
    "net/url"
    "os"
    "strings"
    "time"
)

const Protocol = "nelvi.service/1"
const maxMessageBytes = 1 << 20

type invocationTokenKey struct{}

type Client struct { endpoint string; fileServiceURL string; token string; http *http.Client; transferHTTP *http.Client }

func NewClient() (*Client, error) {
    endpoint := strings.TrimSpace(os.Getenv("NELVI_CORE_URL"))
    token := strings.TrimSpace(os.Getenv("NELVI_SERVICE_TOKEN"))
    parsed, err := url.Parse(endpoint)
    if err != nil || parsed == nil || parsed.Scheme != "http" || parsed.Host == "" || parsed.Path != "/_nelvi/internal/services/host-call" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
        return nil, errors.New("NELVI_CORE_URL is missing or invalid")
    }
    if token == "" { return nil, errors.New("NELVI_SERVICE_TOKEN is missing") }
    fileServiceURL := strings.TrimRight(strings.TrimSpace(os.Getenv("NELVI_FILE_SERVICE_URL")), "/")
    if fileServiceURL != "" {
        fileBase, fileErr := url.Parse(fileServiceURL)
        if fileErr != nil || fileBase == nil || fileBase.Scheme != "http" || fileBase.Host == "" || (fileBase.Path != "" && fileBase.Path != "/") || fileBase.User != nil || fileBase.RawQuery != "" || fileBase.Fragment != "" {
            return nil, errors.New("NELVI_FILE_SERVICE_URL is invalid")
        }
    }
    transport := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 2*time.Second, KeepAlive: 15*time.Second}).DialContext, DisableKeepAlives: true, ResponseHeaderTimeout: 10*time.Second}
    return &Client{endpoint: endpoint, fileServiceURL: fileServiceURL, token: token, http: &http.Client{Timeout: 10*time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, transferHTTP: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (c *Client) Call(ctx context.Context, method string, params map[string]any, result any) error {
    if c == nil || c.endpoint == "" || c.token == "" { return errors.New("Nelvi client is not initialized") }
    if strings.TrimSpace(method) == "" { return errors.New("host-call method is required") }
    if params == nil { params = map[string]any{} }
    body, err := json.Marshal(map[string]any{"method": method, "params": params})
    if err != nil { return fmt.Errorf("encode host call: %w", err) }
    if len(body) > maxMessageBytes { return errors.New("host-call request exceeds 1 MiB") }
    req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
    if err != nil { return err }
    token := c.token
    if scoped, ok := ctx.Value(invocationTokenKey{}).(string); ok && scoped != "" { token = scoped }
    req.Header.Set("Authorization", "Bearer "+token)
    req.Header.Set("Content-Type", "application/json")
    req.Header.Set("Accept", "application/json")
    response, err := c.http.Do(req)
    if err != nil { return fmt.Errorf("Nelvi host call failed: %w", err) }
    defer response.Body.Close()
    raw, err := io.ReadAll(io.LimitReader(response.Body, maxMessageBytes+1))
    if err != nil { return err }
    if len(raw) > maxMessageBytes { return errors.New("host-call response exceeds 1 MiB") }
    var envelope struct { OK bool ` + "`json:\"ok\"`" + `; Result json.RawMessage ` + "`json:\"result\"`" + `; Error string ` + "`json:\"message\"`" + ` }
    if err := json.Unmarshal(raw, &envelope); err != nil { return fmt.Errorf("invalid host-call response (HTTP %d): %w", response.StatusCode, err) }
    if response.StatusCode < 200 || response.StatusCode >= 300 || !envelope.OK {
        if envelope.Error == "" { envelope.Error = response.Status }
        return errors.New(envelope.Error)
    }
    if result != nil && len(envelope.Result) > 0 { if err := json.Unmarshal(envelope.Result, result); err != nil { return fmt.Errorf("decode host-call result: %w", err) } }
    return nil
}

// Config returns the validated organization-scoped service configuration.
func (c *Client) Config(ctx context.Context) (map[string]any, error) {
    var response map[string]any
    if err := c.Call(ctx, "config.get", nil, &response); err != nil { return nil, err }
    values, _ := response["values"].(map[string]any)
    return values, nil
}

// ResolveSecret resolves only an alias declared by this service in its NAR.
func (c *Client) ResolveSecret(ctx context.Context, alias string) (string, error) {
    var response map[string]any
    if err := c.Call(ctx, "secrets.resolve", map[string]any{"alias": alias, "encoding": "utf8"}, &response); err != nil { return "", err }
    value, _ := response["value"].(string)
    return value, nil
}

// ResolveSecretBase64 preserves binary secret values without UTF-8 conversion.
func (c *Client) ResolveSecretBase64(ctx context.Context, alias string) (string, error) {
    var response map[string]any
    if err := c.Call(ctx, "secrets.resolve", map[string]any{"alias": alias, "encoding": "base64"}, &response); err != nil { return "", err }
    value, _ := response["value"].(string)
    return value, nil
}

// InvokeService uses the existing Core-mediated service-to-service RPC contract.
func (c *Client) InvokeService(ctx context.Context, serviceID, method string, params map[string]any, result any) error {
    return c.Call(ctx, "services.invoke", map[string]any{"serviceId": serviceID, "method": method, "params": params}, result)
}

func (c *Client) GetData(ctx context.Context, key string) (map[string]any, error) {
    var response map[string]any
    if err := c.Call(ctx, "data.get", map[string]any{"key": key}, &response); err != nil { return nil, err }
    return response, nil
}

func (c *Client) SetData(ctx context.Context, key string, value any) (map[string]any, error) {
    var response map[string]any
    if err := c.Call(ctx, "data.set", map[string]any{"key": key, "value": value}, &response); err != nil { return nil, err }
    return response, nil
}

func (c *Client) DeleteData(ctx context.Context, key string) error {
    return c.Call(ctx, "data.delete", map[string]any{"key": key}, nil)
}

func (c *Client) StartWorker(ctx context.Context, workerID string, input any, result any) error {
    return c.Call(ctx, "worker.start", map[string]any{"workerId": workerID, "input": input}, result)
}

func (c *Client) PublishEvent(ctx context.Context, topic string, data any, result any) error {
    return c.Call(ctx, "events.publish", map[string]any{"topic": topic, "data": data}, result)
}

func (c *Client) CreateNotification(ctx context.Context, title, body, tone string, result any) error {
    return c.Call(ctx, "notification.create", map[string]any{"title": title, "body": body, "tone": tone}, result)
}

// File Service helpers use the existing files.* Core host calls and the
// existing File Service transfer endpoints. They require nelvi.files.use.
func (c *Client) fileTransferURL(path string) (string, error) {
    if c == nil || c.fileServiceURL == "" { return "", errors.New("File Service access is unavailable; declare nelvi.files.use in service.json") }
    if path != "/_nelvi/internal/files/upload" && path != "/_nelvi/internal/files/download" { return "", errors.New("unexpected File Service transfer path") }
    base, err := url.Parse(c.fileServiceURL)
    if err != nil { return "", err }
    target := base.ResolveReference(&url.URL{Path: path})
    if target.Scheme != base.Scheme || target.Host != base.Host || target.Path != path || target.RawQuery != "" || target.Fragment != "" {
        return "", errors.New("File Service transfer URL escaped the configured endpoint")
    }
    return target.String(), nil
}

func (c *Client) FileRoots(ctx context.Context) (map[string]any, error) {
    var result map[string]any
    if err := c.Call(ctx, "files.roots", nil, &result); err != nil { return nil, err }
    return result, nil
}
func (c *Client) ListFiles(ctx context.Context, path string) (map[string]any, error) {
    var result map[string]any
    if err := c.Call(ctx, "files.list", map[string]any{"path": path}, &result); err != nil { return nil, err }
    return result, nil
}
func (c *Client) StatFile(ctx context.Context, selector map[string]any) (map[string]any, error) {
    var result map[string]any
    if err := c.Call(ctx, "files.stat", selector, &result); err != nil { return nil, err }
    return result, nil
}
func (c *Client) CreateFileFolder(ctx context.Context, path string) (map[string]any, error) {
    var result map[string]any
    if err := c.Call(ctx, "files.folder.create", map[string]any{"path": path}, &result); err != nil { return nil, err }
    return result, nil
}
func (c *Client) MoveFile(ctx context.Context, selector map[string]any, destination string) (map[string]any, error) {
    params := map[string]any{"path": destination}
    for key, value := range selector { params[key] = value }
    var result map[string]any
    if err := c.Call(ctx, "files.move", params, &result); err != nil { return nil, err }
    return result, nil
}
func (c *Client) DeleteFile(ctx context.Context, selector map[string]any) (map[string]any, error) {
    var result map[string]any
    if err := c.Call(ctx, "files.delete", selector, &result); err != nil { return nil, err }
    return result, nil
}
func (c *Client) ListFileVersions(ctx context.Context, selector map[string]any) (map[string]any, error) {
    var result map[string]any
    if err := c.Call(ctx, "files.versions.list", selector, &result); err != nil { return nil, err }
    return result, nil
}
func (c *Client) RestoreFileVersion(ctx context.Context, selector map[string]any, version int) (map[string]any, error) {
    params := map[string]any{"version": version}
    for key, value := range selector { params[key] = value }
    var result map[string]any
    if err := c.Call(ctx, "files.versions.restore", params, &result); err != nil { return nil, err }
    return result, nil
}

// UploadFile streams bytes through the existing single-use File Service ticket.
func (c *Client) UploadFile(ctx context.Context, path string, source io.Reader, size int64, sha256 string, overwrite bool) (map[string]any, error) {
    if source == nil || size < 0 { return nil, errors.New("file upload requires a reader and non-negative size") }
    if _, err := c.fileTransferURL("/_nelvi/internal/files/upload"); err != nil { return nil, err }
    var ticket struct { UploadURL string ` + "`json:\"uploadUrl\"`" + `; Method string ` + "`json:\"method\"`" + `; TransferToken string ` + "`json:\"transferToken\"`" + ` }
    params := map[string]any{"path": path, "size": size, "overwrite": overwrite}
    if strings.TrimSpace(sha256) != "" { params["sha256"] = strings.TrimSpace(sha256) }
    if err := c.Call(ctx, "files.upload.create", params, &ticket); err != nil { return nil, err }
    if ticket.Method != http.MethodPut || ticket.TransferToken == "" { return nil, errors.New("File Service returned an invalid upload ticket") }
    endpoint, err := c.fileTransferURL(ticket.UploadURL)
    if err != nil { return nil, err }
    request, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, source)
    if err != nil { return nil, err }
    request.ContentLength = size
    request.Header.Set("Authorization", "NelviFile "+ticket.TransferToken)
    request.Header.Set("Content-Type", "application/octet-stream")
    response, err := c.transferHTTP.Do(request)
    if err != nil { return nil, fmt.Errorf("File Service upload failed: %w", err) }
    defer response.Body.Close()
    raw, err := io.ReadAll(io.LimitReader(response.Body, maxMessageBytes+1))
    if err != nil { return nil, err }
    if len(raw) > maxMessageBytes { return nil, errors.New("File Service upload response exceeds 1 MiB") }
    if response.StatusCode != http.StatusCreated { return nil, fmt.Errorf("File Service upload failed (HTTP %d): %s", response.StatusCode, strings.TrimSpace(string(raw))) }
    var result map[string]any
    if err := json.Unmarshal(raw, &result); err != nil { return nil, fmt.Errorf("decode File Service upload response: %w", err) }
    return result, nil
}

// DownloadFile streams a ticketed file/version into destination without buffering it in memory.
func (c *Client) DownloadFile(ctx context.Context, selector map[string]any, version int, destination io.Writer) (map[string]any, error) {
    if destination == nil { return nil, errors.New("file download requires a destination writer") }
    if _, err := c.fileTransferURL("/_nelvi/internal/files/download"); err != nil { return nil, err }
    params := make(map[string]any, len(selector)+1)
    for key, value := range selector { params[key] = value }
    if version > 0 { params["version"] = version }
    var ticket struct { DownloadURL string ` + "`json:\"downloadUrl\"`" + `; TransferToken string ` + "`json:\"transferToken\"`" + `; File map[string]any ` + "`json:\"file\"`" + ` }
    if err := c.Call(ctx, "files.download.create", params, &ticket); err != nil { return nil, err }
    if ticket.TransferToken == "" { return nil, errors.New("File Service returned an invalid download ticket") }
    endpoint, err := c.fileTransferURL(ticket.DownloadURL)
    if err != nil { return nil, err }
    request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
    if err != nil { return nil, err }
    request.Header.Set("Authorization", "NelviFile "+ticket.TransferToken)
    response, err := c.transferHTTP.Do(request)
    if err != nil { return nil, fmt.Errorf("File Service download failed: %w", err) }
    defer response.Body.Close()
    if response.StatusCode != http.StatusOK {
        raw, _ := io.ReadAll(io.LimitReader(response.Body, maxMessageBytes))
        return nil, fmt.Errorf("File Service download failed (HTTP %d): %s", response.StatusCode, strings.TrimSpace(string(raw)))
    }
    if _, err := io.Copy(destination, response.Body); err != nil { return nil, err }
    return ticket.File, nil
}

type Invocation struct { Protocol string ` + "`json:\"protocol\"`" + `; Type string ` + "`json:\"type\"`" + `; ID string ` + "`json:\"id\"`" + `; Method string ` + "`json:\"method\"`" + `; Context map[string]any ` + "`json:\"context\"`" + `; Params map[string]any ` + "`json:\"params\"`" + ` }
type Handler func(context.Context, Invocation) (any, error)

func Serve(ctx context.Context, handler Handler) error {
    port := strings.TrimSpace(os.Getenv("NELVI_SERVICE_API_PORT"))
    if port == "" { return errors.New("NELVI_SERVICE_API_PORT is missing") }
    mux := http.NewServeMux()
    mux.HandleFunc("/v1/invoke", func(w http.ResponseWriter, r *http.Request) {
        w.Header().Set("Cache-Control", "no-store")
        w.Header().Set("X-Content-Type-Options", "nosniff")
        if r.Method != http.MethodPost { w.Header().Set("Allow", http.MethodPost); http.Error(w, "method not allowed", http.StatusMethodNotAllowed); return }
        if strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0])) != "application/json" { http.Error(w, "application/json required", http.StatusUnsupportedMediaType); return }
        r.Body = http.MaxBytesReader(w, r.Body, maxMessageBytes)
        decoder := json.NewDecoder(r.Body); decoder.DisallowUnknownFields()
        var invocation Invocation
        if err := decoder.Decode(&invocation); err != nil { http.Error(w, "invalid invocation", http.StatusBadRequest); return }
        if decoder.Decode(new(any)) != io.EOF || invocation.Protocol != Protocol || invocation.Type != "invoke" || strings.TrimSpace(invocation.ID) == "" || strings.TrimSpace(invocation.Method) == "" { http.Error(w, "invalid invocation envelope", http.StatusBadRequest); return }
        if invocation.Params == nil { invocation.Params = map[string]any{} }
        value, err := handler(context.WithValue(r.Context(), invocationTokenKey{}, r.Header.Get("X-Nelvi-Service-Invocation")), invocation)
        if err != nil { writeInvocationResponse(w, map[string]any{"protocol": Protocol, "type": "error", "id": invocation.ID, "error": map[string]string{"code": "SERVICE_HANDLER_FAILED", "message": safeMessage(err)}}); return }
        writeInvocationResponse(w, map[string]any{"protocol": Protocol, "type": "result", "id": invocation.ID, "result": value})
    })
    server := &http.Server{Addr: net.JoinHostPort("0.0.0.0", port), Handler: mux, ReadHeaderTimeout: 3*time.Second, ReadTimeout: 10*time.Second, WriteTimeout: 12*time.Second, IdleTimeout: 30*time.Second, MaxHeaderBytes: 16 << 10}
    done := make(chan error, 1)
    go func() { err := server.ListenAndServe(); if err != nil && !errors.Is(err, http.ErrServerClosed) { done <- err; return }; done <- nil }()
    select {
    case err := <-done: return err
    case <-ctx.Done():
        shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second); defer cancel()
        _ = server.Shutdown(shutdown)
        return <-done
    }
}

func writeInvocationResponse(w http.ResponseWriter, value any) {
    raw, err := json.Marshal(value)
    if err != nil || len(raw) > maxMessageBytes {
        http.Error(w, "service response exceeds the 1 MiB protocol limit", http.StatusInternalServerError)
        return
    }
    w.Header().Set("Content-Type", "application/json; charset=utf-8")
    w.Header().Set("Cache-Control", "no-store")
    w.WriteHeader(http.StatusOK)
    _, _ = w.Write(raw)
}

func safeMessage(err error) string { value := strings.TrimSpace(err.Error()); if len(value) > 512 { value = value[:512] }; if value == "" { return "service handler failed" }; return value }
`

func goServiceMain(modulePath string) string {
	return `package main

import (
    "context"
    "fmt"
    "log"
    "os/signal"
    "syscall"
    "time"

    "` + modulePath + `/sdk/nelvi"
)

func main() {
    client, err := nelvi.NewClient()
    if err != nil { log.Fatal(err) }
    ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
    defer stop()
    handler := func(ctx context.Context, call nelvi.Invocation) (any, error) {
        switch call.Method {
        case "ping":
            if _, err := client.SetData(ctx, "lastPing", time.Now().UTC().Format(time.RFC3339Nano)); err != nil { return nil, err }
            config, err := client.Config(ctx); if err != nil { return nil, err }
            return map[string]any{"message": "pong", "service": "` + modulePath + `", "environment": config["environment"]}, nil
        default:
            return nil, fmt.Errorf("unknown service method %q", call.Method)
        }
    }
    if err := nelvi.Serve(ctx, handler); err != nil { log.Fatal(err) }
}
`
}

const nodeServiceSDK = `import http from "node:http";
import { pipeline } from "node:stream/promises";
import { AsyncLocalStorage } from "node:async_hooks";
const invocationToken = new AsyncLocalStorage();

const PROTOCOL = "nelvi.service/1";
const MAX_BYTES = 1024 * 1024;

export class NelviClient {
  constructor() {
    this.endpoint = process.env.NELVI_CORE_URL;
    this.token = process.env.NELVI_SERVICE_TOKEN;
    if (!this.endpoint || !this.token) throw new Error("NELVI_CORE_URL and NELVI_SERVICE_TOKEN are required");
    const url = new URL(this.endpoint);
    if (url.protocol !== "http:" || !url.hostname || url.pathname !== "/_nelvi/internal/services/host-call" || url.username || url.password || url.search || url.hash) throw new Error("NELVI_CORE_URL is invalid");
    this.fileServiceURL = process.env.NELVI_FILE_SERVICE_URL || "";
    if (this.fileServiceURL) {
      const fileURL = new URL(this.fileServiceURL);
      if (fileURL.protocol !== "http:" || !fileURL.hostname || (fileURL.pathname !== "/" && fileURL.pathname !== "") || fileURL.username || fileURL.password || fileURL.search || fileURL.hash) throw new Error("NELVI_FILE_SERVICE_URL is invalid");
      this.fileServiceURL = fileURL.origin;
    }
  }
  async call(method, params = {}) {
    if (typeof method !== "string" || !method.trim()) throw new Error("host-call method is required");
    const controller = new AbortController();
    const timeout = setTimeout(() => controller.abort(), 10000);
    try {
      const body = JSON.stringify({ method, params });
      if (Buffer.byteLength(body) > MAX_BYTES) throw new Error("host-call request exceeds 1 MiB");
      const response = await fetch(this.endpoint, { method: "POST", redirect: "manual", signal: controller.signal,
        headers: { Authorization: "Bearer " + (invocationToken.getStore() || this.token), "Content-Type": "application/json", Accept: "application/json" }, body });
      const reader = response.body?.getReader();
      const chunks = []; let size = 0;
      if (reader) { while (true) { const part = await reader.read(); if (part.done) break; size += part.value.byteLength; if (size > MAX_BYTES) { await reader.cancel(); throw new Error("host-call response exceeds 1 MiB"); } chunks.push(Buffer.from(part.value)); } }
      const envelope = JSON.parse(Buffer.concat(chunks).toString("utf8"));
      if (!response.ok || envelope.ok !== true) throw new Error(envelope.message || "host call failed (HTTP " + response.status + ")");
      return envelope.result ?? null;
    } finally { clearTimeout(timeout); }
  }
  async config() { const result = await this.call("config.get"); return result?.values || {}; }
  async resolveSecret(alias, encoding = "utf8") { const result = await this.call("secrets.resolve", { alias, encoding }); return result?.value; }
  async getData(key) { return this.call("data.get", { key }); }
  async setData(key, value) { return this.call("data.set", { key, value }); }
  async deleteData(key) { return this.call("data.delete", { key }); }
  async invokeService(serviceId, method, params = {}) { return this.call("services.invoke", { serviceId, method, params }); }
  async startWorker(workerId, input = null) { return this.call("worker.start", { workerId, input }); }
  async publishEvent(topic, data) { return this.call("events.publish", { topic, data }); }
  async createNotification(title, body, tone = "info") { return this.call("notification.create", { title, body, tone }); }
  _fileTransferURL(path) {
    if (!this.fileServiceURL) throw new Error("File Service access is unavailable; declare nelvi.files.use in service.json");
    if (path !== "/_nelvi/internal/files/upload" && path !== "/_nelvi/internal/files/download") throw new Error("unexpected File Service transfer path");
    const target = new URL(path, this.fileServiceURL);
    if (target.origin !== this.fileServiceURL || target.pathname !== path || target.search || target.hash) throw new Error("File Service transfer URL escaped the configured endpoint");
    return target;
  }
  async fileRoots() { return this.call("files.roots"); }
  async listFiles(path = "") { return this.call("files.list", { path }); }
  async statFile(selector) { return this.call("files.stat", selector); }
  async createFileFolder(path) { return this.call("files.folder.create", { path }); }
  async moveFile(selector, destination) { return this.call("files.move", { ...selector, path: destination }); }
  async deleteFile(selector) { return this.call("files.delete", selector); }
  async listFileVersions(selector) { return this.call("files.versions.list", selector); }
  async restoreFileVersion(selector, version) { return this.call("files.versions.restore", { ...selector, version }); }
  async _fileTransfer(method, path, token, source, size) {
    const endpoint = this._fileTransferURL(path);
    return new Promise((resolve, reject) => {
      const headers = { Authorization: "NelviFile " + token };
      if (source !== undefined) { headers["Content-Type"] = "application/octet-stream"; headers["Content-Length"] = String(size); }
      const request = http.request(endpoint, { method, headers }, resolve);
      request.setTimeout(30000, () => request.destroy(new Error("File Service transfer timed out")));
      request.once("error", reject);
      if (source === undefined) request.end();
      else if (Buffer.isBuffer(source) || source instanceof Uint8Array) request.end(Buffer.from(source));
      else if (source && typeof source.pipe === "function") { source.once("error", reject); source.pipe(request); }
      else { request.destroy(new Error("upload source must be a Buffer, Uint8Array or readable stream")); }
    });
  }
  async uploadFile(path, source, size, options = {}) {
    if (!Number.isSafeInteger(size) || size < 0) throw new Error("file upload size must be a non-negative safe integer");
    this._fileTransferURL("/_nelvi/internal/files/upload");
    const ticket = await this.call("files.upload.create", { path, size, sha256: options.sha256 || "", overwrite: options.overwrite === true });
    if (ticket?.method !== "PUT" || typeof ticket.transferToken !== "string" || !ticket.transferToken) throw new Error("File Service returned an invalid upload ticket");
    const response = await this._fileTransfer("PUT", ticket.uploadUrl, ticket.transferToken, source, size);
    const chunks = []; let bytes = 0;
    for await (const chunk of response) { bytes += chunk.length; if (bytes > MAX_BYTES) { response.destroy(); throw new Error("File Service response exceeds 1 MiB"); } chunks.push(chunk); }
    const raw = Buffer.concat(chunks).toString("utf8");
    if (response.statusCode !== 201) throw new Error("File Service upload failed (HTTP " + response.statusCode + "): " + raw.slice(0, 512));
    return JSON.parse(raw);
  }
  async downloadFile(selector, destination, version = 0) {
    this._fileTransferURL("/_nelvi/internal/files/download");
    const ticket = await this.call("files.download.create", { ...selector, ...(version > 0 ? { version } : {}) });
    if (typeof ticket?.transferToken !== "string" || !ticket.transferToken) throw new Error("File Service returned an invalid download ticket");
    const response = await this._fileTransfer("GET", ticket.downloadUrl, ticket.transferToken);
    if (response.statusCode !== 200) {
      const chunks = []; let bytes = 0;
      for await (const chunk of response) { bytes += chunk.length; if (bytes > MAX_BYTES) { response.destroy(); throw new Error("File Service error response exceeds 1 MiB"); } chunks.push(chunk); }
      throw new Error("File Service download failed (HTTP " + response.statusCode + "): " + Buffer.concat(chunks).toString("utf8").slice(0, 512));
    }
    await pipeline(response, destination);
    return ticket.file;
  }
}

export async function serve(handler) {
  const port = Number.parseInt(process.env.NELVI_SERVICE_API_PORT || "", 10);
  if (!Number.isInteger(port) || port < 1024 || port > 65535) throw new Error("NELVI_SERVICE_API_PORT is missing or invalid");
  const server = http.createServer(async (req, res) => {
    const sendJSON = (payload) => {
      const body = Buffer.from(JSON.stringify(payload));
      if (body.length > MAX_BYTES) { res.writeHead(500).end("service response exceeds 1 MiB"); return; }
      res.writeHead(200, { "Content-Type": "application/json; charset=utf-8", "Content-Length": body.length }).end(body);
    };
    res.setHeader("Cache-Control", "no-store");
    res.setHeader("X-Content-Type-Options", "nosniff");
    if (req.method !== "POST") { res.writeHead(405, { Allow: "POST" }).end("method not allowed"); return; }
    if (req.url !== "/v1/invoke") { res.writeHead(404).end("not found"); return; }
    if ((req.headers["content-type"] || "").split(";")[0].trim().toLowerCase() !== "application/json") { res.writeHead(415).end("application/json required"); return; }
    let requestId = "";
    try {
      const chunks = []; let size = 0;
      for await (const chunk of req) { size += chunk.length; if (size > MAX_BYTES) { res.writeHead(413).end("request too large"); return; } chunks.push(chunk); }
      const call = JSON.parse(Buffer.concat(chunks).toString("utf8"));
      requestId = typeof call.id === "string" ? call.id : "";
      if (call.protocol !== PROTOCOL || call.type !== "invoke" || typeof call.id !== "string" || !call.id || typeof call.method !== "string" || !call.method) throw new Error("invalid invocation envelope");
      const result = await invocationToken.run(req.headers["x-nelvi-service-invocation"] || "", () => handler({ ...call, params: call.params || {} }));
      sendJSON({ protocol: PROTOCOL, type: "result", id: call.id, result: result ?? null });
    } catch (error) {
      if (!res.headersSent) sendJSON({ protocol: PROTOCOL, type: "error", id: requestId, error: { code: "SERVICE_HANDLER_FAILED", message: String(error?.message || "service handler failed").slice(0, 512) } });
      else res.destroy();
    }
  });
  server.headersTimeout = 5000;
  server.requestTimeout = 10000;
  server.keepAliveTimeout = 5000;
  server.maxHeadersCount = 64;
  await new Promise((resolve, reject) => { server.once("error", reject); server.listen(port, "0.0.0.0", resolve); });
  const close = () => server.close();
  process.once("SIGTERM", close); process.once("SIGINT", close);
  await new Promise(resolve => server.once("close", resolve));
}
`

const nodeServiceMain = `import { NelviClient, serve } from "./sdk/nelvi.mjs";

const nelvi = new NelviClient();
await serve(async (call) => {
  switch (call.method) {
    case "ping":
      await nelvi.setData("lastPing", new Date().toISOString());
      const config = await nelvi.config();
      return { message: "pong", service: "nelvi-node-service", environment: config.environment };
    default:
      throw new Error("unknown service method: " + call.method);
  }
});
`

const pythonServiceSDK = `import contextvars
import http.server
import http.client
import io
import json
import os
import signal
import urllib.error
import urllib.parse
import urllib.request

PROTOCOL = "nelvi.service/1"
MAX_BYTES = 1024 * 1024
invocation_token = contextvars.ContextVar("nelvi_invocation_token", default="")

class NelviClient:
    def __init__(self):
        self.endpoint = os.environ.get("NELVI_CORE_URL", "").strip()
        self.token = os.environ.get("NELVI_SERVICE_TOKEN", "").strip()
        if not self.endpoint or not self.token:
            raise RuntimeError("NELVI_CORE_URL and NELVI_SERVICE_TOKEN are required")
        parsed = urllib.parse.urlparse(self.endpoint)
        if parsed.scheme != "http" or not parsed.hostname or parsed.path != "/_nelvi/internal/services/host-call" or parsed.username or parsed.password or parsed.query or parsed.fragment:
            raise RuntimeError("NELVI_CORE_URL is invalid")
        self.file_service_url = os.environ.get("NELVI_FILE_SERVICE_URL", "").strip().rstrip("/")
        if self.file_service_url:
            file_url = urllib.parse.urlparse(self.file_service_url)
            if file_url.scheme != "http" or not file_url.hostname or file_url.path not in ("", "/") or file_url.username or file_url.password or file_url.query or file_url.fragment:
                raise RuntimeError("NELVI_FILE_SERVICE_URL is invalid")
        class NoRedirect(urllib.request.HTTPRedirectHandler):
            def redirect_request(self, req, fp, code, msg, headers, newurl):
                return None
        self.opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())

    def call(self, method, params=None):
        if not isinstance(method, str) or not method.strip():
            raise ValueError("host-call method is required")
        body = json.dumps({"method": method, "params": params or {}}).encode("utf-8")
        if len(body) > MAX_BYTES:
            raise ValueError("host-call request exceeds 1 MiB")
        request = urllib.request.Request(self.endpoint, data=body, method="POST", headers={
            "Authorization": "Bearer " + (invocation_token.get() or self.token),
            "Content-Type": "application/json", "Accept": "application/json"})
        try:
            with self.opener.open(request, timeout=10) as response:
                raw = response.read(MAX_BYTES + 1)
        except urllib.error.HTTPError as error:
            raw = error.read(MAX_BYTES + 1)
            try:
                message = json.loads(raw.decode("utf-8")).get("message")
            except Exception:
                message = None
            raise RuntimeError(message or "Nelvi host call failed (HTTP %s)" % error.code) from error
        if len(raw) > MAX_BYTES:
            raise RuntimeError("host-call response exceeds 1 MiB")
        envelope = json.loads(raw.decode("utf-8"))
        if envelope.get("ok") is not True:
            raise RuntimeError(envelope.get("message") or "Nelvi host call failed")
        return envelope.get("result")

    def config(self):
        return self.call("config.get").get("values", {})

    def resolve_secret(self, alias, encoding="utf8"):
        return self.call("secrets.resolve", {"alias": alias, "encoding": encoding}).get("value")

    def get_data(self, key):
        return self.call("data.get", {"key": key})

    def set_data(self, key, value):
        return self.call("data.set", {"key": key, "value": value})

    def delete_data(self, key):
        return self.call("data.delete", {"key": key})

    def invoke_service(self, service_id, method, params=None):
        return self.call("services.invoke", {"serviceId": service_id, "method": method, "params": params or {}})

    def start_worker(self, worker_id, input_value=None):
        return self.call("worker.start", {"workerId": worker_id, "input": input_value})

    def publish_event(self, topic, data):
        return self.call("events.publish", {"topic": topic, "data": data})

    def create_notification(self, title, body, tone="info"):
        return self.call("notification.create", {"title": title, "body": body, "tone": tone})

    def _file_connection(self, path):
        if not self.file_service_url:
            raise RuntimeError("File Service access is unavailable; declare nelvi.files.use in service.json")
        if path not in ("/_nelvi/internal/files/upload", "/_nelvi/internal/files/download"):
            raise RuntimeError("unexpected File Service transfer path")
        base = urllib.parse.urlparse(self.file_service_url)
        target = urllib.parse.urlparse(urllib.parse.urljoin(self.file_service_url + "/", path.lstrip("/")))
        if target.scheme != base.scheme or target.netloc != base.netloc or target.path != path or target.query or target.fragment:
            raise RuntimeError("File Service transfer URL escaped the configured endpoint")
        return http.client.HTTPConnection(base.hostname, base.port or 80, timeout=30), target.path

    def file_roots(self):
        return self.call("files.roots")

    def list_files(self, path=""):
        return self.call("files.list", {"path": path})

    def stat_file(self, selector):
        return self.call("files.stat", selector)

    def create_file_folder(self, path):
        return self.call("files.folder.create", {"path": path})

    def move_file(self, selector, destination):
        return self.call("files.move", {**selector, "path": destination})

    def delete_file(self, selector):
        return self.call("files.delete", selector)

    def list_file_versions(self, selector):
        return self.call("files.versions.list", selector)

    def restore_file_version(self, selector, version):
        return self.call("files.versions.restore", {**selector, "version": version})

    def upload_file(self, path, source, size, sha256="", overwrite=False):
        if not isinstance(size, int) or size < 0:
            raise ValueError("file upload size must be a non-negative integer")
        if not self.file_service_url:
            raise RuntimeError("File Service access is unavailable; declare nelvi.files.use in service.json")
        ticket = self.call("files.upload.create", {"path": path, "size": size, "sha256": sha256, "overwrite": bool(overwrite)})
        if ticket.get("method") != "PUT" or not ticket.get("transferToken"):
            raise RuntimeError("File Service returned an invalid upload ticket")
        connection, endpoint = self._file_connection(ticket.get("uploadUrl", ""))
        stream = io.BytesIO(source) if isinstance(source, (bytes, bytearray)) else source
        if not hasattr(stream, "read"):
            raise TypeError("upload source must be bytes or a readable binary stream")
        try:
            connection.putrequest("PUT", endpoint)
            connection.putheader("Authorization", "NelviFile " + ticket["transferToken"])
            connection.putheader("Content-Type", "application/octet-stream")
            connection.putheader("Content-Length", str(size))
            connection.endheaders()
            remaining = size
            while remaining:
                chunk = stream.read(min(65536, remaining))
                if not chunk:
                    raise RuntimeError("upload source ended before the declared size")
                if isinstance(chunk, str):
                    raise TypeError("upload stream must return bytes")
                connection.send(chunk)
                remaining -= len(chunk)
            response = connection.getresponse()
            raw = response.read(MAX_BYTES + 1)
            if len(raw) > MAX_BYTES:
                raise RuntimeError("File Service upload response exceeds 1 MiB")
            if response.status != 201:
                raise RuntimeError("File Service upload failed (HTTP %s): %s" % (response.status, raw.decode("utf-8", "replace")[:512]))
            return json.loads(raw.decode("utf-8"))
        finally:
            connection.close()

    def download_file(self, selector, destination, version=0):
        if not self.file_service_url:
            raise RuntimeError("File Service access is unavailable; declare nelvi.files.use in service.json")
        params = dict(selector)
        if version > 0:
            params["version"] = version
        ticket = self.call("files.download.create", params)
        if not ticket.get("transferToken"):
            raise RuntimeError("File Service returned an invalid download ticket")
        connection, endpoint = self._file_connection(ticket.get("downloadUrl", ""))
        try:
            connection.putrequest("GET", endpoint)
            connection.putheader("Authorization", "NelviFile " + ticket["transferToken"])
            connection.endheaders()
            response = connection.getresponse()
            if response.status != 200:
                raw = response.read(MAX_BYTES)
                raise RuntimeError("File Service download failed (HTTP %s): %s" % (response.status, raw.decode("utf-8", "replace")[:512]))
            while True:
                chunk = response.read(65536)
                if not chunk:
                    break
                destination.write(chunk)
            return ticket.get("file")
        finally:
            connection.close()


def serve(handler):
    port = int(os.environ.get("NELVI_SERVICE_API_PORT", "0"))
    if port < 1024 or port > 65535:
        raise RuntimeError("NELVI_SERVICE_API_PORT is missing or invalid")

    class RequestHandler(http.server.BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"
        def setup(self):
            super().setup()
            self.connection.settimeout(10)
        def do_POST(self):
            if self.path != "/v1/invoke":
                self.send_error(404); return
            if self.headers.get_content_type() != "application/json":
                self.send_error(415); return
            try:
                size = int(self.headers.get("Content-Length", "-1"))
                if size < 0 or size > MAX_BYTES:
                    self.send_error(413); return
                raw = self.rfile.read(size)
                if len(raw) != size:
                    self.send_error(400); return
                call = json.loads(raw.decode("utf-8"))
                if call.get("protocol") != PROTOCOL or call.get("type") != "invoke" or not call.get("id") or not call.get("method"):
                    self.send_error(400); return
                token_marker = invocation_token.set(self.headers.get("X-Nelvi-Service-Invocation", ""))
                try:
                    result = handler({**call, "params": call.get("params") or {}})
                finally:
                    invocation_token.reset(token_marker)
                payload = {"protocol": PROTOCOL, "type": "result", "id": call["id"], "result": result}
            except Exception as error:
                payload = {"protocol": PROTOCOL, "type": "error", "id": call.get("id", "") if "call" in locals() else "", "error": {"code": "SERVICE_HANDLER_FAILED", "message": str(error)[:512]}}
            body = json.dumps(payload, separators=(",", ":")).encode("utf-8")
            if len(body) > MAX_BYTES:
                self.send_error(500, "service response exceeds 1 MiB"); return
            self.send_response(200); self.send_header("Content-Type", "application/json; charset=utf-8")
            self.send_header("Cache-Control", "no-store"); self.send_header("Content-Length", str(len(body)))
            self.end_headers(); self.wfile.write(body)
        def log_message(self, *_args):
            return

    server = http.server.ThreadingHTTPServer(("0.0.0.0", port), RequestHandler)
    server.daemon_threads = True
    try:
        server.serve_forever(poll_interval=0.5)
    finally:
        server.server_close()
`

const pythonServiceMain = `from datetime import datetime, timezone
from sdk.nelvi import NelviClient, serve

nelvi = NelviClient()

def handle(call):
    if call["method"] == "ping":
        nelvi.set_data("lastPing", datetime.now(timezone.utc).isoformat())
        config = nelvi.config()
        return {"message": "pong", "service": "nelvi-python-service", "environment": config.get("environment")}
    raise ValueError("unknown service method: " + call["method"])

serve(handle)
`

const phpServiceSDK = `<?php
declare(strict_types=1);

final class NelviClient {
    private string $endpoint;
    private string $token;
    private string $fileServiceURL;
    public function __construct() {
        $this->endpoint = trim((string)getenv('NELVI_CORE_URL'));
        $this->token = trim((string)getenv('NELVI_SERVICE_TOKEN'));
        if ($this->endpoint === '' || $this->token === '') throw new RuntimeException('NELVI_CORE_URL and NELVI_SERVICE_TOKEN are required');
        $parsed = parse_url($this->endpoint);
        if (!is_array($parsed) || ($parsed['scheme'] ?? '') !== 'http' || empty($parsed['host']) || ($parsed['path'] ?? '') !== '/_nelvi/internal/services/host-call' || isset($parsed['user']) || isset($parsed['pass']) || isset($parsed['query']) || isset($parsed['fragment'])) throw new RuntimeException('NELVI_CORE_URL is invalid');
        $this->fileServiceURL = rtrim(trim((string)getenv('NELVI_FILE_SERVICE_URL')), '/');
        if ($this->fileServiceURL !== '') {
            $file = parse_url($this->fileServiceURL);
            if (!is_array($file) || ($file['scheme'] ?? '') !== 'http' || empty($file['host']) || (($file['path'] ?? '') !== '' && ($file['path'] ?? '') !== '/') || isset($file['user']) || isset($file['pass']) || isset($file['query']) || isset($file['fragment'])) throw new RuntimeException('NELVI_FILE_SERVICE_URL is invalid');
        }
    }
    public function call(string $method, array $params = []): mixed {
        if (trim($method) === '') throw new InvalidArgumentException('host-call method is required');
        $body = json_encode(['method' => $method, 'params' => $params], JSON_THROW_ON_ERROR);
        if (strlen($body) > 1048576) throw new RuntimeException('host-call request exceeds 1 MiB');
        $token = ($GLOBALS['nelvi_invocation_token'] ?? '') ?: $this->token;
        $context = stream_context_create(['http' => [
            'method' => 'POST', 'header' => "Authorization: Bearer {$token}\r\nContent-Type: application/json\r\nAccept: application/json\r\n",
            'content' => $body, 'timeout' => 10, 'ignore_errors' => true, 'follow_location' => 0, 'max_redirects' => 0, 'proxy' => ''
        ]]);
        $raw = @file_get_contents($this->endpoint, false, $context, 0, 1048577);
        if ($raw === false || strlen($raw) > 1048576) throw new RuntimeException('Nelvi host call failed');
        $response = json_decode($raw, true, 512, JSON_THROW_ON_ERROR);
        if (($response['ok'] ?? false) !== true) throw new RuntimeException((string)($response['message'] ?? 'Nelvi host call failed'));
        return $response['result'] ?? null;
    }
    public function config(): array { return (array)($this->call('config.get')['values'] ?? []); }
    public function resolveSecret(string $alias, string $encoding = 'utf8'): ?string { return $this->call('secrets.resolve', ['alias' => $alias, 'encoding' => $encoding])['value'] ?? null; }
    public function getData(string $key): mixed { return $this->call('data.get', ['key' => $key]); }
    public function setData(string $key, mixed $value): mixed { return $this->call('data.set', ['key' => $key, 'value' => $value]); }
    public function deleteData(string $key): mixed { return $this->call('data.delete', ['key' => $key]); }
    public function invokeService(string $serviceId, string $method, array $params = []): mixed { return $this->call('services.invoke', ['serviceId' => $serviceId, 'method' => $method, 'params' => $params]); }
    public function startWorker(string $workerId, mixed $input = null): mixed { return $this->call('worker.start', ['workerId' => $workerId, 'input' => $input]); }
    public function publishEvent(string $topic, mixed $data): mixed { return $this->call('events.publish', ['topic' => $topic, 'data' => $data]); }
    public function createNotification(string $title, string $body, string $tone = 'info'): mixed { return $this->call('notification.create', ['title' => $title, 'body' => $body, 'tone' => $tone]); }
    private function fileTransferURL(string $path): string {
        if ($this->fileServiceURL === '') throw new RuntimeException('File Service access is unavailable; declare nelvi.files.use in service.json');
        if (!in_array($path, ['/_nelvi/internal/files/upload', '/_nelvi/internal/files/download'], true)) throw new RuntimeException('unexpected File Service transfer path');
        $base = parse_url($this->fileServiceURL);
        $target = parse_url($this->fileServiceURL . $path);
        if (!is_array($base) || !is_array($target) || ($target['scheme'] ?? '') !== ($base['scheme'] ?? '') || ($target['host'] ?? '') !== ($base['host'] ?? '') || ($target['port'] ?? null) !== ($base['port'] ?? null) || ($target['path'] ?? '') !== $path || isset($target['query']) || isset($target['fragment'])) throw new RuntimeException('File Service transfer URL escaped the configured endpoint');
        return $this->fileServiceURL . $path;
    }
    public function fileRoots(): mixed { return $this->call('files.roots'); }
    public function listFiles(string $path = ''): mixed { return $this->call('files.list', ['path' => $path]); }
    public function statFile(array $selector): mixed { return $this->call('files.stat', $selector); }
    public function createFileFolder(string $path): mixed { return $this->call('files.folder.create', ['path' => $path]); }
    public function moveFile(array $selector, string $destination): mixed { return $this->call('files.move', array_merge($selector, ['path' => $destination])); }
    public function deleteFile(array $selector): mixed { return $this->call('files.delete', $selector); }
    public function listFileVersions(array $selector): mixed { return $this->call('files.versions.list', $selector); }
    public function restoreFileVersion(array $selector, int $version): mixed { return $this->call('files.versions.restore', array_merge($selector, ['version' => $version])); }
    public function uploadFile(string $path, string $content, string $sha256 = '', bool $overwrite = false): mixed {
        $this->fileTransferURL('/_nelvi/internal/files/upload');
        $size = strlen($content);
        $ticket = $this->call('files.upload.create', ['path' => $path, 'size' => $size, 'sha256' => $sha256, 'overwrite' => $overwrite]);
        if (($ticket['method'] ?? '') !== 'PUT' || empty($ticket['transferToken'])) throw new RuntimeException('File Service returned an invalid upload ticket');
        $url = $this->fileTransferURL((string)($ticket['uploadUrl'] ?? ''));
        $context = stream_context_create(['http' => ['method' => 'PUT', 'header' => "Authorization: NelviFile {$ticket['transferToken']}\r\nContent-Type: application/octet-stream\r\nContent-Length: {$size}\r\n", 'content' => $content, 'timeout' => 30, 'ignore_errors' => true, 'follow_location' => 0, 'max_redirects' => 0, 'proxy' => '']]);
        $raw = @file_get_contents($url, false, $context);
        $statusLine = $http_response_header[0] ?? '';
        if ($raw === false || !preg_match('/\s201\s/', $statusLine)) throw new RuntimeException('File Service upload failed: ' . substr((string)$raw, 0, 512));
        return json_decode($raw, true, 512, JSON_THROW_ON_ERROR);
    }
    public function downloadFile(array $selector, $destination, int $version = 0): mixed {
        $this->fileTransferURL('/_nelvi/internal/files/download');
        if (!is_resource($destination)) throw new InvalidArgumentException('download destination must be a writable stream resource');
        if ($version > 0) $selector['version'] = $version;
        $ticket = $this->call('files.download.create', $selector);
        if (empty($ticket['transferToken'])) throw new RuntimeException('File Service returned an invalid download ticket');
        $url = $this->fileTransferURL((string)($ticket['downloadUrl'] ?? ''));
        $context = stream_context_create(['http' => ['method' => 'GET', 'header' => "Authorization: NelviFile {$ticket['transferToken']}\r\n", 'timeout' => 30, 'ignore_errors' => true, 'follow_location' => 0, 'max_redirects' => 0, 'proxy' => '']]);
        $input = @fopen($url, 'rb', false, $context);
        if ($input === false) throw new RuntimeException('File Service download failed');
        try {
            $meta = stream_get_meta_data($input);
            $statusLine = is_array($meta['wrapper_data'] ?? null) ? ($meta['wrapper_data'][0] ?? '') : '';
            if (!preg_match('/\s200\s/', $statusLine)) throw new RuntimeException('File Service download failed: ' . stream_get_contents($input, 1048576));
            if (stream_copy_to_stream($input, $destination) === false) throw new RuntimeException('Could not write downloaded file');
        } finally { fclose($input); }
        return $ticket['file'] ?? null;
    }
}

function nelvi_serve(callable $handler): never {
    $port = (int)getenv('NELVI_SERVICE_API_PORT');
    if ($port < 1024 || $port > 65535) throw new RuntimeException('NELVI_SERVICE_API_PORT is missing or invalid');
    $server = stream_socket_server("tcp://0.0.0.0:{$port}", $errno, $error);
    if ($server === false) throw new RuntimeException("Cannot listen on service API port: {$error}");
    while ($connection = @stream_socket_accept($server, -1)) {
        stream_set_timeout($connection, 10);
        $requestLine = trim((string)fgets($connection, 4096));
        $headers = [];
        while (($line = fgets($connection, 8192)) !== false) {
            if ($line === "\r\n" || $line === "\n") break;
            $parts = explode(':', $line, 2);
            if (count($parts) === 2) $headers[strtolower(trim($parts[0]))] = trim($parts[1]);
        }
        $length = (int)($headers['content-length'] ?? -1);
        $payload = null; $status = '200 OK';
        try {
            if (!str_starts_with($requestLine, 'POST /v1/invoke ')) throw new RuntimeException('invalid endpoint');
            if (strtolower(explode(';', $headers['content-type'] ?? '')[0]) !== 'application/json') throw new RuntimeException('application/json required');
            if ($length < 0 || $length > 1048576) throw new RuntimeException('invalid request size');
            $body = '';
            while (strlen($body) < $length && !feof($connection)) $body .= fread($connection, min(8192, $length - strlen($body)));
            if (strlen($body) !== $length) throw new RuntimeException('truncated request');
            $call = json_decode($body, true, 512, JSON_THROW_ON_ERROR);
            if (($call['protocol'] ?? '') !== 'nelvi.service/1' || ($call['type'] ?? '') !== 'invoke' || empty($call['id']) || empty($call['method'])) throw new RuntimeException('invalid invocation envelope');
             $GLOBALS['nelvi_invocation_token'] = $headers['x-nelvi-service-invocation'] ?? '';
            try { $payload = ['protocol' => 'nelvi.service/1', 'type' => 'result', 'id' => $call['id'], 'result' => $handler($call)]; }
            finally { unset($GLOBALS['nelvi_invocation_token']); }
        } catch (Throwable $exception) {
            $payload = ['protocol' => 'nelvi.service/1', 'type' => 'error', 'id' => $call['id'] ?? '', 'error' => ['code' => 'SERVICE_HANDLER_FAILED', 'message' => substr($exception->getMessage(), 0, 512)]];
        }
        $response = json_encode($payload, JSON_THROW_ON_ERROR);
        if (strlen($response) > 1048576) { fwrite($connection, "HTTP/1.1 500 Internal Server Error\r\nConnection: close\r\nContent-Length: 0\r\n\r\n"); fclose($connection); continue; }
        fwrite($connection, "HTTP/1.1 {$status}\r\nContent-Type: application/json; charset=utf-8\r\nCache-Control: no-store\r\nContent-Length: " . strlen($response) . "\r\nConnection: close\r\n\r\n" . $response);
        fclose($connection);
    }
    fclose($server);
}
`

const phpServiceMain = `<?php
declare(strict_types=1);
require __DIR__ . '/sdk/Nelvi.php';

$nelvi = new NelviClient();
nelvi_serve(function(array $call) use ($nelvi): array {
    if (($call['method'] ?? '') !== 'ping') throw new RuntimeException('unknown service method: ' . (string)($call['method'] ?? ''));
    $nelvi->setData('lastPing', gmdate('c'));
    $config = $nelvi->config();
    return ['message' => 'pong', 'service' => 'nelvi-php-service', 'environment' => $config['environment'] ?? null];
});
`
