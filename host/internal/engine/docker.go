package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type lifecycleLockKey struct{}

// Keep the existing host lifecycle lock alive if the parent manager is
// terminated while a Docker client is still executing a mutation.
func WithLifecycleLock(ctx context.Context, lock *os.File) context.Context {
	return context.WithValue(ctx, lifecycleLockKey{}, lock)
}

func InheritLifecycleLock(ctx context.Context, cmd *exec.Cmd) {
	if lock, ok := ctx.Value(lifecycleLockKey{}).(*os.File); ok && lock != nil {
		cmd.ExtraFiles = append(cmd.ExtraFiles, lock)
	}
}

type Client struct {
	Context string
	Timeout time.Duration
	// InnerContainer selects the Docker daemon inside this instance's DinD.
	// Context still selects the outer host daemon; no user-created context is needed.
	InnerContainer string
	// WorkDir is the verified permanent deployment root for a prepared release.
	WorkDir string
	// installInstance is set only by the first-install path; normal audits require running.
	installInstance string
}

// ForInstallation scopes audit access to a prepared, never-activated instance.
func (c Client) ForInstallation(inst instances.Instance) (Client, error) {
	if inst.Engine != "dind" || inst.Status != "prepared" || inst.ActiveRelease != nil || inst.SelectedRelease == "" || c.InnerContainer != "nelvi-dind-"+inst.ID || hostpath.ValidateID(inst.ID) != nil {
		return Client{}, errors.New("INSTALL_AUDIT_AUTHORITY_REQUIRED")
	}
	c.installInstance = inst.ID
	return c, nil
}

