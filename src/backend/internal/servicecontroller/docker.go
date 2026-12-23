package servicecontroller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"nelvi/internal/runtimeprovider"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"nelvi/internal/distribution"
	"nelvi/internal/nar"
)

const (
	managedLabel           = "org.nelvi.managed"
	coreInstanceLabel      = "org.nelvi.instance"
	restartPolicyLabel     = "org.nelvi.service-restart-policy"
	componentLabel         = "org.nelvi.component"
	serviceIDLabel         = "org.nelvi.service-id"
	serviceVersionLabel    = "org.nelvi.service-version"
	artifactHashLabel      = "org.nelvi.service-artifact-sha256"
	instanceIDLabel        = "org.nelvi.service-instance-id"
	scopeLabel             = "org.nelvi.service-scope"
	organizationIDLabel    = "org.nelvi.organization-id"
	userIDLabel            = "org.nelvi.user-id"
	networkNameLabel       = "org.nelvi.service-network"
	serviceTokenHashLabel  = "org.nelvi.service-token-sha256"
	coreIPLabel            = "org.nelvi.core-ip"
	fileServiceAccessLabel = "org.nelvi.service-file-access"
	fileServiceIPLabel     = "org.nelvi.file-service-ip"
	maxLogTail             = 2000
	systemVolumeLabel      = "org.nelvi.system-volume"
	systemImageLabel       = "org.nelvi.system-image-digest"
)

var (
	dockerSlugPattern  = regexp.MustCompile(`[^a-z0-9-]+`)
	contextIDPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,511}$`)
	containerIDPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
	scopeIDPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
)

type Config struct {
	DockerBinary             string
	DockerHost               string
	ExpectedDaemonID         string
	RequireExpectedDaemon    bool
	TempDir                  string
	HealthWait               time.Duration
	TerminalImageVersion     string
	TerminalRuntimeDisabled  bool
	ManagedNativeEgress      bool
	NativeImageProvider      bool
	NativeRuntimeRelease     string
	NativeRuntimeImageID     string
	NativeV2                 *NativeV2Adapter
	NativeEgressParent       context.Context
	NativeEgressAuthorize    func(context.Context, runtimeprovider.Session) error
	NativeLifecycleAuthorize func(context.Context, runtimeprovider.NativeLifecycleAuthorization) error
	NativeAPKAuthorize       func(context.Context, runtimeprovider.NativeAPKInstallProof) (nar.NativeInstallDeclaration, error)
	NativeGeneration         runtimeprovider.NativeLifecycle
	NativeProviderID         string
	NativeFixtureImageID     string            // opt-in, development-only pinned image ID
	NativeImageApprovals     map[string]string // explicitly approved local native image digest -> image ID (laboratory only)
	NativeImageApproval      func(context.Context, string) (string, error)
	NativeImageReferenceLock func(context.Context) (func(), error)
	CoreInstanceID           string
	HostID                   string // operator-assigned controller node identity
}

type CommandRunner interface {
	Run(context.Context, string, ...string) ([]byte, error)
}

type execRunner struct {
	binary    string
	host      string
	configDir string
}

func dockerCLIArgs(host string, args ...string) []string {
	if strings.TrimSpace(host) == "" {
		return append([]string(nil), args...)
	}
	out := make([]string, 0, len(args)+2)
	out = append(out, "--host", host)
	return append(out, args...)
}

// ValidateDockerHost deliberately accepts only a local Unix socket. Remote Docker
// endpoints need a separately authenticated NService Node Agent and are not a
// safe substitute for the isolated runtime boundary in this build.
func ValidateDockerHost(raw string) error {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil || parsed.Scheme != "unix" || parsed.Host != "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || !filepath.IsAbs(parsed.Path) {
		return errors.New("NService Docker host must be an absolute local unix:// socket path")
	}
	if strings.ContainsAny(parsed.Path, "\r\n\x00") {
		return errors.New("NService Docker socket path contains invalid characters")
	}
	return nil
}

func (r execRunner) Run(ctx context.Context, dir string, args ...string) ([]byte, error) {
	// Docker CLI/buildx writes state below DOCKER_CONFIG, defaulting to
	// /root/.docker. The NService controller intentionally has a read-only
	// root filesystem, so use only its already writable private tmpfs.
	if err := os.MkdirAll(r.configDir, 0o700); err != nil {
		return nil, fmt.Errorf("prepare private Docker CLI config: %w", err)
	}
	cmd := exec.CommandContext(ctx, r.binary, dockerCLIArgs(r.host, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "DOCKER_CONFIG="+r.configDir)
	// Docker writes command data/IDs/JSON to stdout, but diagnostics and
	// warnings to stderr. Combining them corrupts a successful `container
	// create` ID (and may corrupt JSON used for security verification).
	// Never use stderr as an authoritative Docker response on success.
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = strings.TrimSpace(string(out))
		}
		if len(message) > 4096 {
			message = message[len(message)-4096:]
		}
		return nil, fmt.Errorf("docker %s failed: %w: %s", args[0], err, message)
	}
	return out, nil
}

// parseCreatedContainerID only accepts a canonical, unambiguous Docker ID.
// A successful CLI response can still be unusable when a runner accidentally
// merges command stdout with warnings written on stderr. Fail closed before
// passing any possibly polluted identity to inspect/start/remove.
func parseCreatedContainerID(output []byte) (string, error) {
	id := strings.TrimSpace(string(output))
	if !containerIDPattern.MatchString(id) {
		return "", errors.New("Docker container create did not return exactly one 64-character hexadecimal container ID")
	}
	return id, nil
}

// SystemImageBinding is selected by Core from the verified, immutable
// distribution. It is NEVER accepted from an untrusted NAR manifest.
type SystemImageBinding struct {
	Reference      string `json:"-"`
	ArtifactSHA256 string `json:"-"`
	DataPath       string `json:"-"`
}

type DeploymentContext struct {
	InstanceID     string             `json:"instanceId"`
	OrganizationID string             `json:"organizationId,omitempty"`
	UserID         string             `json:"userId,omitempty"`
	ServiceToken   string             `json:"-"`
	StartNow       bool               `json:"-"`
	SystemImage    SystemImageBinding `json:"-"`
}

type ServiceStatus struct {
	ID                string `json:"id"`
	Version           string `json:"version"`
	InstanceID        string `json:"instanceId"`
	Scope             string `json:"scope"`
	OrganizationID    string `json:"organizationId,omitempty"`
	UserID            string `json:"userId,omitempty"`
	ContainerID       string `json:"containerId"`
	ContainerName     string `json:"containerName"`
	Image             string `json:"image"`
	Status            string `json:"status"`
	ArtifactSHA256    string `json:"artifactSha256,omitempty"`
	NetworkName       string `json:"networkName,omitempty"`
	ServiceTokenHash  string `json:"-"`
	RestartPolicy     string `json:"-"`
	CoreIP            string `json:"-"`
	FileServiceAccess bool   `json:"-"`
	FileServiceIP     string `json:"-"`
	NetworkIsolation  string `json:"networkIsolation"`
	IsolationError    string `json:"isolationError,omitempty"`
	HostID            string `json:"hostId,omitempty"`
	Health            string `json:"health"`
}

// ServiceMetrics reports an observed, read-only Docker resource snapshot.
type ServiceMetrics = runtimeprovider.ResourceMetrics

type ServiceDiagnostics struct {
	Service           ServiceStatus  `json:"service"`
	Metrics           ServiceMetrics `json:"metrics"`
	ObservedAt        time.Time      `json:"observedAt"`
	ContainerObserved bool           `json:"containerObserved"`
	RuntimeState      string         `json:"runtimeState,omitempty"`
	LastError         string         `json:"lastError,omitempty"`
}

// DiagnosticController is optional so existing lifecycle/worker controller stubs remain compatible.
type DiagnosticController interface {
	Diagnostics(context.Context, string, string) (ServiceDiagnostics, error)
}

type Deployment struct {
	Service  ServiceStatus `json:"service"`
	Image    string        `json:"image"`
	Replaced int           `json:"replaced"`
}

type Controller interface {
	Deploy(context.Context, []byte, DeploymentContext) (Deployment, error)
	List(context.Context) ([]ServiceStatus, error)
	Get(context.Context, string, string) (ServiceStatus, error)
	Action(context.Context, string, string, string) error
	Logs(context.Context, string, string, int) (string, error)
}

