package servicecontroller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nelvi/internal/nar"
)

const testServiceContainerID = "847f2f0d719beb0efd3b191599f07456f55f1038524e7da69569c83b9ba864b4"

type fakeRunner struct {
	started              bool
	calls                [][]string
	image                string
	name                 string
	serviceID            string
	version              string
	artifactHash         string
	instanceID           string
	coreInstanceID       string
	restartDisabled      bool
	restartPolicy        string
	statusOverride       string
	retainStopped        bool
	hideStoppedEndpoint  bool
	hideCreatedEndpoint  bool
	hideRunningEndpoint  bool
	wasStopped           bool
	scope                string
	orgID                string
	userID               string
	networkName          string
	serviceTokenHash     string
	fileServiceAccess    bool
	fileServiceIP        string
	envCorrect           bool
	fileEnvCorrect       bool
	tokenLeaked          bool
	coreConnected        bool
	fileServiceConnected bool
	fileServiceIPChanged bool
	fileServiceMissing   bool
	internalNetwork      bool
	isolatedGateway      bool
	containerCreated     bool
	badNetwork           bool
	networkMissing       bool
	extraPeer            bool
	extraPeerAfterCreate bool
	extraInterface       bool
	coreIPChanged        bool
	failContainerStart   bool
	malformedCreateID    bool
	removedBadCandidate  bool
	imageRemovals        []string
	forcedImageRemoval   bool
}