func (c Client) dockerArgs(args []string, inner bool, stream bool) ([]string, error) {
	if c.Context != "" && !regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,100}$`).MatchString(c.Context) {
		return nil, errors.New("invalid docker context")
	}
	if inner {
		if c.InnerContainer == "" {
			return nil, errors.New("DIND_REQUIRES_INNER_ENGINE")
		}
		if !regexp.MustCompile(`^nelvi-dind-[a-z][a-z0-9-]{0,59}$`).MatchString(c.InnerContainer) {
			return nil, errors.New("INVALID_DIND_CONTAINER")
		}
		prefix := []string{"exec"}
		if stream {
			prefix = append(prefix, "-i")
		}
		prefix = append(prefix, c.InnerContainer, "docker")
		args = append(prefix, args...)
	}
	if c.Context != "" {
		args = append([]string{"--context", c.Context}, args...)
	}
	return args, nil
}

// RunHost operates only on the outer daemon (for validated DinD ownership and
// copying a verified release into the already-running DinD container).
func (c Client) RunHost(ctx context.Context, args ...string) (string, error) {
	return c.run(ctx, false, args...)
}

func (c Client) Run(ctx context.Context, args ...string) (string, error) {
	return c.run(ctx, true, args...)
}

func (c Client) run(ctx context.Context, inner bool, args ...string) (string, error) {
	args, input, err := prepareSeccompInput(args, inner)
	if err != nil {
		return "", err
	}
	argv, err := c.dockerArgs(args, inner, input != "")
	if err != nil {
		return "", err
	}
	if c.Timeout == 0 {
		c.Timeout = 15 * time.Second
	}
	x, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	cmd := exec.CommandContext(x, "docker", argv...)
	InheritLifecycleLock(x, cmd)
	cmd.Dir = c.WorkDir
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &stdout, max: 2 << 20}
	cmd.Stderr = &limitedWriter{w: &stderr, max: 8192}
	err = cmd.Run()
	if err != nil {
		if x.Err() != nil {
			return "", fmt.Errorf("docker command timed out: %w", x.Err())
		}
		return "", fmt.Errorf("DOCKER_OPERATION_FAILED: %s: %w", dockerFailureCode(args, stderr.String()), err) // never echo stderr or arguments
	}
	return strings.TrimSpace(stdout.String()), nil
}

// Only fixed, allowlisted diagnostics leave this boundary. Raw Docker stderr
// and command arguments may contain credentials, paths or private data.
func dockerFailureCode(args []string, stderr string) string {
	op := "OTHER"
	if len(args) > 0 {
		switch args[0] {
		case "run", "start", "stop", "create", "rm", "exec", "cp", "inspect", "volume", "image", "compose", "ps", "info", "build", "load", "save":
			op = strings.ToUpper(args[0])
		}
	}
	for _, line := range strings.Split(stderr, "\n") {
		switch code := strings.TrimSpace(line); code {
		case "NATIVE_PROFILE_READER_AUTHORITY_INVALID", "NATIVE_PROFILE_READER_LOCK_FAILED", "NATIVE_PROFILE_READER_RECOVERY_FAILED", "NATIVE_PROFILE_READER_CREATE_FAILED", "NATIVE_PROFILE_READER_SOURCE_CHANGED", "NATIVE_PROFILE_READER_INSPECT_FAILED", "NATIVE_PROFILE_READER_IDENTITY_INVALID", "NATIVE_PROFILE_READER_ISOLATION_INVALID", "NATIVE_PROFILE_READER_VOLUME_INVALID", "NATIVE_PROFILE_READER_NAMESPACE_INVALID", "NATIVE_PROFILE_READER_PRIVATE_MOUNT_FAILED", "NATIVE_PROFILE_READER_INVENTORY_FAILED", "NATIVE_PROFILE_READER_CLEANUP_FAILED", "NATIVE_PROFILE_PRIVATE_BIND_UNVERIFIED", "NATIVE_PROFILE_INVENTORY_UNVERIFIED", "NATIVE_PRIVATE_MOUNT_PATH", "NATIVE_PRIVATE_MOUNT_NESTED", "NATIVE_PRIVATE_MOUNT_MULTIPLE_MOUNTS", "NATIVE_PRIVATE_MOUNT_NOT_READONLY", "NATIVE_PRIVATE_MOUNT_PROPAGATION", "NATIVE_PRIVATE_MOUNT_MOUNT_REQUIRED", "NATIVE_PROFILE_MOUNT_CHANGED", "NATIVE_PROFILE_INVENTORY_CHANGED", "NATIVE_PROFILE_INVENTORY_MISSING", "NATIVE_PROFILE_INVENTORY_LIMIT":
			return op + "_" + code
		}
	}
	return op + "_UNCLASSIFIED"
}

// ForInstance binds every Docker operation to the actual inner daemon of the
// selected, registered DinD instance. Never accept a caller-supplied container
// name as proof of instance ownership.
func (c Client) ForInstance(ctx context.Context, home string, instance instances.Instance) (Client, error) {
	if instance.Engine != "dind" {
		return Client{}, errors.New("INVALID_INSTANCE_ENGINE")
	}
	if instance.Status != "running" || instance.ActiveRelease == nil {
		return Client{}, errors.New("INSTANCE_NOT_RUNNING")
	}
	if c.InnerContainer != "" {
		return Client{}, errors.New("NESTED_DIND_SELECTION_FORBIDDEN")
	}
	outer := "nelvi-dind-" + instance.ID
	launchRaw, err := hostpath.SafeFile(filepath.Join(home, "instances", instance.ID, "deployment", "launch.json"))
	if err != nil {
		return Client{}, fmt.Errorf("DIND_LAUNCH_MISSING: %w", err)
	}
	var launch struct {
		Schema        string `json:"schema"`
		Instance      string `json:"instance"`
		Engine        string `json:"engine"`
		DinDContainer string `json:"dindContainer"`
		DaemonID      string `json:"daemonId"`
		Phase         string `json:"phase"`
	}
	if json.Unmarshal(launchRaw, &launch) != nil || launch.Schema != "nelvi.host-launch/v1" ||
		launch.Instance != instance.ID || launch.Engine != "dind" ||
		launch.DinDContainer != outer || launch.DaemonID == "" || launch.Phase != "running" {
		return Client{}, errors.New("DIND_LAUNCH_IDENTITY_INVALID")
	}
	data, err := c.RunHost(ctx, "inspect", outer)
	if err != nil {
		return Client{}, fmt.Errorf("DIND_CONTAINER_UNAVAILABLE: %w", err)
	}
	var matches []Container
	if json.Unmarshal([]byte(data), &matches) != nil || len(matches) != 1 {
		return Client{}, errors.New("DIND_CONTAINER_INSPECT_INVALID")
	}
	v := matches[0]
	if v.Name != "/"+outer || !v.State.Running || v.Config.Labels["org.nelvi.dind"] != "true" ||
		v.Config.Labels["org.nelvi.instance"] != instance.ID || v.Config.Labels["org.nelvi.managed"] != "true" {
		return Client{}, errors.New("DIND_CONTAINER_OWNERSHIP_INVALID")
	}
	inner := c
	inner.InnerContainer = outer
	actual, err := inner.Daemon(ctx)
	if err != nil || actual != launch.DaemonID {
		return Client{}, errors.New("DIND_DAEMON_IDENTITY_CHANGED")
	}
	return inner, nil
}

type limitedWriter struct {
	w   io.Writer
	max int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if len(p) > w.max {
		return 0, fmt.Errorf("docker output exceeds limit")
	}
	n, err := w.w.Write(p)
	w.max -= n
	return n, err
}

type Mount struct {
	Type        string `json:"Type"`
	Name        string `json:"Name,omitempty"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
	RW          bool   `json:"RW"`
}
type Container struct {
	ID         string `json:"Id"`
	Image      string `json:"Image"`
	Name       string `json:"Name"`
	HostConfig struct {
		RestartPolicy struct {
			Name string `json:"Name"`
		} `json:"RestartPolicy"`
	} `json:"HostConfig"`
	Config struct {
		Image  string            `json:"Image"`
		Env    []string          `json:"Env,omitempty"`
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	State struct {
		Running    bool   `json:"Running"`
		Status     string `json:"Status"`
		Restarting bool   `json:"Restarting"`
		OOMKilled  bool   `json:"OOMKilled"`
		ExitCode   int    `json:"ExitCode"`
		Health     struct {
			Status string `json:"Status"`
		} `json:"Health"`
	} `json:"State"`
	Mounts []Mount `json:"Mounts"`
}
type Ownership struct {
	Schema   string    `json:"schema"`
	Instance string    `json:"instance"`
	Engine   string    `json:"engine"`
	DaemonID string    `json:"daemonId"`
	Project  string    `json:"project"`
	Release  string    `json:"release"`
	Observed []Service `json:"observed"`
	ReadOnly bool      `json:"readOnly"`
	Verified bool      `json:"verified"`
}
type Service struct {
	Name    string `json:"service"`
	ID      string `json:"id"`
	Running bool   `json:"running"`
}

func (c Client) Inspect(ctx context.Context, id string) (Container, error) {
	return c.inspect(ctx, id, true)
}
func (c Client) InspectHost(ctx context.Context, id string) (Container, error) {
	return c.inspect(ctx, id, false)
}
func (c Client) inspect(ctx context.Context, id string, inner bool) (Container, error) {
	if !regexp.MustCompile(`^[a-f0-9]{12,64}$`).MatchString(id) {
		return Container{}, fmt.Errorf("invalid container ID")
	}
	out, err := c.run(ctx, inner, "inspect", id)
	if err != nil {
		return Container{}, err
	}
	var v []Container
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		return Container{}, err
	}
	if len(v) != 1 || !strings.HasPrefix(v[0].ID, id) {
		return Container{}, fmt.Errorf("unexpected inspect identity")
	}
	return v[0], nil
}
func (c Client) Daemon(ctx context.Context) (string, error)     { return c.daemon(ctx, true) }
func (c Client) DaemonHost(ctx context.Context) (string, error) { return c.daemon(ctx, false) }
func (c Client) daemon(ctx context.Context, inner bool) (string, error) {
	v, err := c.run(ctx, inner, "info", "--format", "{{.ID}}")
	if err != nil {
		return "", err
	}
	if len(v) < 5 || len(v) > 250 {
		return "", fmt.Errorf("invalid Docker daemon ID")
	}
	return v, nil
}
func (c Client) Project(ctx context.Context, project string) ([]Container, error) {
	ids, err := c.Run(ctx, "ps", "-a", "--filter", "label=com.docker.compose.project="+project, "--format", "{{.ID}}")
	if err != nil {
		return nil, err
	}
	result := []Container{}
	for _, id := range strings.Fields(ids) {
		v, err := c.Inspect(ctx, id)
		if err != nil {
			return nil, err
		}
		if v.Config.Labels["com.docker.compose.project"] != project {
			return nil, fmt.Errorf("foreign compose container")
		}
		result = append(result, v)
	}
	return result, nil
}
func exactPath(actual, expected string, desktop bool) bool {
	a := filepath.Clean(actual)
	e := filepath.Clean(expected)
	if a == e {
		return true
	}
	return desktop && strings.HasPrefix(e, "/Users/") && a == "/host_mnt"+e
}
func checkedMount(v Container, destination, expected string, canAlias bool) error {
	found := 0
	for _, m := range v.Mounts {
		if m.Destination != destination {
			continue
		}
		found++
		if m.Type != "bind" || m.RW || !exactPath(m.Source, expected, canAlias) {
			return fmt.Errorf("UNTRUSTED_MOUNT: %s is not a verified read-only bind from the selected host directory", destination)
		}
	}
	if found != 1 {
		return fmt.Errorf("UNTRUSTED_MOUNT: missing or ambiguous mount: %s", destination)
	}
	return nil
}