type DockerController struct {
	cfg                Config
	runner             CommandRunner
	mu                 sync.Mutex // serialize controller lifecycle mutations
	networkMu          sync.Mutex // protect topology observations while networks are replaced
	terminalImageMu    sync.Mutex
	nativeImageMu      sync.Mutex // serialize native image provisioning independently of sessions
	termMu             sync.Mutex
	terminals          map[string]*terminalProcess
	nativeStreams      map[string]bool
	nativeEgressMu     sync.Mutex
	nativeEgressClaims map[string]context.CancelFunc
}

func NewDockerController(cfg Config) *DockerController {
	if strings.TrimSpace(cfg.DockerBinary) == "" {
		cfg.DockerBinary = "docker"
	}
	if strings.TrimSpace(cfg.DockerHost) == "" {
		cfg.DockerHost = "unix:///var/run/docker.sock"
	}
	if ValidateDockerHost(cfg.DockerHost) != nil {
		cfg.DockerHost = "unix:///var/run/docker.sock"
	}
	if strings.TrimSpace(cfg.TempDir) == "" {
		cfg.TempDir = filepath.Join(os.TempDir(), "nelvi-service-controller")
	}
	if cfg.HealthWait <= 0 {
		cfg.HealthWait = 45 * time.Second
	}
	if strings.TrimSpace(cfg.HostID) == "" {
		cfg.HostID = "local"
	}
	if !scopeIDPattern.MatchString(cfg.HostID) {
		cfg.HostID = "local"
	}
	if strings.TrimSpace(cfg.CoreInstanceID) == "" {
		cfg.CoreInstanceID = "nelvi"
	}
	return &DockerController{cfg: cfg, runner: execRunner{binary: cfg.DockerBinary, host: cfg.DockerHost, configDir: filepath.Join(cfg.TempDir, "docker-config")}}
}

// NewDockerControllerWithRunner exists for deterministic tests; production uses NewDockerController.
func NewDockerControllerWithRunner(cfg Config, runner CommandRunner) *DockerController {
	controller := NewDockerController(cfg)
	if runner != nil {
		controller.runner = runner
	}
	return controller
}

type RuntimeReadiness struct {
	EngineVersion string `json:"engineVersion"`
	DaemonID      string `json:"-"`
	DockerRootDir string `json:"-"`
	Isolated      bool   `json:"runtimeIsolationVerified"`
}

// RuntimeReadiness verifies the selected daemon, its Engine version and (when
// configured) its immutable daemon identity. Engine 28+ is required for the
// isolated bridge gateway mode used by NService.
func (c *DockerController) RuntimeReadiness(ctx context.Context) (RuntimeReadiness, error) {
	var status RuntimeReadiness
	versionBytes, err := c.runner.Run(ctx, "", "version", "--format", "{{.Server.Version}}")
	if err != nil {
		return status, fmt.Errorf("connect to configured Docker runtime %q: %w", c.cfg.DockerHost, err)
	}
	status.EngineVersion = strings.TrimSpace(string(versionBytes))
	if !dockerEngineAtLeast(status.EngineVersion, 28, 0, 0) {
		return status, fmt.Errorf("Docker Engine 28.0.0 or newer is required for isolated service networks; configured runtime reports %q", status.EngineVersion)
	}
	infoBytes, err := c.runner.Run(ctx, "", "info", "--format", "{{.ID}}|{{.DockerRootDir}}")
	if err != nil {
		return status, fmt.Errorf("read configured Docker daemon identity: %w", err)
	}
	parts := strings.SplitN(strings.TrimSpace(string(infoBytes)), "|", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return status, errors.New("configured Docker runtime returned incomplete daemon identity")
	}
	status.DaemonID = strings.TrimSpace(parts[0])
	status.DockerRootDir = strings.TrimSpace(parts[1])
	if c.cfg.RequireExpectedDaemon {
		if strings.TrimSpace(c.cfg.ExpectedDaemonID) == "" {
			return status, errors.New("isolated Docker runtime is required but NELVI_SERVICE_CONTROLLER_DOCKER_DAEMON_ID is not configured")
		}
	}
	if expected := strings.TrimSpace(c.cfg.ExpectedDaemonID); expected != "" {
		if status.DaemonID != expected {
			return status, fmt.Errorf("Docker daemon identity mismatch: expected %q, connected to %q", expected, status.DaemonID)
		}
		status.Isolated = true
	}
	return status, nil
}

func dockerEngineAtLeast(raw string, major, minor, patch int) bool {
	value := strings.TrimSpace(raw)
	value = strings.TrimPrefix(value, "v")
	suffix := ""
	if index := strings.IndexAny(value, "+-"); index >= 0 {
		suffix = value[index:]
		value = value[:index]
	}
	parts := strings.Split(value, ".")
	if len(parts) < 3 {
		return false
	}
	var got [3]int
	for i := range got {
		parsed, err := strconv.Atoi(parts[i])
		if err != nil || parsed < 0 {
			return false
		}
		got[i] = parsed
	}
	want := [3]int{major, minor, patch}
	for i := range got {
		if got[i] > want[i] {
			return true
		}
		if got[i] < want[i] {
			return false
		}
	}
	return !strings.HasPrefix(suffix, "-")
}