func (f *fakeRunner) Run(_ context.Context, dir string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, append([]string(nil), args...))
	if len(args) > 0 && args[0] == "version" {
		return []byte("28.0.1\n"), nil
	}
	if len(args) > 0 && args[0] == "info" {
		return []byte("test-daemon-id|/var/lib/nelvi-docker\n"), nil
	}
	if len(args) >= 3 && args[0] == "image" && args[1] == "inspect" {
		return []byte(args[2]), nil
	}
	if len(args) > 1 && args[0] == "image" && args[1] == "rm" {
		if len(args) > 2 {
			f.imageRemovals = append(f.imageRemovals, args[2])
		}
		for _, arg := range args {
			if arg == "--force" {
				f.forcedImageRemoval = true
			}
		}
		return nil, nil
	}
	if len(args) > 0 && args[0] == "image" && len(args) > 1 && args[1] == "build" {
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "--tag" {
				f.image = args[i+1]
			}
		}
		contextDir := args[len(args)-1]
		// Reproduce how Docker CLI/buildx looks up the --file argument. The
		// controller's current directory is not the generated build context.
		// A relative "Dockerfile" therefore previously led to a 2-byte
		// placeholder upload and "open Dockerfile: no such file or directory".
		var fileArg string
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "--file" {
				fileArg = args[i+1]
			}
		}
		if !filepath.IsAbs(contextDir) || !filepath.IsAbs(fileArg) || fileArg != filepath.Join(contextDir, "Dockerfile") {
			return nil, errors.New("Docker build must use generated Dockerfile absolute path within its build context")
		}
		data, err := os.ReadFile(fileArg)
		if err != nil {
			return nil, err
		}
		if !strings.Contains(string(data), "HEALTHCHECK --interval=5s --timeout=1s --retries=3 CMD kill -0 1") {
			return nil, errors.New("generated Dockerfile is missing process healthcheck")
		}
		if strings.Contains(string(data), "CMD []") {
			return nil, errors.New("generated Dockerfile must not emit an empty CMD")
		}
		return []byte("built"), nil
	}
	if len(args) > 1 && args[0] == "container" && args[1] == "ls" {
		if strings.Contains(strings.Join(args, " "), "label=org.nelvi.component=file-service") {
			if f.fileServiceMissing {
				return nil, nil
			}
			return []byte("file-service-container-id\n"), nil
		}
		if strings.Contains(strings.Join(args, " "), "label=org.nelvi.component=core") {
			return []byte("core-container-id\n"), nil
		}
		if !f.containerCreated && !f.retainStopped {
			return nil, nil
		}
		status := f.statusOverride
		if status == "" {
			if !f.started {
				status = "Exited (0) 1 second ago"
			} else {
				status = "Up 1 second (healthy)"
			}
		}
		fileAccess := "false"
		if f.fileServiceAccess {
			fileAccess = "true"
		}
		return []byte(testServiceContainerID + "\t" + f.name + "\t" + f.image + "\t" + status + "\t" + f.serviceID + "\t" + f.version + "\t" + f.artifactHash + "\t" + f.instanceID + "\t" + f.scope + "\t" + f.orgID + "\t" + f.userID + "\t" + f.networkName + "\t" + f.serviceTokenHash + "\t172.30.0.2\t" + fileAccess + "\t" + f.fileServiceIP + "\t" + f.restartPolicy + "\n"), nil
	}
	if len(args) > 1 && args[0] == "network" && args[1] == "ls" {
		if f.networkMissing || f.networkName == "" {
			return nil, nil
		}
		filters := strings.Join(args, " ")
		if !strings.Contains(filters, "label="+serviceIDLabel+"="+f.serviceID) ||
			!strings.Contains(filters, "label="+instanceIDLabel+"="+f.instanceID) ||
			!strings.Contains(filters, "label="+coreInstanceLabel+"="+f.coreInstanceID) {
			return nil, nil
		}
		return []byte(f.networkName + "\n"), nil
	}
	if len(args) > 1 && args[0] == "network" && args[1] == "create" {
		f.internalNetwork = strings.Contains(strings.Join(args, " "), "--internal")
		f.isolatedGateway = strings.Contains(strings.Join(args, " "), "com.docker.network.bridge.gateway_mode_ipv4=isolated")
		f.networkName = args[len(args)-1]
		f.networkMissing = false
		return []byte("network-id\n"), nil
	}
	if len(args) > 1 && args[0] == "network" && args[1] == "rm" {
		f.networkMissing = true
		return nil, nil
	}
	if len(args) > 1 && args[0] == "network" && args[1] == "inspect" {
		if f.networkMissing {
			return nil, errors.New("Error response from daemon: network " + f.networkName + " not found")
		}
		peers := map[string]any{"core-container-id": map[string]any{}}
		if f.containerCreated && ((f.started && !f.hideRunningEndpoint) || (!f.started && !f.hideCreatedEndpoint && (!f.hideStoppedEndpoint || !f.wasStopped))) {
			peers[testServiceContainerID] = map[string]any{}
		}
		if f.fileServiceConnected {
			peers["file-service-container-id"] = map[string]any{}
		}
		if f.extraPeer || (f.extraPeerAfterCreate && f.containerCreated) {
			peers["unknown-peer"] = map[string]any{}
		}
		gatewayMode := "isolated"
		if f.badNetwork {
			gatewayMode = "nat"
		}
		data, _ := json.Marshal(map[string]any{"Name": f.networkName, "Driver": "bridge", "Internal": true, "EnableIPv6": false, "Options": map[string]string{isolatedGatewayOption: gatewayMode}, "Containers": peers})
		return data, nil
	}
	if len(args) > 1 && args[0] == "network" && args[1] == "connect" {
		joined := strings.Join(args, " ")
		f.coreConnected = strings.Contains(joined, "nelvi-core")
		if strings.Contains(joined, "nelvi-file-service") {
			f.fileServiceConnected = true
		}
		return nil, nil
	}
	if len(args) > 1 && args[0] == "container" && args[1] == "rm" {
		if f.containerCreated && len(args) > 3 && (args[3] == f.name || args[3] == testServiceContainerID) {
			if args[3] == f.name {
				f.removedBadCandidate = true
			}
			f.containerCreated = false
			f.started = false
			f.retainStopped = false
			return nil, nil
		}
		return nil, errors.New("container not found")
	}
	if len(args) > 1 && args[0] == "container" && args[1] == "create" {
		joined := strings.Join(args, " ")
		f.tokenLeaked = strings.Contains(joined, "test-service-token-")
		f.containerCreated = true
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "--env-file" {
				raw, err := os.ReadFile(args[i+1])
				f.envCorrect = err == nil && strings.Contains(string(raw), "NELVI_CORE_URL=http://nelvi-core:8080/_nelvi/internal/services/host-call") && strings.Contains(string(raw), "NELVI_SERVICE_TOKEN=test-service-token-")
				f.fileEnvCorrect = err == nil && strings.Contains(string(raw), "NELVI_FILE_SERVICE_URL=http://nelvi-file-service:8081")
			}
		}
		for _, required := range []string{"--network nelvi-svc-net-", "--dns 127.0.0.1", "--add-host nelvi-core:172.30.0.2", "--restart always", "--read-only", "--cap-drop ALL", "--security-opt no-new-privileges:true", "--pids-limit 96", "--memory 128m", "--cpus 0.75", "--log-driver local", "max-size=10m", "max-file=3", "--user 65532:65532"} {
			if !strings.Contains(joined, required) {
				return nil, errors.New("missing hardening flag: " + required)
			}
		}
		if f.fileServiceConnected && (!strings.Contains(joined, "--add-host nelvi-file-service:172.30.0.3") || !f.fileEnvCorrect) {
			return nil, errors.New("file-enabled service is missing its restricted File Service endpoint")
		}
		for _, forbidden := range []string{"--privileged", "--network bridge", "--network host", "--network none", "--publish", " -p ", "--mount", " -v ", "/var/run/docker.sock"} {
			if strings.Contains(joined, forbidden) {
				return nil, errors.New("unsafe container option detected: " + forbidden)
			}
		}
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "--name" {
				f.name = args[i+1]
			}
			if args[i] == "--label" {
				parts := strings.SplitN(args[i+1], "=", 2)
				if len(parts) != 2 {
					continue
				}
				switch parts[0] {
				case serviceIDLabel:
					f.serviceID = parts[1]
				case serviceVersionLabel:
					f.version = parts[1]
				case artifactHashLabel:
					f.artifactHash = parts[1]
				case instanceIDLabel:
					f.instanceID = parts[1]
				case coreInstanceLabel:
					f.coreInstanceID = parts[1]
				case scopeLabel:
					f.scope = parts[1]
				case organizationIDLabel:
					f.orgID = parts[1]
				case userIDLabel:
					f.userID = parts[1]
				case networkNameLabel:
					f.networkName = parts[1]
				case serviceTokenHashLabel:
					f.serviceTokenHash = parts[1]
				case fileServiceAccessLabel:
					f.fileServiceAccess = parts[1] == "true"
				case fileServiceIPLabel:
					f.fileServiceIP = parts[1]
				case restartPolicyLabel:
					f.restartPolicy = parts[1]
				}
			}
		}
		if f.malformedCreateID {
			return []byte("warning\n" + testServiceContainerID + "\n"), nil
		}
		return []byte(testServiceContainerID + "\n"), nil
	}
	if len(args) > 1 && args[0] == "container" && args[1] == "update" {
		joined := strings.Join(args, " ")
		f.restartDisabled = strings.Contains(joined, "--restart=no")
		return nil, nil
	}
	if len(args) > 1 && args[0] == "container" && args[1] == "stop" {
		f.started = false
		f.wasStopped = true
		f.statusOverride = ""
		return nil, nil
	}
	if len(args) > 1 && args[0] == "container" && args[1] == "start" {
		if f.failContainerStart {
			return nil, errors.New("simulated container start failure")
		}
		f.started = true
		return []byte(testServiceContainerID + "\n"), nil
	}
	if len(args) > 1 && args[0] == "container" && args[1] == "inspect" {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, ".State.Health") {
			return []byte("healthy\n"), nil
		}
		if strings.Contains(joined, ".IPAddress") {
			if strings.Contains(joined, "file-service-container-id") {
				if f.fileServiceIPChanged {
					return []byte("172.30.0.99\n"), nil
				}
				return []byte("172.30.0.3\n"), nil
			}
			if f.coreIPChanged {
				return []byte("172.30.0.99\n"), nil
			}
			return []byte("172.30.0.2\n"), nil
		}
		if strings.Contains(joined, ".NetworkSettings.Networks") {
			networks := map[string]any{f.networkName: map[string]any{}}
			if f.extraInterface {
				networks["external"] = map[string]any{}
			}
			data, _ := json.Marshal(networks)
			return data, nil
		}
	}
	return nil, nil
}

func testContainerService(t *testing.T) []byte {
	t.Helper()
	doc := nar.NewDocument(nar.FormatService, "com.example.service", "1.0.0", "Example Service")
	doc.Resources = []nar.Resource{
		nar.NewResource("service.main", "source", "text/x-go", []byte("package main\nfunc main() {}\n")),
		nar.NewResource("service.mod", "text", "text/plain", []byte("module example.invalid/service\n\ngo 1.23\n")),
	}
	doc.Service = &nar.ServiceSpec{
		Execution: "container", Runtime: "go", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always", MemoryMB: 128, CPUMillis: 750, PIDsLimit: 96,
		Container: &nar.ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", Files: []nar.ServiceContainerFile{{Resource: "service.main", Path: "main.go"}, {Resource: "service.mod", Path: "go.mod"}}, Healthcheck: &nar.ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}},
	}
	artifact, err := nar.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	return artifact
}