// Audit verifies the actual daemon, selected project, immutable release and app
// mounts. A local Docker Desktop alias is permitted only on the local context.
func (c Client) Audit(ctx context.Context, home string, instance instances.Instance, requireRunning bool) (Ownership, error) {
	return c.audit(ctx, home, instance, requireRunning, false, false, "")
}
func (c Client) audit(ctx context.Context, home string, instance instances.Instance, requireRunning, missingCore, missingFrontend bool, frontendCandidate string) (Ownership, error) {
	project, err := instance.Project()
	if err != nil {
		return Ownership{}, err
	}
	if instance.Engine != "dind" {
		return Ownership{}, fmt.Errorf("INVALID_INSTANCE_ENGINE")
	}
	// DinD is a *different* Docker daemon. Never guess the outer daemon:
	// the operator must select an explicit context, whose ID is checked
	// against this instance's pinned launch record immediately below.
	if c.InnerContainer != "nelvi-dind-"+instance.ID {
		return Ownership{}, fmt.Errorf("DIND_REQUIRES_INSTANCE_ENGINE")
	}
	daemon, err := c.Daemon(ctx)
	if err != nil {
		return Ownership{}, err
	}
	out := Ownership{Schema: "nelvi.host-runtime-ownership/v1", Instance: instance.ID, Engine: instance.Engine, DaemonID: daemon, Project: project, Observed: []Service{}}
	// A project label alone is not sufficient: pin every runtime audit to the
	// daemon recorded when this specific instance was launched.
	launchRaw, err := hostpath.SafeFile(filepath.Join(home, "instances", instance.ID, "deployment", "launch.json"))
	if err != nil {
		return out, fmt.Errorf("MISSING_LAUNCH_IDENTITY: %w", err)
	}
	var launch struct {
		Schema                 string `json:"schema"`
		Instance               string `json:"instance"`
		Engine                 string `json:"engine"`
		DaemonID               string `json:"daemonId"`
		Release                string `json:"release"`
		Project                string `json:"project"`
		DinDContainer          string `json:"dindContainer"`
		Phase                  string `json:"phase"`
		FrontendRuntimeImage   string `json:"frontendRuntimeImage"`
		FrontendRuntimeImageID string `json:"frontendRuntimeImageId"`
	}
	if err := json.Unmarshal(launchRaw, &launch); err != nil {
		return out, fmt.Errorf("INVALID_LAUNCH_IDENTITY")
	}
	phaseOK := launch.Phase == "running" && instance.Status == "running" && instance.ActiveRelease != nil
	if c.installInstance != "" {
		fresh, readErr := (instances.Registry{Home: home}).Read(instance.ID)
		phaseOK = readErr == nil && c.installInstance == instance.ID && fresh.Status == "prepared" && fresh.ActiveRelease == nil && fresh.SelectedRelease == instance.SelectedRelease && fresh.DockerProject == instance.DockerProject && launch.Project == project && launch.Release == fresh.SelectedRelease && launch.DinDContainer == c.InnerContainer && (launch.Phase == "installing" || launch.Phase == "running")
	}
	if launch.Schema != "nelvi.host-launch/v1" || launch.Instance != instance.ID || launch.Engine != instance.Engine || launch.DaemonID != daemon || !phaseOK {
		return out, fmt.Errorf("DOCKER_ENGINE_CHANGED: launch identity does not match selected daemon")
	}
	containers, err := c.Project(ctx, project)
	if err != nil {
		return out, err
	}
	desktop := false
	expectedHome := "/opt/nelvi/host"
	for _, component := range []string{"core", "frontend"} {
		matches := []Container{}
		for _, v := range containers {
			l := v.Config.Labels
			if l["org.nelvi.component"] == component {
				matches = append(matches, v)
			}
		}
		if len(matches) == 0 && ((missingCore && component == "core") || (missingFrontend && component == "frontend")) {
			continue
		}
		if len(matches) != 1 {
			return out, fmt.Errorf("OWNER_MISMATCH: exactly one %s container required", component)
		}
		v := matches[0]
		l := v.Config.Labels
		if l["org.nelvi.instance"] != instance.ID || l["org.nelvi.managed"] != "true" {
			return out, fmt.Errorf("OWNER_MISMATCH: foreign %s labels", component)
		}
		expectedImage := "nelvi-core-host-runtime:bookworm-v1"
		if component == "frontend" {
			expectedImage = "nelvi-frontend-host-runtime:nginx-1.27-v1"
			if launch.FrontendRuntimeImage != "" {
				if !instances.SupportedFrontendRuntime(launch.FrontendRuntimeImage) {
					return out, fmt.Errorf("OWNER_MISMATCH: unknown frontend runtime generation")
				}
				expectedImage = launch.FrontendRuntimeImage
			}
		}
		if v.Config.Image != expectedImage && !(component == "core" && v.Config.Image == "nelvi-core-host-runtime:bookworm-v2") && !(component == "frontend" && frontendCandidate == instances.FrontendRuntimeV3 && v.Config.Image == frontendCandidate) {
			return out, fmt.Errorf("OWNER_MISMATCH: unexpected host-runtime image")
		}
		if component == "frontend" && launch.FrontendRuntimeImageID != "" && (frontendCandidate == "" || v.Config.Image == expectedImage) && v.Image != launch.FrontendRuntimeImageID {
			return out, fmt.Errorf("OWNER_MISMATCH: frontend runtime image identity changed")
		}
		if requireRunning && !v.State.Running {
			return out, fmt.Errorf("NOT_RUNNING: %s", component)
		}
		if err := checkedMount(v, "/nelvi/releases", filepath.Join(expectedHome, "shared", "releases"), desktop); err != nil {
			return out, err
		}
		if err := checkedMount(v, "/nelvi/instance/runtime", filepath.Join(expectedHome, "instances", instance.ID, "runtime"), desktop); err != nil {
			return out, err
		}
		out.Observed = append(out.Observed, Service{Name: component, ID: v.ID, Running: v.State.Running})
	}
	if instance.ActiveRelease != nil {
		out.Release = *instance.ActiveRelease
	}
	out.Verified = true
	out.ReadOnly = true
	return out, nil
}