func (c *DockerController) Deploy(ctx context.Context, artifact []byte, deploymentContext DeploymentContext) (Deployment, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.RuntimeReadiness(ctx); err != nil {
		return Deployment{}, fmt.Errorf("NService Docker runtime is not ready: %w", err)
	}
	doc, err := nar.Decode(artifact)
	if err != nil {
		return Deployment{}, fmt.Errorf("decode service artifact: %w", err)
	}
	if doc.Format != nar.FormatService || doc.Service == nil || doc.Service.Execution != "container" || doc.Service.Container == nil {
		return Deployment{}, errors.New("artifact must be a valid container-execution .nservice")
	}
	if doc.Service.Container.NetworkPolicy != "core-only" {
		return Deployment{}, errors.New("service network policy is not permitted")
	}
	if len(strings.TrimSpace(deploymentContext.ServiceToken)) < 32 || strings.ContainsAny(deploymentContext.ServiceToken, "\r\n\x00") {
		return Deployment{}, errors.New("a per-instance service token of at least 32 characters is required")
	}
	if err := validateDeploymentContext(doc.ID, doc.Service.Scope, deploymentContext); err != nil {
		return Deployment{}, err
	}
	imageMode := doc.Service.Runtime == "system-image"
	if !nar.SupportedContainerRuntime(doc.Service.Runtime) {
		return Deployment{}, fmt.Errorf("unsupported service runtime %q", doc.Service.Runtime)
	}
	var strategy runtimeBuildStrategy
	if !imageMode {
		if deploymentContext.SystemImage.Reference != "" || deploymentContext.SystemImage.DataPath != "" || deploymentContext.SystemImage.ArtifactSHA256 != "" {
			return Deployment{}, errors.New("ordinary container services cannot request system images or volumes")
		}
		entryPath, ok := containerEntryPath(doc.Service.Container.Files, doc.Service.Entry)
		if !ok {
			return Deployment{}, errors.New("container service entry is not mapped to an image path")
		}
		strategy, err = runtimeStrategy(doc.Service.Runtime, entryPath, doc.Service.Container.Args, doc.Service.Container.Files)
		if err != nil {
			return Deployment{}, err
		}
	}
	artifactSum := sha256.Sum256(artifact)
	artifactHash := hex.EncodeToString(artifactSum[:])
	tokenSum := sha256.Sum256([]byte(deploymentContext.ServiceToken))
	serviceTokenHash := hex.EncodeToString(tokenSum[:])
	deploymentSum := sha256.Sum256([]byte(artifactHash + ":" + serviceTokenHash))
	deploymentHash := hex.EncodeToString(deploymentSum[:])
	containerName := containerName(doc.ID, deploymentContext.InstanceID, deploymentHash)
	networkName := serviceNetworkName(doc.ID, deploymentContext.InstanceID, deploymentHash)
	image := imageName(doc.ID, doc.Version, artifactHash)
	if imageMode {
		binding := deploymentContext.SystemImage
		if binding.ArtifactSHA256 != artifactHash || !distribution.ValidSystemImageReference(binding.Reference) || !distribution.ValidSystemDataPath(binding.DataPath) {
			return Deployment{}, errors.New("system-image deployment requires a matching Core-approved distribution artifact, digest-pinned image and safe data path")
		}
		image = binding.Reference
		// A changed distribution pin is a new candidate even when the NAR
		// descriptor and service token are unchanged. Keep the old container
		// and network until the new digest passes its health checks.
		imageSum := sha256.Sum256([]byte(artifactHash + ":" + serviceTokenHash + ":" + image))
		deploymentHash = hex.EncodeToString(imageSum[:])
		containerName = containerNameForSystemImage(doc.ID, deploymentContext.InstanceID, deploymentHash)
		networkName = serviceNetworkName(doc.ID, deploymentContext.InstanceID, deploymentHash)
		if err := c.verifyPinnedImage(ctx, image); err != nil {
			return Deployment{}, err
		}
	} else {
		ctxDir, cleanup, err := c.makeBuildContext(doc, strategy)
		if err != nil {
			return Deployment{}, err
		}
		defer cleanup()
		// Normal NAR builds remain completely offline and use the existing
		// controller image builder. No Registry or Dockerfile from app inputs.
		for _, base := range strategy.baseImages {
			if _, err := c.runner.Run(ctx, "", "image", "inspect", base); err != nil {
				return Deployment{}, fmt.Errorf("approved base image %q is not present locally; service controller will not pull images: %w", base, err)
			}
		}
		buildArgs := []string{"image", "build", "--pull=false", "--network=none", "--tag", image,
			"--label", managedLabel + "=true", "--label", componentLabel + "=service",
			"--label", serviceIDLabel + "=" + doc.ID, "--label", serviceVersionLabel + "=" + doc.Version,
			"--label", artifactHashLabel + "=" + artifactHash, "--label", coreInstanceLabel + "=" + c.cfg.CoreInstanceID,
			"--file", filepath.Join(ctxDir, "Dockerfile"), ctxDir}
		if _, err := c.runner.Run(ctx, "", buildArgs...); err != nil {
			return Deployment{}, fmt.Errorf("build isolated service image: %w", err)
		}
	}
	imageCommitted := false
	defer func() {
		if !imageCommitted && !imageMode {
			c.removeImageIfUnused(context.Background(), image)
		}
	}()

	// The image build can take minutes. Allow inventory reads while building,
	// but serialize every topology-changing step with inspection/quarantine.
	// This prevents status polls from observing the temporary absence of the
	// retired candidate network (and stopping a healthy service in response).
	c.networkMu.Lock()
	defer c.networkMu.Unlock()

	// An identical deployment is reusable only when the *observed* topology
	// still matches the declared capability set: Core alone by default, or Core
	// plus the existing File Service data plane for nelvi.files.use.
	if existing, err := c.listLocked(ctx); err == nil {
		for _, item := range existing {
			if item.ID == doc.ID && item.InstanceID == deploymentContext.InstanceID && item.ArtifactSHA256 == artifactHash && item.ServiceTokenHash == serviceTokenHash && item.Health == "healthy" && item.NetworkIsolation == "verified" && (!imageMode || item.Image == image) {
				imageCommitted = true
				return Deployment{Service: item, Image: image}, nil
			}
		}
	}

	// Each service instance receives a dedicated internal network. By default
	// it contains only Core and that service. A service that explicitly declares
	// nelvi.files.use additionally receives the existing restricted File Service
	// data plane; no other peer or general-purpose network is added.
	coreID, err := c.findCoreContainer(ctx)
	if err != nil {
		return Deployment{}, err
	}
	// Candidate containers are versioned by content hash so an update can start
	// and pass its process healthcheck before the previous version is removed.
	if _, err := c.runner.Run(ctx, "", "container", "rm", "--force", containerName); err != nil {
		// A missing container is expected; only the subsequent run is authoritative.
	}
	// Reclaim an incomplete candidate. The prior Core attachment must be
	// explicitly detached before Docker will remove an internal network.
	c.removeIsolatedNetwork(ctx, networkName)
	if _, err := c.runner.Run(ctx, "", "network", "create", "--driver", "bridge", "--internal",
		"--opt", "com.docker.network.bridge.gateway_mode_ipv4=isolated",
		"--label", managedLabel+"=true", "--label", componentLabel+"=service-network",
		"--label", serviceIDLabel+"="+doc.ID, "--label", coreInstanceLabel+"="+c.cfg.CoreInstanceID, "--label", instanceIDLabel+"="+deploymentContext.InstanceID,
		"--label", networkNameLabel+"="+networkName, networkName); err != nil {
		return Deployment{}, fmt.Errorf("create isolated internal service network: %w", err)
	}
	if _, err := c.runner.Run(ctx, "", "network", "connect", "--alias", "nelvi-core", networkName, coreID); err != nil {
		c.removeIsolatedNetwork(context.Background(), networkName)
		return Deployment{}, fmt.Errorf("connect Core to isolated service network: %w", err)
	}
	fileServiceAccess := serviceDeclaresPermission(doc, "nelvi.files.use")
	fileServiceID, fileServiceIP := "", ""
	if fileServiceAccess {
		fileServiceID, err = c.findFileServiceContainer(ctx)
		if err != nil {
			c.removeIsolatedNetwork(context.Background(), networkName)
			return Deployment{}, fmt.Errorf("service declares nelvi.files.use but the existing File Service is unavailable: %w", err)
		}
		if _, err := c.runner.Run(ctx, "", "network", "connect", "--alias", "nelvi-file-service", networkName, fileServiceID); err != nil {
			c.removeIsolatedNetwork(context.Background(), networkName)
			return Deployment{}, fmt.Errorf("connect existing File Service data plane to isolated service network: %w", err)
		}
		fileServiceIP, err = c.containerIPOnNetwork(ctx, fileServiceID, networkName)
		if err != nil {
			c.removeIsolatedNetwork(context.Background(), networkName)
			return Deployment{}, fmt.Errorf("resolve File Service address on isolated service network: %w", err)
		}
	}
	// Resolve Core via a pinned /etc/hosts entry, not Docker's DNS resolver.
	// This prevents the service from asking Docker DNS to forward external
	// lookups, and fixes the former --dns 127.0.0.1 without a Core hostname.
	coreIP, err := c.verifyServiceNetwork(ctx, networkName, coreID, "", fileServiceID)
	if err != nil {
		_, _ = c.runner.Run(context.Background(), "", "network", "disconnect", networkName, coreID)
		c.removeIsolatedNetwork(context.Background(), networkName)
		return Deployment{}, fmt.Errorf("service network isolation cannot be established: %w", err)
	}
	memoryMB := doc.Service.MemoryMB
	if memoryMB == 0 {
		memoryMB = 128
	}
	cpuMillis := doc.Service.CPUMillis
	if cpuMillis == 0 {
		cpuMillis = 1000
	}
	pidsLimit := doc.Service.PIDsLimit
	if pidsLimit == 0 {
		pidsLimit = 64
	}
	restartPolicy := "no"
	switch doc.Service.Restart {
	case "always":
		restartPolicy = "always"
	case "on-failure":
		restartPolicy = "on-failure"
	}
	envDir, envCleanup, err := c.makeServiceEnvFile(deploymentContext.ServiceToken, doc.Service.Container.APIPort, fileServiceAccess)
	if err != nil {
		c.removeIsolatedNetwork(context.Background(), networkName)
		return Deployment{}, err
	}
	defer envCleanup()
	volumeName := ""
	if imageMode && deploymentContext.SystemImage.DataPath != "" {
		volumeName = systemImageVolumeName(c.cfg.CoreInstanceID, deploymentContext.InstanceID, artifactHash, image)
		if err := c.ensureManagedSystemVolume(ctx, volumeName, doc.ID, deploymentContext.InstanceID, artifactHash); err != nil {
			c.removeIsolatedNetwork(context.Background(), networkName)
			return Deployment{}, fmt.Errorf("prepare isolated system-image data volume: %w", err)
		}
	}
	createArgs := []string{"container", "create", "--name", containerName,
		"--network", networkName, "--dns", "127.0.0.1", "--add-host", "nelvi-core:" + coreIP, "--restart", restartPolicy, "--read-only",
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges:true",
		"--pids-limit", strconv.FormatUint(pidsLimit, 10), "--memory", strconv.FormatUint(memoryMB, 10) + "m", "--cpus", cpuLimitString(cpuMillis),
		"--log-driver", "local", "--log-opt", "max-size=10m", "--log-opt", "max-file=3",
		"--user", "65532:65532", "--tmpfs", "/tmp:rw,noexec,nosuid,size=16m,mode=1777",
		"--env-file", filepath.Join(envDir, "service.env"),
		"--label", networkNameLabel + "=" + networkName, "--label", coreIPLabel + "=" + coreIP, "--label", serviceTokenHashLabel + "=" + serviceTokenHash, "--label", managedLabel + "=true", "--label", componentLabel + "=service",
		"--label", serviceIDLabel + "=" + doc.ID, "--label", serviceVersionLabel + "=" + doc.Version,
		"--label", artifactHashLabel + "=" + artifactHash, "--label", coreInstanceLabel + "=" + c.cfg.CoreInstanceID, "--label", restartPolicyLabel + "=" + restartPolicy, "--label", instanceIDLabel + "=" + deploymentContext.InstanceID,
		"--label", scopeLabel + "=" + doc.Service.Scope}
	if imageMode {
		createArgs = append(createArgs, "--label", systemImageLabel+"="+image)
		if volumeName != "" {
			createArgs = append(createArgs, "--mount", "type=volume,source="+volumeName+",target="+deploymentContext.SystemImage.DataPath)
		}
	}
	if fileServiceAccess {
		createArgs = append(createArgs, "--add-host", "nelvi-file-service:"+fileServiceIP,
			"--label", fileServiceAccessLabel+"=true", "--label", fileServiceIPLabel+"="+fileServiceIP)
	} else {
		createArgs = append(createArgs, "--label", fileServiceAccessLabel+"=false")
	}
	if deploymentContext.OrganizationID != "" {
		createArgs = append(createArgs, "--label", organizationIDLabel+"="+deploymentContext.OrganizationID)
	}
	if deploymentContext.UserID != "" {
		createArgs = append(createArgs, "--label", userIDLabel+"="+deploymentContext.UserID)
	}
	createArgs = append(createArgs, image)
	containerIDBytes, err := c.runner.Run(ctx, "", createArgs...)
	if err != nil {
		c.removeIsolatedNetwork(context.Background(), networkName)
		return Deployment{}, fmt.Errorf("create isolated service container: %w", err)
	}
	containerID, err := parseCreatedContainerID(containerIDBytes)
	if err != nil {
		// Docker may have created the named container even if its output was
		// malformed. Remove by our trusted name, never by untrusted output.
		_, _ = c.runner.Run(context.Background(), "", "container", "rm", "--force", containerName)
		c.removeIsolatedNetwork(context.Background(), networkName)
		return Deployment{}, err
	}
	// `container create` records the isolated network attachment but does not
	// activate the container endpoint. Docker may omit that endpoint from
	// `network inspect` until the first start (even though container inspect
	// already lists the network). Validate the declared single attachment,
	// Core and optional File Service now; verify the strict active topology
	// again after the container has started and become healthy.
	if _, verifyErr := c.verifyStoppedServiceNetwork(ctx, networkName, coreID, containerID, fileServiceID); verifyErr != nil {
		_, _ = c.runner.Run(context.Background(), "", "container", "rm", "--force", containerID)
		c.removeIsolatedNetwork(context.Background(), networkName)
		return Deployment{}, fmt.Errorf("service container pre-start network isolation failed: %w", verifyErr)
	}
	replaced := 0
	if doc.Service.Start == "automatic" || deploymentContext.StartNow {
		if _, err := c.runner.Run(ctx, "", "container", "start", containerID); err != nil {
			_, _ = c.runner.Run(context.Background(), "", "container", "rm", "--force", containerID)
			c.removeIsolatedNetwork(context.Background(), networkName)
			return Deployment{}, fmt.Errorf("start isolated service container; previous version retained: %w", err)
		}
		if err := c.waitHealthy(ctx, containerID, doc.Service.Container.Healthcheck); err != nil {
			_, _ = c.runner.Run(context.Background(), "", "container", "rm", "--force", containerID)
			c.removeIsolatedNetwork(context.Background(), networkName)
			return Deployment{}, fmt.Errorf("service did not become healthy; previous version retained: %w", err)
		}
		items, err := c.listLocked(ctx)
		if err != nil {
			_, _ = c.runner.Run(context.Background(), "", "container", "rm", "--force", containerID)
			c.removeIsolatedNetwork(context.Background(), networkName)
			return Deployment{}, fmt.Errorf("service started but previous deployments could not be listed; candidate removed and previous deployment retained: %w", err)
		}
		candidateVerified := false
		for _, candidate := range items {
			if candidate.ID == doc.ID && candidate.InstanceID == deploymentContext.InstanceID && candidate.ContainerID == containerID {
				candidateVerified = candidate.Health == "healthy" && candidate.NetworkIsolation == "verified"
				break
			}
		}
		if !candidateVerified {
			_, _ = c.runner.Run(context.Background(), "", "container", "rm", "--force", containerID)
			c.removeIsolatedNetwork(context.Background(), networkName)
			return Deployment{}, errors.New("candidate service did not pass post-start health and network isolation verification; previous deployment retained")
		}
		oldImages := make(map[string]bool)
		for _, item := range items {
			if item.ID != doc.ID || item.InstanceID != deploymentContext.InstanceID || item.ContainerID == containerID || item.ContainerName == containerName {
				continue
			}
			if _, removeErr := c.runner.Run(ctx, "", "container", "rm", "--force", item.ContainerID); removeErr == nil {
				if oldImage := strings.TrimSpace(item.Image); oldImage != "" && oldImage != image {
					oldImages[oldImage] = true
				}
				if item.NetworkName != "" && item.NetworkName != networkName {
					c.removeIsolatedNetwork(ctx, item.NetworkName)
				}
				replaced++
			}
		}
		for oldImage := range oldImages {
			c.removeImageIfUnused(ctx, oldImage)
		}
	}
	status, err := c.getLocked(ctx, doc.ID, deploymentContext.InstanceID)
	if err != nil {
		state := "Created"
		if doc.Service.Start == "automatic" || deploymentContext.StartNow {
			state = "Up (healthy)"
		}
		status = ServiceStatus{ID: doc.ID, Version: doc.Version, InstanceID: deploymentContext.InstanceID, Scope: doc.Service.Scope, OrganizationID: deploymentContext.OrganizationID, UserID: deploymentContext.UserID, ContainerID: containerID, ContainerName: containerName, Image: image, Status: state, ArtifactSHA256: artifactHash, NetworkName: networkName, ServiceTokenHash: serviceTokenHash, CoreIP: coreIP, FileServiceAccess: fileServiceAccess, FileServiceIP: fileServiceIP, NetworkIsolation: "verified", HostID: c.cfg.HostID, Health: healthFromDockerStatus(state)}
	}
	imageCommitted = true
	return Deployment{Service: status, Image: image, Replaced: replaced}, nil
}