func testContainerServiceWithFiles(t *testing.T) []byte {
	t.Helper()
	doc, err := nar.Decode(testContainerService(t))
	if err != nil {
		t.Fatal(err)
	}
	doc.Permissions = []string{"nelvi.files.use"}
	artifact, err := nar.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	return artifact
}

func TestFileServiceIsAttachedOnlyForDeclaredFileCapability(t *testing.T) {
	t.Run("without capability", func(t *testing.T) {
		runner := &fakeRunner{}
		controller := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, runner)
		deployment, err := controller.Deploy(context.Background(), testContainerService(t), DeploymentContext{InstanceID: "service:com.example.service:org:org-a", OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890"})
		if err != nil {
			t.Fatal(err)
		}
		if runner.fileServiceConnected || deployment.Service.FileServiceAccess {
			t.Fatal("service without nelvi.files.use was connected to the File Service")
		}
	})

	t.Run("with capability", func(t *testing.T) {
		runner := &fakeRunner{}
		controller := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, runner)
		deployment, err := controller.Deploy(context.Background(), testContainerServiceWithFiles(t), DeploymentContext{InstanceID: "service:com.example.service:org:org-a", OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890"})
		if err != nil {
			t.Fatal(err)
		}
		if !runner.fileServiceConnected || !deployment.Service.FileServiceAccess || deployment.Service.FileServiceIP != "172.30.0.3" {
			t.Fatalf("declared file capability was not connected to the existing File Service: %#v", deployment.Service)
		}
		if !runner.fileEnvCorrect {
			t.Fatal("File Service URL was not supplied to the service container")
		}
		items, err := controller.List(context.Background())
		if err != nil || len(items) != 1 || items[0].NetworkIsolation != "verified" {
			t.Fatalf("file-enabled service network did not verify: items=%#v err=%v", items, err)
		}
	})
}

func TestFileServiceAddressDriftQuarantinesFileEnabledService(t *testing.T) {
	runner := &fakeRunner{}
	controller := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, runner)
	if _, err := controller.Deploy(context.Background(), testContainerServiceWithFiles(t), DeploymentContext{InstanceID: "service:com.example.service:org:org-a", OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890"}); err != nil {
		t.Fatal(err)
	}
	runner.fileServiceIPChanged = true
	items, err := controller.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].NetworkIsolation != "failed" || items[0].Health != "isolation-failed" || runner.started {
		t.Fatalf("File Service IP drift must block and quarantine the file-enabled service: %#v", items)
	}
}

func TestFileCapabilityRequiresExactlyTheOwningFileService(t *testing.T) {
	runner := &fakeRunner{fileServiceMissing: true}
	controller := NewDockerControllerWithRunner(Config{TempDir: t.TempDir(), CoreInstanceID: "nelvi-instance-a"}, runner)
	_, err := controller.Deploy(context.Background(), testContainerServiceWithFiles(t), DeploymentContext{InstanceID: "service:com.example.service:org:org-a", OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890"})
	if err == nil || !strings.Contains(err.Error(), "File Service is unavailable") {
		t.Fatalf("file capability must fail clearly when the owning File Service is missing: %v", err)
	}
	if runner.containerCreated || runner.started || runner.fileServiceConnected {
		t.Fatal("service was created or connected without its owning File Service")
	}
	for _, call := range runner.calls {
		joined := strings.Join(call, " ")
		if strings.Contains(joined, "label=org.nelvi.component=file-service") && !strings.Contains(joined, "label=org.nelvi.instance=nelvi-instance-a") {
			t.Fatalf("File Service discovery was not bound to the owning Nelvi instance: %v", call)
		}
	}
}

func TestFileEnabledServiceRejectsUnexpectedNetworkPeer(t *testing.T) {
	runner := &fakeRunner{}
	controller := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, runner)
	if _, err := controller.Deploy(context.Background(), testContainerServiceWithFiles(t), DeploymentContext{InstanceID: "service:com.example.service:org:org-a", OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890"}); err != nil {
		t.Fatal(err)
	}
	runner.extraPeer = true
	items, err := controller.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].NetworkIsolation != "failed" || items[0].Health != "isolation-failed" || runner.started {
		t.Fatalf("file-enabled service accepted an unapproved network peer: %#v", items)
	}
}

func TestCPULimitString(t *testing.T) {
	for input, want := range map[uint64]string{100: "0.1", 500: "0.5", 750: "0.75", 1000: "1", 1250: "1.25", 8000: "8"} {
		if got := cpuLimitString(input); got != want {
			t.Fatalf("cpuLimitString(%d)=%q, want %q", input, got, want)
		}
	}
}

func TestFailedCandidateImageIsGarbageCollectedWithoutForce(t *testing.T) {
	runner := &fakeRunner{failContainerStart: true}
	controller := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, runner)
	_, err := controller.Deploy(context.Background(), testContainerService(t), DeploymentContext{InstanceID: "service:com.example.service:org:org-a", OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890"})
	if err == nil {
		t.Fatal("expected simulated candidate start failure")
	}
	if len(runner.imageRemovals) != 1 || runner.imageRemovals[0] != runner.image {
		t.Fatalf("failed candidate image was not cleaned up: image=%q removals=%#v", runner.image, runner.imageRemovals)
	}
	if runner.forcedImageRemoval {
		t.Fatal("image garbage collection must never force-remove an image referenced by another container")
	}
}

func TestDeployBuildsOfflineImageAndStartsCoreOnlyInternalNetwork(t *testing.T) {
	runner := &fakeRunner{}
	controller := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, runner)
	deployment, err := controller.Deploy(context.Background(), testContainerService(t), DeploymentContext{InstanceID: "service:com.example.service:org:org-a", OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890"})
	if err != nil {
		t.Fatal(err)
	}
	if deployment.Service.ID != "com.example.service" || deployment.Service.Status != "Up 1 second (healthy)" {
		t.Fatalf("unexpected deployment: %#v", deployment)
	}
	foundOfflineBuild := false
	foundInternalNetwork := false
	for _, call := range runner.calls {
		joined := strings.Join(call, " ")
		if strings.Contains(joined, "image build") {
			foundOfflineBuild = strings.Contains(joined, "--pull=false") && strings.Contains(joined, "--network=none")
			if strings.Contains(joined, "image pull") {
				t.Fatal("controller must not pull images")
			}
		}
		if strings.Contains(joined, "network create") {
			foundInternalNetwork = strings.Contains(joined, "--internal") && strings.Contains(joined, "gateway_mode_ipv4=isolated")
		}
		if strings.Contains(joined, "container create") {
			foundInternalNetwork = foundInternalNetwork && strings.Contains(joined, "--network nelvi-svc-net-") && strings.Contains(joined, "--env-file")
		}
	}
	if !foundOfflineBuild || !foundInternalNetwork || !runner.coreConnected || !runner.envCorrect || runner.tokenLeaked {
		t.Fatalf("offline build or per-service internal Core network not enforced; build=%v network=%v coreConnected=%v envCorrect=%v tokenLeaked=%v", foundOfflineBuild, foundInternalNetwork, runner.coreConnected, runner.envCorrect, runner.tokenLeaked)
	}
}

func TestRuntimeStrategyRejectsUnknownRuntimeAndNonExecutableBinary(t *testing.T) {
	files := []nar.ServiceContainerFile{{Resource: "service.main", Path: "main.js"}}
	if _, err := runtimeStrategy("perl", "main.js", nil, files); err == nil {
		t.Fatal("unknown runtime should be rejected")
	}
	if _, err := runtimeStrategy("binary", "main.js", nil, files); err == nil {
		t.Fatal("binary entry without executable bit should be rejected")
	}
}

func TestContainerServiceRejectsManualStart(t *testing.T) {
	doc, err := nar.Decode(testContainerService(t))
	if err != nil {
		t.Fatal(err)
	}
	doc.Service.Start = "manual"
	if _, err := nar.Encode(doc); err == nil {
		t.Fatal("organization services must not support manual startup")
	}
}

func TestDeploymentContextMustMatchServiceScope(t *testing.T) {
	if err := validateDeploymentContext("com.example.service", "installation", DeploymentContext{InstanceID: "service:com.example.service", ServiceToken: "test-service-token-012345678901234567890"}); err != nil {
		t.Fatalf("valid installation context rejected: %v", err)
	}
	if err := validateDeploymentContext("com.example.service", "organization", DeploymentContext{InstanceID: "service:com.example.service:org:org-1", OrganizationID: "org-1"}); err != nil {
		t.Fatalf("valid organization context rejected: %v", err)
	}
	if err := validateDeploymentContext("com.example.service", "user", DeploymentContext{InstanceID: "service:com.example.service:org:org-1:user:user-1", OrganizationID: "org-1", UserID: "user-1"}); err != nil {
		t.Fatalf("valid user context rejected: %v", err)
	}
	if err := validateDeploymentContext("com.example.service", "organization", DeploymentContext{InstanceID: "service:com.example.service:org:org-2", OrganizationID: "org-1"}); err == nil {
		t.Fatal("mismatched organization context accepted")
	}
	if err := validateDeploymentContext("com.example.service", "installation", DeploymentContext{InstanceID: "service:com.example.service:org:org-1", OrganizationID: "org-1"}); err == nil {
		t.Fatal("installation service accepted tenant context")
	}
}

func TestDockerHealthFromStatusSeparatesHealthyUnhealthyAndStopped(t *testing.T) {
	for status, want := range map[string]string{
		"Up 1 minute (healthy)": "healthy", "Up 1 second (health: starting)": "starting", "Up 1 minute (unhealthy)": "unhealthy", "Up 1 minute": "running", "Exited (1) 2 minutes ago": "stopped", "Created": "created",
	} {
		if got := healthFromDockerStatus(status); got != want {
			t.Errorf("healthFromDockerStatus(%q)=%q; want %q", status, got, want)
		}
	}
}

// Network drift is a security boundary, not a cosmetic health condition.
func TestNetworkIsolationRejectsNonIsolatedGatewayAndUnexpectedPeers(t *testing.T) {
	for _, tc := range []struct {
		name      string
		configure func(*fakeRunner)
	}{
		{name: "host-gateway", configure: func(f *fakeRunner) { f.badNetwork = true }},
		{name: "third-network-peer", configure: func(f *fakeRunner) { f.extraPeer = true }},
		{name: "unexpected-secondary-interface", configure: func(f *fakeRunner) { f.extraInterface = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{}
			controller := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, runner)
			if _, err := controller.Deploy(context.Background(), testContainerService(t), DeploymentContext{InstanceID: "service:com.example.service:org:org-a", OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890"}); err != nil {
				t.Fatal(err)
			}
			tc.configure(runner)
			items, err := controller.List(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if len(items) != 1 || items[0].Health != "isolation-failed" || items[0].NetworkIsolation != "failed" || strings.HasPrefix(strings.ToLower(items[0].Status), "up ") {
				t.Fatalf("unsafe network reported as healthy: %#v", items)
			}
			if runner.started {
				t.Fatal("unsafe running service must be quarantined")
			}
			if err := controller.Action(context.Background(), "com.example.service", "service:com.example.service:org:org-a", "start"); err == nil {
				t.Fatal("failed isolation must block start")
			}
		})
	}
}

func TestNetworkIsolationRejectsCoreIPDrift(t *testing.T) {
	runner := &fakeRunner{}
	controller := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, runner)
	if _, err := controller.Deploy(context.Background(), testContainerService(t), DeploymentContext{InstanceID: "service:com.example.service:org:org-a", OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890"}); err != nil {
		t.Fatal(err)
	}
	runner.coreIPChanged = true
	items, err := controller.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Health != "isolation-failed" || runner.started {
		t.Fatalf("Core IP change must invalidate static Core host and quarantine service: %#v", items)
	}
}

func TestEveryServiceResourceIsBoundToOneCoreInstance(t *testing.T) {
	runner := &fakeRunner{}
	c := NewDockerControllerWithRunner(Config{CoreInstanceID: "installation-b", TempDir: t.TempDir()}, runner)
	_, err := c.Deploy(context.Background(), testContainerService(t), DeploymentContext{InstanceID: "service:com.example.service:org:org-default", OrganizationID: "org-default", ServiceToken: "test-service-token-012345678901234567890"})
	if err != nil {
		t.Fatal(err)
	}
	if runner.coreInstanceID != "installation-b" {
		t.Fatalf("service container lacked Core instance ownership label: %q", runner.coreInstanceID)
	}
	for _, call := range runner.calls {
		joined := strings.Join(call, " ")
		switch {
		case strings.Contains(joined, "container ls") && strings.Contains(joined, "org.nelvi.component=service"):
			if !strings.Contains(joined, "label=org.nelvi.instance=installation-b") {
				t.Fatalf("service inventory can observe foreign instances: %v", call)
			}
		case strings.Contains(joined, "network create"):
			if !strings.Contains(joined, "--label org.nelvi.instance=installation-b") {
				t.Fatalf("service network lacks owning instance: %v", call)
			}
		case strings.Contains(joined, "image build"):
			if !strings.Contains(joined, "--label org.nelvi.instance=installation-b") {
				t.Fatalf("service image lacks owning instance: %v", call)
			}
		}
	}
}

func TestRestartingServiceCannotBypassStop(t *testing.T) {
	runner := &fakeRunner{}
	c := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, runner)
	_, err := c.Deploy(context.Background(), testContainerService(t), DeploymentContext{InstanceID: "service:com.example.service:org:org-a", OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890"})
	if err != nil {
		t.Fatal(err)
	}
	runner.statusOverride = "Restarting (1) 2 seconds ago"
	before := len(runner.calls)
	if err := c.Action(context.Background(), "com.example.service", "service:com.example.service:org:org-a", "stop"); err != nil {
		t.Fatal(err)
	}
	var updated, stopped bool
	for _, call := range runner.calls[before:] {
		joined := strings.Join(call, " ")
		if strings.Contains(joined, "container update --restart=no") {
			updated = true
		}
		if strings.Contains(joined, "container stop --time 10") {
			stopped = true
		}
	}
	if !updated || !stopped {
		t.Fatal("Restarting container did not have restart policy disabled and stop command issued")
	}
}

func TestContainerNARRejectsUnsupportedRuntimeAndCoreCallbacks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		modify func(*nar.ServiceSpec)
	}{
		{"unsupported runtime", func(s *nar.ServiceSpec) { s.Runtime = "rust" }},
		{"legacy timer", func(s *nar.ServiceSpec) { s.Timers = []nar.ServiceTimer{{ID: "tick", Handler: "run", EveryMs: 1000}} }},
		{"legacy event callback", func(s *nar.ServiceSpec) {
			s.Subscriptions = []nar.ServiceSubscription{{Event: "com.example.changed", Handler: "run"}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := nar.Decode(testContainerService(t))
			if err != nil {
				t.Fatal(err)
			}
			tc.modify(doc.Service)
			if _, err := nar.Encode(doc); err == nil {
				t.Fatal("unsafe or unsupported container NAR was accepted")
			}
		})
	}
}

func TestDockerCLIAlwaysTargetsConfiguredUnixSocket(t *testing.T) {
	host := "unix:///var/run/nelvi-docker/docker.sock"
	got := dockerCLIArgs(host, "info", "--format", "{{.ID}}")
	want := []string{"--host", host, "info", "--format", "{{.ID}}"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("Docker CLI arguments = %#v; want %#v", got, want)
	}
}

func TestValidateDockerHostRequiresLocalUnixSocket(t *testing.T) {
	for _, raw := range []string{"unix:///var/run/docker.sock", "unix:///run/nelvi/docker.sock"} {
		if err := ValidateDockerHost(raw); err != nil {
			t.Errorf("valid Docker socket %q rejected: %v", raw, err)
		}
	}
	for _, raw := range []string{"", "tcp://127.0.0.1:2375", "http://docker:2375", "unix://relative.sock", "unix:///tmp/docker.sock?x=1"} {
		if err := ValidateDockerHost(raw); err == nil {
			t.Errorf("unsafe or invalid Docker endpoint %q accepted", raw)
		}
	}
}

func TestRuntimeReadinessRequiresEngine28AndPinsDaemonIdentity(t *testing.T) {
	runner := &fakeRunner{}
	controller := NewDockerControllerWithRunner(Config{DockerHost: "unix:///var/run/nelvi-docker/docker.sock", ExpectedDaemonID: "test-daemon-id", RequireExpectedDaemon: true}, runner)
	status, err := controller.RuntimeReadiness(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status.EngineVersion != "28.0.1" || !status.Isolated || status.DaemonID != "test-daemon-id" {
		t.Fatalf("unexpected runtime readiness: %#v", status)
	}
	controller.cfg.ExpectedDaemonID = "host-docker-daemon"
	if _, err := controller.RuntimeReadiness(context.Background()); err == nil {
		t.Fatal("a different Docker daemon must be rejected")
	}
	controller.cfg.ExpectedDaemonID = ""
	if _, err := controller.RuntimeReadiness(context.Background()); err == nil {
		t.Fatal("strict isolated runtime must reject a missing expected daemon ID")
	}
}

func TestDockerEngineVersionGate(t *testing.T) {
	for version, want := range map[string]bool{
		"28.0.0": true, "28.0.1": true, "29.1.0": true, "v28.0.0": true,
		"27.5.1": false, "28.0.0-rc.1": false, "not-a-version": false, "28.0": false,
	} {
		if got := dockerEngineAtLeast(version, 28, 0, 0); got != want {
			t.Errorf("dockerEngineAtLeast(%q)=%v, want %v", version, got, want)
		}
	}
}

func TestDeployRejectsWrongDaemonBeforeBuildingImage(t *testing.T) {
	runner := &fakeRunner{}
	controller := NewDockerControllerWithRunner(Config{DockerHost: "unix:///var/run/nelvi-docker/docker.sock", ExpectedDaemonID: "another-daemon", RequireExpectedDaemon: true, TempDir: t.TempDir()}, runner)
	_, err := controller.Deploy(context.Background(), testContainerService(t), DeploymentContext{InstanceID: "service:com.example.service:org:org-a", OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890"})
	if err == nil || !strings.Contains(err.Error(), "identity mismatch") {
		t.Fatalf("deployment should fail on unexpected Docker daemon: %v", err)
	}
	for _, call := range runner.calls {
		if len(call) > 1 && call[0] == "image" && call[1] == "build" {
			t.Fatal("image build started before Docker daemon identity was verified")
		}
	}
}

// The controller root filesystem is read-only in both Compose deployments.
// The actual Docker CLI and buildx must not use HOME/.docker for writable state.
func TestExecRunnerUsesPrivateWritableDockerConfig(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "controller-tmp", "docker-config")
	binary := filepath.Join(root, "fake-docker")
	script := "#!/bin/sh\n" +
		"test \"$DOCKER_CONFIG\" = \"$EXPECTED_DOCKER_CONFIG\" || exit 23\n" +
		"mkdir -p \"$DOCKER_CONFIG/buildx\" || exit 24\n" +
		"echo private-docker-config-ok\n"
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", filepath.Join(root, "unwritable-home"))
	t.Setenv("DOCKER_CONFIG", filepath.Join(root, "unwritable-home", ".docker"))
	t.Setenv("EXPECTED_DOCKER_CONFIG", configDir)
	runner := execRunner{binary: binary, configDir: configDir}
	output, err := runner.Run(context.Background(), "", "image", "build", ".")
	if err != nil || strings.TrimSpace(string(output)) != "private-docker-config-ok" {
		t.Fatalf("Docker CLI could not write private buildx state: output=%q err=%v", output, err)
	}
	if info, err := os.Stat(configDir); err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("Docker config directory permissions must be private: info=%v err=%v", info, err)
	}
	if _, err := os.Stat(filepath.Join(configDir, "buildx")); err != nil {
		t.Fatalf("Docker buildx write path not available: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "unwritable-home", ".docker")); !os.IsNotExist(err) {
		t.Fatalf("Docker CLI unexpectedly wrote under HOME: %v", err)
	}
}

// Docker CLI warnings on stderr must not be accidentally treated as a
// Docker-generated identifier or JSON payload (even on exit status zero).
func TestExecRunnerSeparatesSuccessfulStdoutAndStderr(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "fake-docker")
	script := "#!/bin/sh\n" +
		"echo 'WARNING: transient docker diagnostic' >&2\n" +
		"echo '847f2f0d719beb0efd3b191599f07456f55f1038524e7da69569c83b9ba864b4'\n"
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	runner := execRunner{binary: binary, configDir: filepath.Join(root, "config")}
	output, err := runner.Run(context.Background(), "", "container", "create", "test-image")
	if err != nil {
		t.Fatal(err)
	}
	id, err := parseCreatedContainerID(output)
	if err != nil || id != testServiceContainerID {
		t.Fatalf("stderr warning polluted Docker ID: id=%q err=%v", id, err)
	}
}

func TestExecRunnerReportsDockerStderrOnFailure(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "fake-docker")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\necho 'docker daemon says no' >&2\nexit 19\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	runner := execRunner{binary: binary, configDir: filepath.Join(root, "config")}
	_, err := runner.Run(context.Background(), "", "container", "create", "test-image")
	if err == nil || !strings.Contains(err.Error(), "docker daemon says no") {
		t.Fatalf("Docker failure lost stderr diagnostic: %v", err)
	}
}

func TestDeployRejectsAmbiguousDockerCreateIDAndCleansUpByName(t *testing.T) {
	runner := &fakeRunner{malformedCreateID: true}
	controller := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, runner)
	_, err := controller.Deploy(context.Background(), testContainerService(t), DeploymentContext{InstanceID: "service:com.example.service:org:org-a", OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890"})
	if err == nil || !strings.Contains(err.Error(), "did not return exactly one") {
		t.Fatalf("ambiguous Docker output was accepted: %v", err)
	}
	if !runner.removedBadCandidate || runner.started {
		t.Fatalf("invalid Docker ID must remove the trusted named candidate before any start: removed=%v started=%v", runner.removedBadCandidate, runner.started)
	}
}

func TestParseCreatedContainerIDRejectsMalformedOrMixedOutput(t *testing.T) {
	for _, raw := range []string{"", "container-id", "warning\n" + testServiceContainerID, testServiceContainerID + "\nextra", testServiceContainerID[:63], fmt.Sprintf("%s ", testServiceContainerID[:40]) + "?"} {
		if _, err := parseCreatedContainerID([]byte(raw)); err == nil {
			t.Fatalf("accepted malformed Docker container identity: %q", raw)
		}
	}
	if id, err := parseCreatedContainerID([]byte(testServiceContainerID + "\n")); err != nil || id != testServiceContainerID {
		t.Fatalf("rejected canonical Docker container identity: id=%q err=%v", id, err)
	}
}

// Docker does not guarantee that a merely *created* container appears in
// `docker network inspect .Containers`. Production Docker can report Core as
// the only active participant until the candidate is started. Its configured
// network attachment must be checked before startup; the active topology must
// then be checked strictly once the service is running.
func TestDeployAcceptsCreatedContainerWithoutActiveNetworkEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name      string
		withFiles bool
	}{
		{name: "core-only"},
		{name: "core-and-file-service", withFiles: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{hideCreatedEndpoint: true}
			controller := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, runner)
			artifact := testContainerService(t)
			if tc.withFiles {
				artifact = testContainerServiceWithFiles(t)
			}
			instance := "service:com.example.service:org:org-a"
			deployment, err := controller.Deploy(context.Background(), artifact, DeploymentContext{
				InstanceID: instance, OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890",
			})
			if err != nil {
				t.Fatalf("created container excluded from Docker's active network list must not prevent deployment: %v", err)
			}
			if !runner.started || deployment.Service.NetworkIsolation != "verified" {
				t.Fatalf("service must pass strict post-start verification: started=%v, service=%+v", runner.started, deployment.Service)
			}
		})
	}
}

func TestDeployStillRejectsUntrustedPeerBeforeFirstStart(t *testing.T) {
	runner := &fakeRunner{hideCreatedEndpoint: true, extraPeerAfterCreate: true}
	controller := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, runner)
	_, err := controller.Deploy(context.Background(), testContainerService(t), DeploymentContext{
		InstanceID: "service:com.example.service:org:org-a", OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890",
	})
	if err == nil || !strings.Contains(err.Error(), "unexpected container on isolated service network") {
		t.Fatalf("unexpected network peer must block deployment before startup: %v", err)
	}
	if runner.started {
		t.Fatal("unsafe candidate must never be started")
	}
}

func TestDeployStillRejectsMissingActiveEndpointAfterStart(t *testing.T) {
	runner := &fakeRunner{hideCreatedEndpoint: true, hideRunningEndpoint: true}
	controller := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, runner)
	_, err := controller.Deploy(context.Background(), testContainerService(t), DeploymentContext{
		InstanceID: "service:com.example.service:org:org-a", OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890",
	})
	if err == nil || !strings.Contains(err.Error(), "post-start health and network isolation verification") {
		t.Fatalf("missing running service endpoint must fail closed after start: %v", err)
	}
	started := false
	for _, call := range runner.calls {
		if len(call) > 1 && call[0] == "container" && call[1] == "start" {
			started = true
		}
	}
	if !started {
		t.Fatal("test must exercise post-start network verification")
	}
}