// Stream runs Docker with an argument vector and bounded private binary I/O.
// Unlike Run, it never converts stdout to a string (PG dumps contain NUL bytes).
func (c Client) Stream(ctx context.Context, timeout time.Duration, input io.Reader, output io.Writer, maxOutput int64, args ...string) error {
	return c.stream(ctx, timeout, input, output, maxOutput, nil, true, args...)
}
func (c Client) StreamHost(ctx context.Context, timeout time.Duration, input io.Reader, output io.Writer, maxOutput int64, args ...string) error {
	return c.stream(ctx, timeout, input, output, maxOutput, nil, false, args...)
}

// ArchiveHost streams a whole volume or image through the outer daemon. Its
// size is that of the data, so only the caller's context bounds it.
func (c Client) ArchiveHost(ctx context.Context, input io.Reader, output io.Writer, args ...string) error {
	argv, err := c.dockerArgs(args, false, true)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "docker", argv...)
	InheritLifecycleLock(ctx, cmd)
	cmd.Dir = c.WorkDir
	cmd.Stdin = input
	cmd.Stdout = output
	var stderr bytes.Buffer
	// Warnings of the archive tool must not fail an otherwise complete copy.
	cmd.Stderr = &truncatingWriter{w: &stderr, remaining: 2048}
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("DOCKER_ARCHIVE_CANCELLED: %w", ctx.Err())
		}
		// stderr may name private files; only the fixed code leaves this boundary.
		return fmt.Errorf("DOCKER_ARCHIVE_FAILED: %s: %w", dockerFailureCode(args, stderr.String()), err)
	}
	return nil
}