func containerNameForSystemImage(serviceID, instanceID, hash string) string {
	return containerName(serviceID, instanceID, hash)
}

func (c *DockerController) verifyPinnedImage(ctx context.Context, ref string) error {
	output, err := c.runner.Run(ctx, "", "image", "inspect", "--format", "{{json .RepoDigests}}", ref)
	if err != nil {
		return fmt.Errorf("distribution image %q must be explicitly preloaded by the operator (controller never pulls): %w", ref, err)
	}
	var digests []string
	if json.Unmarshal(bytes.TrimSpace(output), &digests) != nil {
		return errors.New("Docker did not return a valid image digest list")
	}
	found := false
	for _, value := range digests {
		if value == ref {
			found = true
			break
		}
	}
	if !found {
		return errors.New("local system image does not match its distribution-approved repository digest")
	}
	osValue, err := c.runner.Run(ctx, "", "image", "inspect", "--format", "{{.Os}}", ref)
	if err != nil || strings.TrimSpace(string(osValue)) != "linux" {
		return errors.New("system images must run on Linux Docker Engine")
	}
	hc, err := c.runner.Run(ctx, "", "image", "inspect", "--format", "{{json .Config.Healthcheck.Test}}", ref)
	var commands []string
	if err != nil || json.Unmarshal(bytes.TrimSpace(hc), &commands) != nil || len(commands) < 2 || commands[0] == "NONE" || commands[0] == "" {
		return errors.New("prebuilt system images require a defined Docker HEALTHCHECK")
	}
	return nil
}

// Each revision has its own data volume. A failed update never mutates an
// older revision's persistent data. Automated schema/data migration between
// revisions is deliberately NOT attempted; it requires application knowledge.
func systemImageVolumeName(core, instance, artifact, imageRef string) string {
	sum := sha256.Sum256([]byte(core + "|" + instance + "|" + artifact + "|" + imageRef))
	return "nelvi-system-data-" + hex.EncodeToString(sum[:16])
}