// Docker Engine may omit a stopped service from network inspect's active
// Containers map. A stopped service retains its static network attachment,
// but must pass full verification again after it starts.
func TestStoppedServiceMayRestartWithVerifiedConfiguredNetwork(t *testing.T) {
	runner := &fakeRunner{retainStopped: true, hideStoppedEndpoint: true}
	c := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, runner)
	instance := "service:com.example.service:org:org-a"
	if _, err := c.Deploy(context.Background(), testContainerService(t), DeploymentContext{InstanceID: instance, OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890"}); err != nil {
		t.Fatal(err)
	}
	if err := c.Action(context.Background(), "com.example.service", instance, "stop"); err != nil {
		t.Fatal(err)
	}
	items, err := c.List(context.Background())
	if err != nil || len(items) != 1 || items[0].Health != "stopped" || items[0].NetworkIsolation != "verified" {
		t.Fatalf("stopped container with verified attachment must remain restartable: %#v, %v", items, err)
	}
	if err := c.Action(context.Background(), "com.example.service", instance, "start"); err != nil {
		t.Fatalf("failed to start stopped service after preflight network verification: %v", err)
	}
	if !runner.started {
		t.Fatal("container was not started")
	}
}

func TestStoppedServiceRejectsNetworkDriftBeforeRestart(t *testing.T) {
	runner := &fakeRunner{retainStopped: true, hideStoppedEndpoint: true}
	c := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, runner)
	instance := "service:com.example.service:org:org-a"
	if _, err := c.Deploy(context.Background(), testContainerService(t), DeploymentContext{InstanceID: instance, OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890"}); err != nil {
		t.Fatal(err)
	}
	if err := c.Action(context.Background(), "com.example.service", instance, "stop"); err != nil {
		t.Fatal(err)
	}
	runner.extraInterface = true
	items, err := c.List(context.Background())
	if err != nil || len(items) != 1 || items[0].NetworkIsolation != "failed" || !strings.Contains(items[0].IsolationError, "another network") {
		t.Fatalf("unsafe stopped network must fail closed with specific reason: %#v, %v", items, err)
	}
	if err := c.Action(context.Background(), "com.example.service", instance, "start"); err == nil {
		t.Fatal("network drift was allowed to start a stopped container")
	}
	if runner.started {
		t.Fatal("unsafe container was started")
	}
}