// StreamWithDiagnostics uses the existing inner-daemon transport and gives a
// trusted caller access to bounded stderr. The caller must protect it and must
// not print it to ordinary logs. Existing stream callers are unchanged.
func (c Client) StreamWithDiagnostics(ctx context.Context, timeout time.Duration, input io.Reader, output io.Writer, maxOutput int64, diagnostic io.Writer, args ...string) error {
	if diagnostic == nil {
		return errors.New("MISSING_PRIVATE_DOCKER_DIAGNOSTIC")
	}
	return c.stream(ctx, timeout, input, output, maxOutput, diagnostic, true, args...)
}

func (c Client) stream(ctx context.Context, timeout time.Duration, input io.Reader, output io.Writer, maxOutput int64, diagnostic io.Writer, inner bool, args ...string) error {
	argv, argErr := c.dockerArgs(args, inner, true)
	if argErr != nil {
		return argErr
	}
	if len(args) == 0 || maxOutput <= 0 || maxOutput > 32<<30 {
		return errors.New("INVALID_DOCKER_STREAM")
	}
	if timeout <= 0 || timeout > 2*time.Hour {
		return errors.New("INVALID_DOCKER_STREAM_TIMEOUT")
	}
	x, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(x, "docker", argv...)
	InheritLifecycleLock(x, cmd)
	cmd.Dir = c.WorkDir
	cmd.Stdin = input
	cmd.Stdout = &boundedWriter{w: output, remaining: maxOutput}
	var stderr bytes.Buffer
	cmd.Stderr = &limitedWriter{w: &stderr, max: 2048}
	if diagnostic != nil {
		cmd.Stderr = &truncatingWriter{w: diagnostic, remaining: 64 << 10}
	}
	if err := cmd.Run(); err != nil {
		if x.Err() != nil {
			return fmt.Errorf("DOCKER_STREAM_TIMEOUT: %w", x.Err())
		}
		// Docker stderr may contain database identity or configuration; do not
		// print it on CLI. Detailed diagnostics can be captured in a private log.
		return fmt.Errorf("DOCKER_STREAM_FAILED: %w", err)
	}
	return nil
}