func (c *DockerController) ensureManagedSystemVolume(ctx context.Context, name, serviceID, instanceID, artifactSHA string) error {
	labels := []string{
		managedLabel + "=true", componentLabel + "=service-volume",
		coreInstanceLabel + "=" + c.cfg.CoreInstanceID,
		serviceIDLabel + "=" + serviceID, instanceIDLabel + "=" + instanceID,
		artifactHashLabel + "=" + artifactSHA, systemVolumeLabel + "=true",
	}
	return c.ensureManagedVolumeLabels(ctx, name, labels)
}

func (c *DockerController) ensureManagedVolumeLabels(ctx context.Context, name string, labels []string) error {
	args := []string{"volume", "create", "--name", name}
	for _, label := range labels {
		args = append(args, "--label", label)
	}
	if _, err := c.runner.Run(ctx, "", args...); err != nil {
		return err
	}
	output, err := c.runner.Run(ctx, "", "volume", "inspect", "--format", "{{json .Labels}}", name)
	if err != nil {
		return err
	}
	var actual map[string]string
	if err := json.Unmarshal(bytes.TrimSpace(output), &actual); err != nil {
		return fmt.Errorf("volume labels are not inspectable: %w", err)
	}
	for _, label := range labels {
		parts := strings.SplitN(label, "=", 2)
		if actual[parts[0]] != parts[1] {
			return fmt.Errorf("preexisting system volume %s has mismatched ownership label %s", name, parts[0])
		}
	}
	return nil
}

// cpuLimitString converts a millicore quota to Docker's decimal --cpus value.
// The NAR contract bounds the input before it reaches this function.
func cpuLimitString(cpuMillis uint64) string {
	whole := cpuMillis / 1000
	frac := cpuMillis % 1000
	if frac == 0 {
		return strconv.FormatUint(whole, 10)
	}
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%d.%03d", whole, frac), "0"), ".")
}

// removeImageIfUnused deliberately uses a non-forced image removal. Docker
// refuses to remove an image referenced by any container, protecting images
// shared by other service instances and organizations.
func (c *DockerController) removeImageIfUnused(ctx context.Context, image string) {
	image = strings.TrimSpace(image)
	if image == "" || strings.Contains(image, "@sha256:") {
		// Distribution-pinned external images are shared operator-managed
		// assets and must never be removed by normal NService cleanup.
		return
	}
	_, _ = c.runner.Run(ctx, "", "image", "rm", image)
}

func (c *DockerController) findCoreContainer(ctx context.Context) (string, error) {
	instanceID := strings.TrimSpace(c.cfg.CoreInstanceID)
	if !scopeIDPattern.MatchString(instanceID) {
		return "", errors.New("invalid Core instance label configuration")
	}
	out, err := c.runner.Run(ctx, "", "container", "ls", "--no-trunc", "--filter", "status=running", "--filter", "label=org.nelvi.component=core", "--filter", "label=org.nelvi.instance="+instanceID, "--format", "{{.ID}}")
	if err != nil {
		return "", fmt.Errorf("find Core container for service network: %w", err)
	}
	ids := strings.Fields(string(out))
	if len(ids) != 1 || strings.TrimSpace(ids[0]) == "" {
		return "", fmt.Errorf("expected exactly one RUNNING Core container labeled for instance %q; found %d (check stale or duplicate Compose stacks)", instanceID, len(ids))
	}
	return ids[0], nil
}

func (c *DockerController) findFileServiceContainer(ctx context.Context) (string, error) {
	instanceID := strings.TrimSpace(c.cfg.CoreInstanceID)
	if !scopeIDPattern.MatchString(instanceID) {
		return "", errors.New("invalid Core instance label configuration")
	}
	out, err := c.runner.Run(ctx, "", "container", "ls", "--no-trunc", "--filter", "status=running",
		"--filter", "label="+managedLabel+"=true",
		"--filter", "label="+componentLabel+"=file-service",
		"--filter", "label="+coreInstanceLabel+"="+instanceID,
		"--format", "{{.ID}}")
	if err != nil {
		return "", fmt.Errorf("find File Service container for instance %q: %w", instanceID, err)
	}
	ids := strings.Fields(string(out))
	if len(ids) != 1 || strings.TrimSpace(ids[0]) == "" {
		return "", fmt.Errorf("expected exactly one RUNNING File Service container labeled for instance %q; found %d (check stale or duplicate Compose stacks)", instanceID, len(ids))
	}
	return ids[0], nil
}

// List serializes network inspection/quarantine with topology transitions in
// Deploy and Action. Reads remain available during a potentially long image
// build; only the actual network transition is protected.
func (c *DockerController) List(ctx context.Context) ([]ServiceStatus, error) {
	c.networkMu.Lock()
	defer c.networkMu.Unlock()
	return c.listLocked(ctx)
}

// listLocked is called only with c.networkMu held. It may quarantine unsafe workloads;
// it must never run concurrently with service network replacement.
func (c *DockerController) listLocked(ctx context.Context) ([]ServiceStatus, error) {
	format := "{{.ID}}\\t{{.Names}}\\t{{.Image}}\\t{{.Status}}\\t{{.Label \"org.nelvi.service-id\"}}\\t{{.Label \"org.nelvi.service-version\"}}\\t{{.Label \"org.nelvi.service-artifact-sha256\"}}\\t{{.Label \"org.nelvi.service-instance-id\"}}\\t{{.Label \"org.nelvi.service-scope\"}}\\t{{.Label \"org.nelvi.organization-id\"}}\\t{{.Label \"org.nelvi.user-id\"}}\\t{{.Label \"org.nelvi.service-network\"}}\\t{{.Label \"org.nelvi.service-token-sha256\"}}\t{{.Label \"org.nelvi.core-ip\"}}\\t{{.Label \"org.nelvi.service-file-access\"}}\\t{{.Label \"org.nelvi.file-service-ip\"}}\\t{{.Label \"org.nelvi.service-restart-policy\"}}"
	out, err := c.runner.Run(ctx, "", "container", "ls", "--all", "--no-trunc", "--filter", "label="+managedLabel+"=true", "--filter", "label="+componentLabel+"=service", "--filter", "label="+coreInstanceLabel+"="+c.cfg.CoreInstanceID, "--format", format)
	if err != nil {
		return nil, err
	}
	items := []ServiceStatus{}
	output := strings.TrimRight(string(out), "\r\n")
	if strings.TrimSpace(output) == "" {
		return items, nil
	}
	for _, line := range strings.Split(output, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 17 {
			return nil, errors.New("docker returned an unexpected service container row")
		}
		items = append(items, ServiceStatus{ContainerID: fields[0], ContainerName: fields[1], Image: fields[2], Status: fields[3], ID: fields[4], Version: fields[5], ArtifactSHA256: fields[6], InstanceID: fields[7], Scope: fields[8], OrganizationID: fields[9], UserID: fields[10], NetworkName: fields[11], ServiceTokenHash: fields[12], CoreIP: fields[13], FileServiceAccess: strings.EqualFold(fields[14], "true"), FileServiceIP: fields[15], RestartPolicy: fields[16], HostID: c.cfg.HostID, Health: healthFromDockerStatus(fields[3])})
	}
	// Never report an unverified/unsafe network as running: the Core uses the
	// status string to determine whether to route app and service requests.
	// A failed inspection is a deny, not a permissive fallback.
	var coreID string
	var coreErr error
	fileServiceID := ""
	fileServiceLookupDone := false
	var fileServiceErr error
	for i := range items {
		item := &items[i]
		if coreID == "" && coreErr == nil {
			coreID, coreErr = c.findCoreContainer(ctx)
		}
		if coreErr != nil {
			item.IsolationError = coreErr.Error()
			c.quarantineUnsafeContainer(ctx, item)
			item.Status, item.Health, item.NetworkIsolation = "Blocked (Core unavailable)", "isolation-failed", "failed"
			continue
		}
		if item.FileServiceAccess && !fileServiceLookupDone {
			fileServiceID, fileServiceErr = c.findFileServiceContainer(ctx)
			fileServiceLookupDone = true
		}
		if item.FileServiceAccess && fileServiceErr != nil {
			item.IsolationError = fileServiceErr.Error()
			c.quarantineUnsafeContainer(ctx, item)
			item.Status, item.Health, item.NetworkIsolation = "Blocked (File Service unavailable)", "isolation-failed", "failed"
			continue
		}
		if !item.FileServiceAccess && item.FileServiceIP != "" {
			item.IsolationError = "unexpected File Service address on service without file capability"
			c.quarantineUnsafeContainer(ctx, item)
			item.Status, item.Health, item.NetworkIsolation = "Blocked (unexpected File Service binding)", "isolation-failed", "failed"
			continue
		}
		// Docker omits inactive container endpoints from some network inspect
		// results. Verify their declared attachment without claiming the process
		// is running. Active containers still require exact observed topology.
		inactive := !containerMayBeActive(item.Status)
		var ip string
		var verifyErr error
		if inactive {
			ip, verifyErr = c.verifyStoppedServiceNetwork(ctx, item.NetworkName, coreID, item.ContainerID, fileServiceIDFor(item, fileServiceID))
		} else {
			ip, verifyErr = c.verifyServiceNetwork(ctx, item.NetworkName, coreID, item.ContainerID, fileServiceIDFor(item, fileServiceID))
		}
		if verifyErr != nil || item.CoreIP == "" || item.CoreIP != ip {
			if verifyErr != nil {
				item.IsolationError = verifyErr.Error()
			} else {
				item.IsolationError = "pinned Core IPv4 address does not match observed isolated-network address"
			}
			c.quarantineUnsafeContainer(ctx, item)
			item.Status, item.Health, item.NetworkIsolation = "Blocked (network isolation unverified)", "isolation-failed", "failed"
			continue
		}
		if item.FileServiceAccess {
			observedFileServiceIP, fileIPErr := c.containerIPOnNetwork(ctx, fileServiceID, item.NetworkName)
			if fileIPErr != nil || item.FileServiceIP == "" || item.FileServiceIP != observedFileServiceIP {
				if fileIPErr != nil {
					item.IsolationError = fileIPErr.Error()
				} else {
					item.IsolationError = "pinned File Service IPv4 address does not match observed isolated-network address"
				}
				c.quarantineUnsafeContainer(ctx, item)
				item.Status, item.Health, item.NetworkIsolation = "Blocked (File Service network unverified)", "isolation-failed", "failed"
				continue
			}
		}
		item.NetworkIsolation = "verified"
	}
	return items, nil
}