func TestActiveNetworkIsolationFailureCarriesSpecificReason(t *testing.T) {
	runner := &fakeRunner{}
	c := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, runner)
	instance := "service:com.example.service:org:org-a"
	if _, err := c.Deploy(context.Background(), testContainerService(t), DeploymentContext{InstanceID: instance, OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890"}); err != nil {
		t.Fatal(err)
	}
	runner.extraPeer = true
	items, err := c.List(context.Background())
	if err != nil || len(items) != 1 || items[0].NetworkIsolation != "failed" || !strings.Contains(items[0].IsolationError, "unexpected container on isolated service network") {
		t.Fatalf("network verification reason was lost: %#v, %v", items, err)
	}
	if runner.started {
		t.Fatal("unexpected network participant must quarantine the running service")
	}
}

func TestCoreAndFileServiceLookupIgnoreStaleStoppedContainers(t *testing.T) {
	runner := &fakeRunner{}
	c := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, runner)
	if _, err := c.Deploy(context.Background(), testContainerServiceWithFiles(t), DeploymentContext{InstanceID: "service:com.example.service:org:org-a", OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890"}); err != nil {
		t.Fatal(err)
	}
	var coreFilter, fileFilter bool
	for _, args := range runner.calls {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "container ls") && strings.Contains(joined, "org.nelvi.component=core") {
			coreFilter = strings.Contains(joined, "--filter status=running") && !strings.Contains(joined, "--all")
		}
		if strings.Contains(joined, "container ls") && strings.Contains(joined, "org.nelvi.component=file-service") {
			fileFilter = strings.Contains(joined, "--filter status=running") && !strings.Contains(joined, "--all")
		}
	}
	if !coreFilter || !fileFilter {
		t.Fatalf("peer discovery must not count old stopped containers: core=%v file=%v", coreFilter, fileFilter)
	}
}