type boundedWriter struct {
	w         io.Writer
	remaining int64
}

func (w *boundedWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.remaining {
		return 0, errors.New("DOCKER_STREAM_SIZE_LIMIT")
	}
	n, e := w.w.Write(p)
	w.remaining -= int64(n)
	return n, e
}

// Drain excess diagnostic bytes rather than interrupt the Docker operation.
// A real destination write error is still propagated.
type truncatingWriter struct {
	w         io.Writer
	remaining int
}

func (w *truncatingWriter) Write(p []byte) (int, error) {
	n := len(p)
	if len(p) > w.remaining {
		p = p[:w.remaining]
	}
	if len(p) == 0 {
		return n, nil
	}
	written, err := w.w.Write(p)
	w.remaining -= written
	if err != nil {
		return written, err
	}
	if written != len(p) {
		return written, io.ErrShortWrite
	}
	return n, nil
}

// SeccompOptions is the canonical create/inspect representation. The inner
// Docker CLI consumes the JSON via its own stdin (not a host path or bind).
// SeccompCreateArgs uses the same canonical options as inspect verification.
func SeccompCreateArgs(profile json.RawMessage) []string {
	options := SeccompOptions(profile)
	return []string{"--security-opt", options[0], "--security-opt", options[1]}
}

func SeccompOptions(profile json.RawMessage) []string {
	return []string{"no-new-privileges=true", "seccomp=" + string(profile)}
}