// Quarantine a managed container if its network isolation has been weakened
// since deployment. Listing may stop an unsafe workload; this is deliberate
// because an unverified running service must never remain exposed until a
// separate app invocation happens. A failed stop is still reported as blocked.
func (c *DockerController) quarantineUnsafeContainer(ctx context.Context, item *ServiceStatus) {
	// Disable Docker's restart loop before stopping. If stopping fails, forcibly
	// remove the unsafe container rather than leaving it able to restart.
	if !containerMayBeActive(item.Status) {
		return
	}
	if _, err := c.runner.Run(ctx, "", "container", "update", "--restart=no", item.ContainerID); err != nil {
		_, _ = c.runner.Run(ctx, "", "container", "rm", "--force", item.ContainerID)
		return
	}
	if _, err := c.runner.Run(ctx, "", "container", "stop", "--time", "1", item.ContainerID); err != nil {
		_, _ = c.runner.Run(ctx, "", "container", "rm", "--force", item.ContainerID)
	}
}

// Docker's Restarting state is not prefixed with "Up". It can run again
// without administrator action, and therefore must be treated as active.
func containerMayBeActive(status string) bool {
	s := strings.ToLower(strings.TrimSpace(status))
	return s != "" && !strings.HasPrefix(s, "created") && !strings.HasPrefix(s, "exited") && !strings.HasPrefix(s, "stopped") && !strings.HasPrefix(s, "dead")
}

func (c *DockerController) Get(ctx context.Context, serviceID, instanceID string) (ServiceStatus, error) {
	c.networkMu.Lock()
	defer c.networkMu.Unlock()
	return c.getLocked(ctx, serviceID, instanceID)
}

func (c *DockerController) getLocked(ctx context.Context, serviceID, instanceID string) (ServiceStatus, error) {
	if !nar.ValidIdentifier(serviceID) {
		return ServiceStatus{}, errors.New("invalid service id")
	}
	if instanceID != "" && !contextIDPattern.MatchString(instanceID) {
		return ServiceStatus{}, errors.New("invalid service instance id")
	}
	items, err := c.listLocked(ctx)
	if err != nil {
		return ServiceStatus{}, err
	}
	var found *ServiceStatus
	for i := range items {
		if items[i].ID != serviceID || (instanceID != "" && items[i].InstanceID != instanceID) {
			continue
		}
		if found != nil && instanceID == "" {
			return ServiceStatus{}, errors.New("instanceId is required when a service has multiple instances")
		}
		copy := items[i]
		found = &copy
	}
	if found == nil {
		return ServiceStatus{}, fmt.Errorf("service instance %q not found", serviceID)
	}
	return *found, nil
}

func (c *DockerController) Action(ctx context.Context, serviceID, instanceID, action string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.networkMu.Lock()
	defer c.networkMu.Unlock()
	// Removal is a Core-only lifecycle operation. An exact instance ID is
	// mandatory: never remove a different organization's service by service ID.
	if action == "remove" && (instanceID == "" || !contextIDPattern.MatchString(instanceID)) {
		return errors.New("removing a service requires an exact valid instanceId")
	}
	if action == "remove" {
		return c.removeServiceInstanceLocked(ctx, serviceID, instanceID)
	}
	item, err := c.getLocked(ctx, serviceID, instanceID)
	if err != nil {
		return err
	}
	var args []string
	running := containerMayBeActive(item.Status)
	if action != "stop" && item.NetworkIsolation != "verified" {
		if item.IsolationError != "" {
			return fmt.Errorf("service network isolation is not verified; refusing to start: %s", item.IsolationError)
		}
		return errors.New("service network isolation is not verified; refusing to start")
	}
	switch action {
	case "start":
		if running && item.Health == "healthy" && item.NetworkIsolation == "verified" {
			return nil
		}
		policy, err := validatedRestartPolicy(item.RestartPolicy)
		if err != nil {
			return err
		}
		if _, err := c.runner.Run(ctx, "", "container", "update", "--restart="+policy, item.ContainerID); err != nil {
			return fmt.Errorf("restore service restart policy: %w", err)
		}
		if running {
			args = []string{"container", "restart", "--time", "10", item.ContainerID}
		} else {
			args = []string{"container", "start", item.ContainerID}
		}
	case "stop":
		// Disarm restart policy *before* stopping, including Restarting loops.
		// A stopped container remains in inventory for a later explicit start.
		if _, err := c.runner.Run(ctx, "", "container", "update", "--restart=no", item.ContainerID); err != nil {
			return fmt.Errorf("disable service restart policy: %w", err)
		}
		if !containerMayBeActive(item.Status) {
			return nil
		}
		args = []string{"container", "stop", "--time", "10", item.ContainerID}
	case "restart":
		policy, err := validatedRestartPolicy(item.RestartPolicy)
		if err != nil {
			return err
		}
		if _, err := c.runner.Run(ctx, "", "container", "update", "--restart="+policy, item.ContainerID); err != nil {
			return fmt.Errorf("restore service restart policy: %w", err)
		}
		args = []string{"container", "restart", "--time", "10", item.ContainerID}
	default:
		return errors.New("unsupported service action")
	}
	if _, err := c.runner.Run(ctx, "", args...); err != nil {
		return err
	}
	if action == "start" || action == "restart" {
		if err := c.waitHealthy(ctx, item.ContainerID, nil); err != nil {
			_, _ = c.runner.Run(context.Background(), "", "container", "stop", "--time", "1", item.ContainerID)
			return fmt.Errorf("service failed process healthcheck: %w", err)
		}
		items, err := c.listLocked(ctx)
		if err != nil {
			return err
		}
		candidateVerified := false
		for _, candidate := range items {
			if candidate.ID == serviceID && candidate.InstanceID == item.InstanceID && candidate.ContainerID == item.ContainerID {
				candidateVerified = candidate.Health == "healthy" && candidate.NetworkIsolation == "verified"
				break
			}
		}
		if !candidateVerified {
			return errors.New("service restarted but readiness or network isolation could not be verified")
		}
		oldImages := make(map[string]bool)
		for _, other := range items {
			if other.ID == serviceID && other.InstanceID == item.InstanceID && other.ContainerID != item.ContainerID {
				if _, removeErr := c.runner.Run(ctx, "", "container", "rm", "--force", other.ContainerID); removeErr == nil {
					if other.Image != "" && other.Image != item.Image {
						oldImages[other.Image] = true
					}
					if other.NetworkName != "" {
						c.removeIsolatedNetwork(ctx, other.NetworkName)
					}
				}
			}
		}
		for oldImage := range oldImages {
			c.removeImageIfUnused(ctx, oldImage)
		}
	}
	return nil
}