// A concurrent status refresh must not inspect an intentionally removed
// network in the gap between retiring it and creating the new candidate.
// Previously List could see a transient 404, quarantine the container and
// persist a misleading isolation-failed state during an otherwise safe redeploy.
type networkTransitionRunner struct {
	base       *fakeRunner
	entered    chan struct{}
	release    chan struct{}
	unexpected chan struct{}
	paused     atomic.Bool
}

func (r *networkTransitionRunner) Run(ctx context.Context, dir string, args ...string) ([]byte, error) {
	if len(args) > 1 && args[0] == "network" && args[1] == "rm" && !r.paused.Swap(true) {
		close(r.entered)
		select {
		case <-r.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		r.paused.Store(false)
	}
	if r.paused.Load() {
		select {
		case r.unexpected <- struct{}{}:
		default:
		}
		return nil, errors.New("status poll touched network during pending replacement")
	}
	return r.base.Run(ctx, dir, args...)
}

func TestConcurrentListCannotQuarantineNetworkDuringDeploymentReplacement(t *testing.T) {
	r := &networkTransitionRunner{
		base:    &fakeRunner{hideCreatedEndpoint: true},
		entered: make(chan struct{}), release: make(chan struct{}), unexpected: make(chan struct{}, 1),
	}
	c := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, r)
	instance := "service:com.example.service:org:org-a"
	deploymentDone := make(chan error, 1)
	go func() {
		_, err := c.Deploy(context.Background(), testContainerService(t), DeploymentContext{
			InstanceID: instance, OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890",
		})
		deploymentDone <- err
	}()
	select {
	case <-r.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("deployment did not begin replacing network")
	}
	listDone := make(chan error, 1)
	go func() {
		items, err := c.List(context.Background())
		if err == nil && (len(items) != 1 || items[0].NetworkIsolation != "verified") {
			err = errors.New("status poll must observe completed verified deployment")
		}
		listDone <- err
	}()
	select {
	case <-r.unexpected:
		t.Fatal("status poll inspected transient Docker topology during redeploy")
	case err := <-listDone:
		t.Fatalf("status poll returned before redeploy finished: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(r.release)
	select {
	case err := <-deploymentDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("deployment deadlocked with status polling")
	}
	select {
	case err := <-listDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("status poll did not resume after deployment")
	}
}

func TestMissingServiceNetworkFailsClosedButRedeployCanRecover(t *testing.T) {
	r := &fakeRunner{hideCreatedEndpoint: true}
	c := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, r)
	instance := "service:com.example.service:org:org-a"
	artifact := testContainerService(t)
	ctx := DeploymentContext{InstanceID: instance, OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890"}
	if _, err := c.Deploy(context.Background(), artifact, ctx); err != nil {
		t.Fatal(err)
	}
	r.networkMissing = true // Simulate a deleted network from an earlier failed attempt.
	items, err := c.List(context.Background())
	if err != nil || len(items) != 1 || items[0].Health != "isolation-failed" || !strings.Contains(items[0].IsolationError, "not found") || r.started {
		t.Fatalf("missing network must quarantine running workload: items=%#v err=%v", items, err)
	}
	if err := c.Action(context.Background(), "com.example.service", instance, "start"); err == nil {
		t.Fatal("missing network must not permit container restart")
	}
	deployed, err := c.Deploy(context.Background(), artifact, ctx)
	if err != nil {
		t.Fatalf("fresh verified deployment should recreate missing network: %v", err)
	}
	if !r.started || r.networkMissing || deployed.Service.NetworkIsolation != "verified" {
		t.Fatalf("replacement did not restore verified service network: %#v", deployed.Service)
	}
}

// A manual stop must not change the restart intent declared in the signed NAR.
func TestServiceRestartRestoresDeclaredPolicyNotAlways(t *testing.T) {
	for _, tc := range []struct{ name, docker string }{
		{"never", "no"},
		{"on-failure", "on-failure"},
		{"always", "always"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			artifact, err := nar.Decode(testContainerService(t))
			if err != nil {
				t.Fatal(err)
			}
			// The current signed container NAR contract requires always; a
			// label-level test also verifies fail-safe policy restoration.
			raw, err := nar.Encode(artifact)
			if err != nil {
				t.Fatal(err)
			}
			runner := &fakeRunner{}
			c := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, runner)
			instance := "service:com.example.service:org:org-a"
			if _, err := c.Deploy(context.Background(), raw, DeploymentContext{InstanceID: instance, OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890"}); err != nil {
				t.Fatal(err)
			}
			if err := c.Action(context.Background(), "com.example.service", instance, "stop"); err != nil {
				t.Fatal(err)
			}
			runner.restartPolicy = tc.docker
			before := len(runner.calls)
			if err := c.Action(context.Background(), "com.example.service", instance, "start"); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, call := range runner.calls[before:] {
				if strings.Join(call, " ") == "container update --restart="+tc.docker+" "+testServiceContainerID {
					found = true
				}
				if strings.Contains(strings.Join(call, " "), "--restart=always") && tc.docker != "always" {
					t.Fatalf("restart policy unexpectedly escalated: %v", call)
				}
			}
			if !found {
				t.Fatalf("missing original restart policy %q", tc.docker)
			}
		})
	}
}

func TestRemoveIsScopedAndCleansContainerNetworkAndImage(t *testing.T) {
	runner := &fakeRunner{}
	c := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, runner)
	instance := "service:com.example.service:org:org-a"
	if _, err := c.Deploy(context.Background(), testContainerService(t), DeploymentContext{InstanceID: instance, OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890"}); err != nil {
		t.Fatal(err)
	}
	before := len(runner.calls)
	if err := c.Action(context.Background(), "com.example.service", "", "remove"); err == nil {
		t.Fatal("remove without exact instance allowed")
	}
	if len(runner.calls) != before {
		t.Fatal("ambiguous remove touched Docker")
	}
	if err := c.Action(context.Background(), "com.example.service", instance, "remove"); err != nil {
		t.Fatal(err)
	}
	var removedContainer, removedNetwork, removedImage bool
	for _, call := range runner.calls[before:] {
		joined := strings.Join(call, " ")
		if joined == "container rm --force "+testServiceContainerID {
			removedContainer = true
		}
		if joined == "network rm "+runner.networkName {
			removedNetwork = true
		}
		if joined == "image rm "+runner.image {
			removedImage = true
		}
	}
	if !removedContainer || !removedNetwork || !removedImage {
		t.Fatalf("incomplete removal: container=%v network=%v image=%v", removedContainer, removedNetwork, removedImage)
	}
	if runner.containerCreated || !runner.networkMissing {
		t.Fatal("Docker resources still present")
	}
}

func TestMissingRestartPolicyFailsClosed(t *testing.T) {
	for _, policy := range []string{"", "unless-stopped", "always --privileged"} {
		if _, err := validatedRestartPolicy(policy); err == nil {
			t.Fatalf("accepted %q", policy)
		}
	}
}

// An interrupted earlier uninstall can leave only an isolated bridge attached
// to Core. A later reconciliation must still be able to reclaim that bridge.
func TestRemoveRecoversOrphanNetworkAfterContainerWasAlreadyDeleted(t *testing.T) {
	runner := &fakeRunner{}
	c := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, runner)
	instance := "service:com.example.service:org:org-a"
	_, err := c.Deploy(context.Background(), testContainerService(t), DeploymentContext{InstanceID: instance, OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890"})
	if err != nil {
		t.Fatal(err)
	}
	runner.containerCreated = false
	runner.started = false
	before := len(runner.calls)
	if err := c.Action(context.Background(), "com.example.service", instance, "remove"); err != nil {
		t.Fatal(err)
	}
	if !runner.networkMissing {
		t.Fatal("retired network was not reclaimed")
	}
	for _, call := range runner.calls[before:] {
		if strings.Join(call, " ") == "container rm --force "+testServiceContainerID {
			t.Fatal("attempted to remove absent container")
		}
	}
}

func TestRemoveCannotAffectDifferentOrganizationInstance(t *testing.T) {
	runner := &fakeRunner{}
	c := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, runner)
	instance := "service:com.example.service:org:org-a"
	_, err := c.Deploy(context.Background(), testContainerService(t), DeploymentContext{InstanceID: instance, OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890"})
	if err != nil {
		t.Fatal(err)
	}
	before := len(runner.calls)
	if err := c.Action(context.Background(), "com.example.service", "service:com.example.service:org:org-b", "remove"); err != nil {
		t.Fatal(err)
	}
	if !runner.containerCreated || runner.networkMissing {
		t.Fatal("unrelated organization resources deleted")
	}
	for _, call := range runner.calls[before:] {
		joined := strings.Join(call, " ")
		if strings.Contains(joined, "container rm --force") || strings.Contains(joined, "network rm") {
			t.Fatalf("destructive action for foreign instance: %q", joined)
		}
	}
}