// VerifySeccompOptions pins the actual daemon-inspected policy, not a label,
// filename or an assumption about the daemon's default configuration.
func VerifySeccompOptions(options []string, profile json.RawMessage) bool {
	if len(options) != 2 {
		return false
	}
	var nnp, filter bool
	for _, option := range options {
		switch option {
		case "no-new-privileges=true", "no-new-privileges:true":
			if nnp {
				return false
			}
			nnp = true
		default:
			if filter || !strings.HasPrefix(option, "seccomp=") {
				return false
			}
			var actual bytes.Buffer
			if json.Compact(&actual, []byte(strings.TrimPrefix(option, "seccomp="))) != nil || actual.String() != string(profile) {
				return false
			}
			filter = true
		}
	}
	return nnp && filter
}

// prepareSeccompInput turns the release-owned JSON into a single stdin-backed
// Docker CLI option, only for inner container creation. No shell, temp file,
// external socket or alternate daemon is introduced. Docker create does not
// attach container stdin; /dev/stdin is read by the CLI itself.
func prepareSeccompInput(args []string, inner bool) ([]string, string, error) {
	var input string
	for i := 1; i < len(args); i++ {
		if args[i-1] != "--security-opt" || !strings.HasPrefix(args[i], "seccomp={") {
			continue
		}
		if !inner || args[0] != "create" || input != "" {
			return nil, "", errors.New("INVALID_INNER_SECCOMP_TRANSPORT")
		}
		input = strings.TrimPrefix(args[i], "seccomp=")
		if len(input) > 64<<10 || !json.Valid([]byte(input)) {
			return nil, "", errors.New("INVALID_SECCOMP_PROFILE")
		}
		args = append([]string(nil), args...)
		args[i] = "seccomp=/dev/stdin"
	}
	return args, input, nil
}

// VerifyRetiringSeccompOptions is only for the existing stopped-writer
// retirement fence. No unconfined/custom policy is accepted by this exception.
func VerifyRetiringSeccompOptions(options []string, profile json.RawMessage) bool {
	return VerifySeccompOptions(options, profile) || (len(options) == 1 && (options[0] == "no-new-privileges=true" || options[0] == "no-new-privileges:true"))
}