// removeServiceInstanceLocked removes *all* versions of one explicitly
// identified service instance, including failed roll-forward candidates.
// Both caller and network inventory are scoped to the selected Core instance;
// no force image removal is allowed because images can be shared.
func (c *DockerController) removeServiceInstanceLocked(ctx context.Context, serviceID, instanceID string) error {
	if !nar.ValidIdentifier(serviceID) || !contextIDPattern.MatchString(instanceID) {
		return errors.New("invalid service removal identity")
	}
	items, err := c.listLocked(ctx)
	if err != nil {
		return fmt.Errorf("read managed service inventory before removal: %w", err)
	}
	networks := map[string]bool{}
	images := map[string]bool{}
	for _, item := range items {
		if item.ID != serviceID || item.InstanceID != instanceID {
			continue
		}
		if _, err := c.runner.Run(ctx, "", "container", "rm", "--force", item.ContainerID); err != nil {
			return fmt.Errorf("remove service container %s: %w", item.ContainerID, err)
		}
		if item.NetworkName != "" {
			networks[item.NetworkName] = true
		}
		if item.Image != "" {
			images[item.Image] = true
		}
	}
	// A previous interrupted cleanup can leave a network with Core attached
	// after the service container was already removed. Discover only networks
	// carrying all three trusted owner labels, never networks by name prefix.
	out, err := c.runner.Run(ctx, "", "network", "ls",
		"--filter", "label="+managedLabel+"=true",
		"--filter", "label="+componentLabel+"=service-network",
		"--filter", "label="+coreInstanceLabel+"="+c.cfg.CoreInstanceID,
		"--filter", "label="+serviceIDLabel+"="+serviceID,
		"--filter", "label="+instanceIDLabel+"="+instanceID,
		"--format", "{{.Name}}")
	if err != nil {
		return fmt.Errorf("discover retired service networks: %w", err)
	}
	for _, name := range strings.Fields(string(out)) {
		networks[name] = true
	}
	for name := range networks {
		if err := c.removeIsolatedNetwork(ctx, name); err != nil {
			return fmt.Errorf("remove service network %q: %w", name, err)
		}
	}
	for image := range images {
		c.removeImageIfUnused(ctx, image)
	}
	return nil
}

// The manifest's original Docker restart policy is pinned in a managed label.
// Do not silently escalate restart=never/on-failure to restart=always after
// a user-requested stop/restart. Unknown or missing labels fail closed.
func validatedRestartPolicy(policy string) (string, error) {
	switch policy {
	case "no", "on-failure", "always":
		return policy, nil
	default:
		return "", fmt.Errorf("invalid or missing managed service restart policy %q", policy)
	}
}

func (c *DockerController) Logs(ctx context.Context, serviceID, instanceID string, tail int) (string, error) {
	item, err := c.Get(ctx, serviceID, instanceID)
	if err != nil {
		return "", err
	}
	if tail < 1 {
		tail = 100
	}
	if tail > maxLogTail {
		tail = maxLogTail
	}
	out, err := c.runner.Run(ctx, "", "container", "logs", "--tail", strconv.Itoa(tail), item.ContainerID)
	return string(out), err
}

func (c *DockerController) waitHealthy(ctx context.Context, containerID string, health *nar.ServiceHealthcheck) error {
	wait := c.cfg.HealthWait
	if health != nil {
		desired := time.Duration(health.IntervalMs*health.Retries+health.TimeoutMs) * time.Millisecond
		if desired > wait {
			wait = desired
		}
	}
	if health != nil && health.Kind == "image" {
		if wait < 180*time.Second {
			wait = 180 * time.Second
		}
		if wait > 300*time.Second {
			wait = 300 * time.Second
		}
	} else if wait > 90*time.Second {
		wait = 90 * time.Second
	}
	deadline := time.Now().Add(wait)
	for {
		out, err := c.runner.Run(ctx, "", "container", "inspect", "--format", "{{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}", containerID)
		if err == nil {
			switch strings.TrimSpace(string(out)) {
			case "healthy":
				return nil
			case "unhealthy":
				logs, _ := c.runner.Run(ctx, "", "container", "logs", "--tail", "80", containerID)
				return fmt.Errorf("container healthcheck is unhealthy: %s", strings.TrimSpace(string(logs)))
			}
		}
		if time.Now().After(deadline) {
			if health != nil && health.Kind == "image" {
				return errors.New("timed out waiting for the prebuilt image Docker HEALTHCHECK")
			}
			return errors.New("timed out waiting for process healthcheck")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (c *DockerController) makeServiceEnvFile(token string, apiPort uint64, fileServiceAccess bool) (string, func(), error) {
	if err := os.MkdirAll(c.cfg.TempDir, 0o700); err != nil {
		return "", func() {}, err
	}
	dir, err := os.MkdirTemp(c.cfg.TempDir, "nservice-env-")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	contents := "NELVI_CORE_URL=http://nelvi-core:8080/_nelvi/internal/services/host-call\nNELVI_SERVICE_TOKEN=" + token + "\n"
	if fileServiceAccess {
		contents += "NELVI_FILE_SERVICE_URL=http://nelvi-file-service:8081\n"
	}
	if apiPort != 0 {
		contents += "NELVI_SERVICE_API_PORT=" + strconv.FormatUint(apiPort, 10) + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "service.env"), []byte(contents), 0o600); err != nil {
		cleanup()
		return "", func() {}, err
	}
	return dir, cleanup, nil
}

func serviceDeclaresPermission(doc *nar.Document, permission string) bool {
	if doc == nil {
		return false
	}
	for _, declared := range doc.Permissions {
		if strings.TrimSpace(declared) == permission {
			return true
		}
	}
	return false
}

func fileServiceIDFor(item *ServiceStatus, fileServiceID string) string {
	if item != nil && item.FileServiceAccess {
		return fileServiceID
	}
	return ""
}

func (c *DockerController) makeBuildContext(doc *nar.Document, strategy runtimeBuildStrategy) (string, func(), error) {
	if err := os.MkdirAll(c.cfg.TempDir, 0o700); err != nil {
		return "", func() {}, err
	}
	dir, err := os.MkdirTemp(c.cfg.TempDir, "nservice-build-")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	resources := make(map[string]nar.Resource, len(doc.Resources))
	for _, resource := range doc.Resources {
		resources[resource.ID] = resource
	}
	for _, file := range doc.Service.Container.Files {
		resource, ok := resources[file.Resource]
		if !ok {
			cleanup()
			return "", func() {}, fmt.Errorf("service file resource %q is missing", file.Resource)
		}
		path := filepath.Join(dir, filepath.FromSlash(file.Path))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			cleanup()
			return "", func() {}, err
		}
		mode := os.FileMode(0o444)
		if file.Executable {
			mode = 0o555
		}
		if err := os.WriteFile(path, resource.Content, mode); err != nil {
			cleanup()
			return "", func() {}, err
		}
	}
	health := doc.Service.Container.Healthcheck
	dockerfile := strategy.dockerfile + fmt.Sprintf("\nHEALTHCHECK --interval=%s --timeout=%s --retries=%d CMD kill -0 1\n", time.Duration(health.IntervalMs)*time.Millisecond, time.Duration(health.TimeoutMs)*time.Millisecond, health.Retries)
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(dockerfile), 0o600); err != nil {
		cleanup()
		return "", func() {}, err
	}
	return dir, cleanup, nil
}

type runtimeBuildStrategy struct {
	baseImages []string
	dockerfile string
}

func validateDeploymentContext(serviceID, scope string, ctx DeploymentContext) error {
	if !contextIDPattern.MatchString(strings.TrimSpace(ctx.InstanceID)) {
		return errors.New("a valid service instance id is required")
	}
	if ctx.OrganizationID != "" && !scopeIDPattern.MatchString(ctx.OrganizationID) {
		return errors.New("invalid organization id in service context")
	}
	if ctx.UserID != "" && !scopeIDPattern.MatchString(ctx.UserID) {
		return errors.New("invalid user id in service context")
	}
	expectedID := "service:" + serviceID
	switch scope {
	case "installation":
		if ctx.OrganizationID != "" || ctx.UserID != "" {
			return errors.New("installation-scoped service must not receive organization or user context")
		}
	case "organization":
		if ctx.OrganizationID == "" || ctx.UserID != "" {
			return errors.New("organization-scoped service requires organization context and no user context")
		}
		expectedID += ":org:" + ctx.OrganizationID
	case "user":
		if ctx.OrganizationID == "" || ctx.UserID == "" {
			return errors.New("user-scoped service requires both organization and user context")
		}
		expectedID += ":org:" + ctx.OrganizationID + ":user:" + ctx.UserID
	default:
		return errors.New("unsupported service scope")
	}
	if ctx.InstanceID != expectedID {
		return errors.New("service instance id does not match the declared service scope")
	}
	return nil
}

func runtimeStrategy(runtime, entry string, args []string, files []nar.ServiceContainerFile) (runtimeBuildStrategy, error) {
	entryPath := "/app/" + filepath.ToSlash(entry)
	entryIncluded := false
	entryExecutable := false
	for _, file := range files {
		if file.Path == entry {
			entryIncluded = true
			entryExecutable = file.Executable
		}
	}
	if !entryIncluded {
		return runtimeBuildStrategy{}, errors.New("container entry must be embedded in the image")
	}
	cmdJSON := argsDirective(args)
	switch strings.ToLower(runtime) {
	case "go":
		if filepath.Ext(entry) != ".go" {
			return runtimeBuildStrategy{}, errors.New("Go service entry must be a .go source file")
		}
		if !hasContainerFile(files, "go.mod") {
			return runtimeBuildStrategy{}, errors.New("Go service must embed go.mod at the container root")
		}
		buildDir := filepath.ToSlash(filepath.Dir(entry))
		if buildDir == "." {
			buildDir = "."
		} else {
			buildDir = "./" + buildDir
		}
		return runtimeBuildStrategy{baseImages: []string{"golang:1.27.4-alpine", "alpine:3.21"}, dockerfile: "FROM golang:1.27.4-alpine AS build\nWORKDIR /src\nCOPY . /src\nENV GOPROXY=off GOSUMDB=off CGO_ENABLED=0 GOOS=linux\nRUN mkdir -p /out && if [ -d vendor ]; then GOFLAGS=-mod=vendor go build -trimpath -ldflags='-s -w' -o /out/service " + buildDir + "; else go build -mod=mod -trimpath -ldflags='-s -w' -o /out/service " + buildDir + "; fi\nFROM alpine:3.21\nRUN addgroup -g 65532 -S nelvi && adduser -u 65532 -S -D -G nelvi nelvi\nCOPY --from=build --chown=65532:65532 /out/service /app/service\nUSER 65532:65532\nWORKDIR /app\nENTRYPOINT [\"/app/service\"]\n" + cmdJSON}, nil
	case "node":
		return runtimeBuildStrategy{baseImages: []string{"node:22-alpine"}, dockerfile: "FROM node:22-alpine\nWORKDIR /app\nCOPY --chown=65532:65532 . /app\nUSER 65532:65532\nENTRYPOINT [\"node\", " + mustJSON(entryPath) + "]\n" + cmdJSON}, nil
	case "python":
		return runtimeBuildStrategy{baseImages: []string{"python:3.13-alpine"}, dockerfile: "FROM python:3.13-alpine\nWORKDIR /app\nCOPY --chown=65532:65532 . /app\nENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1\nUSER 65532:65532\nENTRYPOINT [\"python3\", " + mustJSON(entryPath) + "]\n" + cmdJSON}, nil
	case "php":
		return runtimeBuildStrategy{baseImages: []string{"php:8.4-cli-alpine"}, dockerfile: "FROM php:8.4-cli-alpine\nWORKDIR /app\nCOPY --chown=65532:65532 . /app\nUSER 65532:65532\nENTRYPOINT [\"php\", " + mustJSON(entryPath) + "]\n" + cmdJSON}, nil
	case "binary":
		if !entryExecutable {
			return runtimeBuildStrategy{}, errors.New("binary service entry must be marked executable in container.files")
		}
		return runtimeBuildStrategy{baseImages: []string{"alpine:3.21"}, dockerfile: "FROM alpine:3.21\nWORKDIR /app\nCOPY --chown=65532:65532 . /app\nUSER 65532:65532\nENTRYPOINT [" + mustJSON(entryPath) + "]\n" + cmdJSON}, nil
	default:
		return runtimeBuildStrategy{}, fmt.Errorf("unsupported container runtime %q; supported runtimes are go, node, python, php and binary", runtime)
	}
}

func argsDirective(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return "CMD " + mustJSON(args) + "\n"
}

func containerEntryPath(files []nar.ServiceContainerFile, resourceID string) (string, bool) {
	for _, file := range files {
		if file.Resource == resourceID {
			return file.Path, true
		}
	}
	return "", false
}

func hasContainerFile(files []nar.ServiceContainerFile, path string) bool {
	for _, file := range files {
		if file.Path == path {
			return true
		}
	}
	return false
}

func mustJSON(value any) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func imageName(id, version, hash string) string {
	return "nelvi-service-" + safeSlug(id, 50) + ":" + safeSlug(version, 24) + "-" + hash[:12]
}

func containerName(id, instanceID, hash string) string {
	sum := sha256.Sum256([]byte(instanceID))
	instanceHash := hex.EncodeToString(sum[:])[:8]
	return "nelvi-service-" + safeSlug(id, 36) + "-" + instanceHash + "-" + hash[:12]
}

func serviceNetworkName(id, instanceID, hash string) string {
	sum := sha256.Sum256([]byte(instanceID))
	instanceHash := hex.EncodeToString(sum[:])[:8]
	return "nelvi-svc-net-" + safeSlug(id, 30) + "-" + instanceHash + "-" + hash[:8]
}

func safeSlug(value string, max int) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.ReplaceAll(value, ".", "-")
	value = strings.ReplaceAll(value, "_", "-")
	value = dockerSlugPattern.ReplaceAllString(value, "-")
	value = strings.Trim(value, "-")
	if value == "" {
		value = "service"
	}
	if len(value) > max {
		value = strings.Trim(value[:max], "-")
	}
	return value
}

// healthFromDockerStatus distinguishes process and Docker healthcheck states;
// an "Up" process without a healthy healthcheck is never reported as healthy.
func healthFromDockerStatus(status string) string {
	s := strings.ToLower(strings.TrimSpace(status))
	switch {
	case strings.Contains(s, "(unhealthy)"):
		return "unhealthy"
	case strings.Contains(s, "(health: starting)"):
		return "starting"
	case strings.Contains(s, "(healthy)"):
		return "healthy"
	case strings.HasPrefix(s, "up "):
		return "running"
	case strings.HasPrefix(s, "created"):
		return "created"
	case strings.HasPrefix(s, "exited"), strings.HasPrefix(s, "stopped"):
		return "stopped"
	default:
		return "unknown"
	}
}

// Diagnostics makes a bounded, read-only resource observation for one instance.
// It does not mutate the Docker runtime or join any service network.
func (c *DockerController) Diagnostics(ctx context.Context, serviceID, instanceID string) (ServiceDiagnostics, error) {
	item, err := c.Get(ctx, serviceID, instanceID)
	if err != nil {
		return ServiceDiagnostics{}, err
	}
	out := ServiceDiagnostics{Service: item, ObservedAt: time.Now().UTC(), ContainerObserved: true}
	if !strings.HasPrefix(strings.ToLower(item.Status), "up ") {
		return out, nil
	}
	observation := c.observeContainerResources(ctx, item.ContainerID)
	if observation.Metrics != nil {
		out.Metrics = *observation.Metrics
	}
	return out, nil
}

func (c *DockerController) observeContainerResources(ctx context.Context, id string) runtimeprovider.ResourceObservation {
	out := runtimeprovider.ResourceObservation{ObservedAt: time.Now().UTC()}
	if !containerIDPattern.MatchString(id) {
		return out
	}
	raw, err := c.runner.Run(ctx, "", "container", "stats", "--no-stream", "--format", "{{json .}}", id)
	if err != nil || len(raw) > 4096 {
		return out
	}
	var stats struct {
		CPUPercent    string `json:"CPUPerc"`
		MemoryUsage   string `json:"MemUsage"`
		MemoryPercent string `json:"MemPerc"`
		PIDs          string `json:"PIDs"`
	}
	if json.Unmarshal(raw, &stats) != nil || stats.CPUPercent == "" || stats.MemoryUsage == "" || stats.PIDs == "" || stats.CPUPercent == "--" || stats.MemoryUsage == "--" || stats.PIDs == "--" {
		return out
	}
	out.Available = true
	out.Metrics = &runtimeprovider.ResourceMetrics{CPUPercent: stats.CPUPercent, MemoryUsage: stats.MemoryUsage, MemoryPercent: stats.MemoryPercent, PIDs: stats.PIDs}
	out.ObservedAt = time.Now().UTC()
	return out
}
