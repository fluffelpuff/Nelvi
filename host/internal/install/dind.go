package install

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
	"nelvi.host/internal/update"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// DinDOptions are exactly the fields accepted by the native installer.
// Workspace is mandatory; Compose is the current optional feature. Edition
// is independent of the selected release and build mode.
type DinDOptions struct {
	Instance                string
	Organization            string
	Origin                  string
	Compose                 bool
	NativeRuntimeDisabled   bool
	TerminalRuntimeDisabled bool
	Root                    string
	Release                 string
	BuildMode               string
	Edition                 string
	WorkspacePort           int
	ConsumerPort            int
	ComposePort             int
	Context                 string
	Progress                func(string)
	Admin                   *InitialAdmin
	// ReplaceUnfinished records the operator's consent to remove an unfinished
	// installation under this name, including any data it already holds.
	ReplaceUnfinished bool
}

// InitialAdmin is used only during the first start, through the existing
// system.setup.complete Core API. It is never written to deployment.env.
type InitialAdmin struct {
	Username    string
	DisplayName string
	Password    string
}

type DinDResult struct {
	Instance                string                   `json:"instance"`
	Organization            string                   `json:"primaryOrganization"`
	Origin                  string                   `json:"publicOrigin"`
	Compose                 bool                     `json:"composeEnabled"`
	NativeRuntimeDisabled   bool                     `json:"nativeRuntimeDisabled,omitempty"`
	TerminalRuntimeDisabled bool                     `json:"terminalRuntimeDisabled,omitempty"`
	Engine                  string                   `json:"engine"`
	OuterContainer          string                   `json:"outerContainer"`
	Release                 string                   `json:"release"`
	BuildMode               string                   `json:"buildMode"`
	Edition                 string                   `json:"edition"`
	HostPort                int                      `json:"hostPort"`
	ComposePort             int                      `json:"composeHostPort,omitempty"`
	ConsumerPort            int                      `json:"consumerHostPort,omitempty"`
	SetupTokenFile          string                   `json:"setupTokenFile"`
	AdminSetup              string                   `json:"adminSetup"`
	CleanupWarning          string                   `json:"cleanupWarning,omitempty"`
	AdminError              string                   `json:"adminError,omitempty"`
	NativeV2Topology        *update.NativeV2Topology `json:"nativeV2Topology,omitempty"`
}

func ValidateDinDOptions(p DinDOptions) error {
	if p.Edition != "" {
		if _, err := instances.NormalizeEdition(p.Edition); err != nil {
			return err
		}
	}
	if _, err := update.ResolveBuildMode(p.BuildMode); err != nil {
		return err
	}
	if err := hostpath.ValidateID(p.Instance); err != nil {
		return err
	}
	edition := strings.ToLower(strings.TrimSpace(p.Edition))
	if edition == "" {
		edition = "basic"
	}
	if err := instances.ValidateInstallationIdentity(strings.TrimSpace(p.Organization), p.Origin, edition); err != nil {
		return err
	}
	if err := validateRequestedPorts(p, edition); err != nil {
		return err
	}
	if p.Root != "" && !filepath.IsAbs(p.Root) {
		return errors.New("SOURCE_ROOT_MUST_BE_ABSOLUTE")
	}
	if p.Admin != nil {
		if strings.TrimSpace(p.Admin.Username) == "" || strings.ContainsAny(p.Admin.Username, "\x00\r\n") || utf8.RuneCountInString(p.Admin.Username) > 120 ||
			strings.TrimSpace(p.Admin.DisplayName) == "" || strings.ContainsAny(p.Admin.DisplayName, "\x00\r\n") || utf8.RuneCountInString(p.Admin.DisplayName) > 120 ||
			len(p.Admin.Password) < 10 {
			return errors.New("INVALID_INITIAL_ADMIN")
		}
	}
	return nil
}

func randomHex() (string, error) {
	b := make([]byte, 32)
	if _, e := rand.Read(b); e != nil {
		return "", e
	}
	return hex.EncodeToString(b), nil
}
func installEnv(p DinDOptions, configuration instances.SystemConfiguration) ([]byte, error) {
	secrets := make([]string, 6)
	for i := range secrets {
		v, e := randomHex()
		if e != nil {
			return nil, e
		}
		secrets[i] = v
	}
	master := make([]byte, 32)
	if _, e := rand.Read(master); e != nil {
		return nil, e
	}
	// Compose .env supports single-quoted strings. Reject embedded apostrophes
	// rather than admitting interpolation into Docker Compose variable values.
	if strings.Contains(configuration.Organization, "'") {
		return nil, errors.New("ORGANIZATION_NAME_UNSUPPORTED_QUOTE")
	}
	engineName, bind, httpPort, publicPort := "dind", "0.0.0.0", 8080, 4300

	workspaceEnv := configuration.DeploymentEnvironment()
	entries := []string{
		"NELVI_INSTANCE_ID=" + p.Instance, "NELVI_CONTAINER_ENGINE=" + engineName,
		"NELVI_PUBLIC_ORIGIN=" + workspaceEnv["NELVI_PUBLIC_ORIGIN"],
		"NELVI_SERVER_URL=" + workspaceEnv["NELVI_SERVER_URL"],
		"NELVI_PRIMARY_ORGANIZATION_NAME='" + configuration.Organization + "'",
		"NELVI_EDITION=" + workspaceEnv["NELVI_EDITION"],
		"NELVI_WORKSPACE_ADMIN_ADDR=" + workspaceEnv["NELVI_WORKSPACE_ADMIN_ADDR"], "NELVI_FRONTEND_WORKSPACE_PORT=" + workspaceEnv["NELVI_FRONTEND_WORKSPACE_PORT"],
		"NELVI_FRONTEND_CONSUMER_MAPPING=" + workspaceEnv["NELVI_FRONTEND_CONSUMER_MAPPING"],
		"NELVI_FRONTEND_RUNTIME_IMAGE=" + instances.FrontendRuntimeV3,
		"NELVI_TERMINAL_RUNTIME_DISABLED=" + workspaceEnv["NELVI_TERMINAL_RUNTIME_DISABLED"],
		"NELVI_VERSION=" + p.Release, "NELVI_DISTRIBUTION=" + configuration.Distribution, "NELVI_INSTALL_MODE=" + workspaceEnv["NELVI_INSTALL_MODE"],
		"NELVI_FRONTEND_BIND=" + bind, "NELVI_HTTP_PORT=" + strconv.Itoa(httpPort),
		"NELVI_COMPOSE_BIND=" + bind, "NELVI_COMPOSE_HTTP_PORT=" + strconv.Itoa(publicPort),
		"NELVI_POSTGRES_PASSWORD=" + secrets[0], "NELVI_S3_ACCESS_KEY=nelvi-local-s3",
		"NELVI_S3_SECRET_KEY=" + secrets[1], "NELVI_SERVICE_TOKEN=" + secrets[2],
		"NELVI_SERVICE_CONTROLLER_TOKEN=" + secrets[3], "NELVI_INGRESS_PROXY_SECRET=" + secrets[4],
		"NELVI_TLS_PROXY_CIDR=127.0.0.1/32", "NELVI_SECRETS_MASTER_KEY=" + base64.StdEncoding.EncodeToString(master),
		"NELVI_WORKSPACE_SETUP_TOKEN=" + secrets[5],
	}
	return []byte(strings.Join(entries, "\n") + "\n"), nil
}

type dindRunner struct {
	root, base                                                                string
	context                                                                   string
	outer                                                                     string
	egressGID                                                                 uint32
	egressDaemon                                                              string
	imageMount                                                                bool
	nativeImageID                                                             string
	nativeV2Mounts                                                            *update.NativeV2MountPlan
	nativeDisabled                                                            bool
	projectRecoveryService, projectRecoveryOperation, projectRecoveryReplaces string
	projectRecoveryVolumes                                                    map[string]string
	initialProjectServices                                                    []string
	initialProjectVolumes                                                     []string
	initialProjectOperation                                                   string
}

func (r dindRunner) command(ctx context.Context, args ...string) *exec.Cmd {
	if r.context != "" {
		args = append([]string{"--context", r.context}, args...)
	}
	cmd := exec.CommandContext(ctx, "docker", args...)
	engine.InheritLifecycleLock(ctx, cmd)
	if r.root != "" {
		cmd.Dir = r.root
	}
	return cmd
}
func (r dindRunner) run(ctx context.Context, timeout time.Duration, args ...string) (string, error) {
	return r.runInput(ctx, timeout, nil, args...)
}
func (r dindRunner) runInput(ctx context.Context, timeout time.Duration, input io.Reader, args ...string) (string, error) {
	call, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := r.command(call, args...)
	cmd.Stdin = input
	return installDockerOutput(cmd, args[0])
}

func installDockerOutput(cmd *exec.Cmd, action string) (string, error) {
	data, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(string(data))
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			msg = strings.TrimSpace(msg + "\n" + string(exit.Stderr))
		}
		if len(msg) > 1200 {
			msg = msg[len(msg)-1200:]
		}
		return "", fmt.Errorf("DOCKER_%s_FAILED: %w: %s", action, err, msg)
	}
	return strings.TrimSpace(string(data)), nil
}
func (r dindRunner) inner(ctx context.Context, timeout time.Duration, args ...string) (string, error) {
	if r.outer == "" {
		return "", errors.New("DIND_CONTAINER_REQUIRED")
	}
	return r.run(ctx, timeout, append([]string{"exec", r.outer, "docker"}, args...)...)
}
func (r dindRunner) copy(ctx context.Context, src, dst string) error {
	_, e := r.run(ctx, 12*time.Minute, "cp", src, dst)
	return e
}
func (r dindRunner) wait(ctx context.Context) error {
	limit := time.NewTimer(120 * time.Second)
	defer limit.Stop()
	for {
		if _, e := r.inner(ctx, 10*time.Second, "info", "--format", "{{.ID}}"); e == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-limit.C:
			return errors.New("DIND_DAEMON_NOT_READY")
		case <-time.After(2 * time.Second):
		}
	}
}
func (r dindRunner) compose(ctx context.Context, id, release, auth string, features bool, args ...string) (string, error) {
	if r.outer == "" {
		return "", errors.New("DIND_CONTAINER_REQUIRED")
	}
	for _, file := range []string{"compose.yml", "compose.host-runtime.yml"} {
		if _, err := r.run(ctx, time.Minute, "exec", r.outer, "cmp", "-s", "/opt/nelvi/source/"+file, "/opt/nelvi/host/shared/releases/"+release+"/deployment/"+file); err != nil {
			return "", fmt.Errorf("INSTALL_COMPOSE_SOURCE_CHANGED: %s: %w", file, err)
		}
	}
	var overlay string
	if r.egressGID != 0 || r.imageMount {
		var err error
		overlay, err = update.DeploymentControllerOverlay(id, r.egressDaemon, r.egressGID, r.imageMount, r.nativeImageID, r.nativeV2Mounts, r.nativeDisabled)
		if err != nil {
			return "", err
		}
		if r.initialProjectOperation != "" {
			overlay, err = installInitialProjectOverlay(overlay, r.initialProjectServices, r.initialProjectVolumes, r.initialProjectOperation)
			if err != nil {
				return "", err
			}
		}
		if r.projectRecoveryService != "" {
			overlay, err = installProjectRecoveryOverlay(overlay, r.projectRecoveryService, r.projectRecoveryOperation, r.projectRecoveryReplaces, r.projectRecoveryVolumes)
			if err != nil {
				return "", err
			}
		}
	}
	call, cancel := context.WithTimeout(ctx, 55*time.Minute)
	defer cancel()
	cmd, err := update.DeploymentComposeCommand(call, engine.Client{Context: r.context, InnerContainer: r.outer, WorkDir: r.root}, update.DeploymentComposeOptions{
		Instance: id, Project: "nelvi-" + id, Release: release, Authorization: auth,
		Overlay: overlay, ComposeEnabled: features,
	}, args...)
	if err != nil {
		return "", err
	}
	if len(args) > 0 && args[0] == "config" {
		// The service list and JSON definition are machine-readable stdout.
		// Compose diagnostics must not become part of the project definition.
		// Never echo failed config output: it may contain deployment secrets.
		data, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("DOCKER_exec_FAILED: %w", err)
		}
		return strings.TrimSpace(string(data)), nil
	}
	return installDockerOutput(cmd, "exec")
}

// A zero requested port selects an available host port. Internal container
// ports are fixed by the existing listener and Compose contracts.
func validateRequestedPorts(p DinDOptions, edition string) error {
	if p.WorkspacePort < 0 || p.WorkspacePort > 65535 {
		return errors.New("INVALID_WORKSPACE_PORT")
	}
	if p.ConsumerPort < 0 || p.ConsumerPort > 65535 || (p.ConsumerPort != 0 && edition != "enterprise") {
		return errors.New("INVALID_CONSUMER_WORKSPACE_PORT")
	}
	if p.ComposePort < 0 || p.ComposePort > 65535 || (p.ComposePort != 0 && !p.Compose) {
		return errors.New("INVALID_COMPOSE_PORT")
	}
	workspace := p.WorkspacePort
	origin, err := url.Parse(p.Origin)
	if err != nil {
		return err
	}
	if origin.Scheme == "http" {
		port, err := strconv.Atoi(origin.Port())
		if err != nil || port < 1 || port > 65535 {
			return errors.New("INVALID_WORKSPACE_PORT")
		}
		if workspace != 0 && workspace != port {
			return errors.New("WORKSPACE_ORIGIN_PORT_MISMATCH")
		}
		workspace = port
	}
	seen := map[int]bool{}
	for _, port := range []int{workspace, p.ConsumerPort, p.ComposePort} {
		if port == 0 {
			continue
		}
		if seen[port] {
			return errors.New("WORKSPACE_CONSUMER_COMPOSE_PORT_CONFLICT")
		}
		seen[port] = true
	}
	return nil
}

// Resolve the complete non-secret configuration before expensive builds or
// persistent deployment mutations. Explicit selections are reserved in the
// allocation plan even when a preceding field is automatic. Docker performs
// the final exclusive port bind; a local probe is not a reservation.
func resolveInstallationConfiguration(reg instances.Registry, p DinDOptions) (instances.SystemConfiguration, string, error) {
	c := instances.SystemConfiguration{AdminWorkspace: p.Edition == "enterprise", Edition: p.Edition, Organization: strings.TrimSpace(p.Organization), PublicOrigin: strings.TrimRight(p.Origin, "/"), Distribution: "nelvi", ComposeEnabled: p.Compose, NativeRuntimeDisabled: p.NativeRuntimeDisabled, TerminalRuntimeDisabled: p.TerminalRuntimeDisabled}
	origin, err := url.Parse(p.Origin)
	if err != nil {
		return c, "", err
	}
	bind := instances.WorkspaceHostBind(p.Origin)
	workspace := p.WorkspacePort
	if origin.Scheme == "http" {
		workspace, _ = strconv.Atoi(origin.Port())
	}
	c.WorkspacePort, c.ConsumerPort, c.ComposePort = workspace, p.ConsumerPort, p.ComposePort
	reserved, err := reg.ReservedHostPorts(p.Instance)
	if err != nil {
		return c, "", err
	}
	skip, err := c.ReserveHostPorts(reserved, nil)
	if err != nil {
		return c, "", err
	}
	c, err = c.ResolveHostPorts(nil, skip)
	if err != nil {
		return c, "", err
	}

	return c, bind, nil
}

func InstallInstance(ctx context.Context, reg instances.Registry, p DinDOptions) (DinDResult, error) {
	var out DinDResult
	if err := ValidateDinDOptions(p); err != nil {
		return out, err
	}
	if !filepath.IsAbs(p.Root) || !filepath.IsAbs(reg.Home) || p.Release == "" {
		return out, errors.New("INSTALL_SOURCE_OR_RELEASE_MISSING")
	}
	if err := hostpath.NoSymlinkPath(p.Root); err != nil {
		return out, err
	}
	mode, e := update.ResolveBuildMode(p.BuildMode)
	if e != nil {
		return out, e
	}
	p.BuildMode = mode
	if p.Edition == "" {
		p.Edition = "basic"
	}
	p.Edition, e = instances.NormalizeEdition(p.Edition)
	if e != nil {
		return out, e
	}
	_, e = update.ValidateSourceBuildSelection(p.Root, p.Release, mode)
	if e != nil {
		return out, e
	}
	productVersion := p.Release
	p.Release, e = update.ReleaseArtifact(productVersion, mode)
	if e != nil {
		return out, e
	}
	if existing, e := reg.Read(p.Instance); e == nil {
		if existing.Status == "prepared" && existing.ActiveRelease == nil && existing.SelectedRelease == p.Release {
			if existing.BuildMode != "" && existing.BuildMode != mode {
				return out, errors.New("INSTALL_RECOVERY_BUILD_MODE_CHANGED")
			}
			meta, err := update.VerifyRelease(reg.Home, p.Release)
			if err != nil {
				return out, err
			}
			if err = meta.CheckSourceSelection(p.Root, mode); err != nil {
				return out, err
			}
			return resumeNativeV2Installation(ctx, reg, p, existing)
		}
		report := p.Progress
		if report == nil {
			report = func(string) {}
		}
		if e = replaceUnfinishedInstallation(ctx, reg, p, report); e != nil {
			return out, e
		}
	} else if !os.IsNotExist(e) {
		return out, e
	}
	report := p.Progress
	if report == nil {
		report = func(string) {}
	}
	configuration, _, e := resolveInstallationConfiguration(reg, p)
	if e != nil {
		return out, e
	}
	port, consumerPort, composePort := configuration.WorkspacePort, configuration.ConsumerPort, configuration.ComposePort
	outer := "nelvi-dind-" + p.Instance

	r := dindRunner{context: p.Context, outer: outer, root: p.Root, nativeDisabled: p.NativeRuntimeDisabled}
	outerDaemon, e := (engine.Client{Context: p.Context}).DaemonHost(ctx)
	if e != nil {
		return out, e
	}

	{
		// Never overwrite a previous or unrelated DinD attempt.
		if found, e := r.run(ctx, time.Minute, "ps", "-aq", "--filter", "name=^/"+outer+"$", "--format", "{{.ID}}"); e != nil {
			return out, e
		} else if found != "" {
			return out, errors.New("DIND_CONTAINER_ALREADY_EXISTS")
		}
		for _, part := range []string{"engine-data", "installation-data"} {
			name := outer + "-" + part
			rows, e := r.run(ctx, time.Minute, "volume", "ls", "--filter", "name="+name, "--format", "{{.Name}}")
			if e != nil {
				return out, e
			}
			for _, row := range strings.Fields(rows) {
				if row == name {
					return out, fmt.Errorf("DIND_VOLUME_ALREADY_EXISTS: %s", part)
				}
			}
		}
	}
	egressGID, err := update.PlanNativeEgressInstall(ctx, engine.Client{Context: p.Context})
	if err != nil {
		return out, err
	}
	r.egressGID = egressGID
	if e = update.RecoverSourceCompiler(ctx, reg.Home, engine.Client{Context: p.Context}); e != nil {
		return out, e
	}
	arch, e := r.run(ctx, time.Minute, "version", "--format", "{{.Server.Arch}}")
	if e != nil {
		return out, e
	}
	switch arch {
	case "x86_64":
		arch = "amd64"
	case "aarch64":
		arch = "arm64"
	}
	if arch != "amd64" && arch != "arm64" {
		return out, errors.New("UNSUPPORTED_DOCKER_ARCHITECTURE")
	}
	permanentRoot, meta, _, e := update.PrepareDeploymentRelease(ctx, reg.Home, p.Release, p.Root, mode, arch, configuration.Distribution, func(ctx context.Context) error {
		report("Nelvi-Release für Linux vorbereiten")
		_, err := update.BuildSourceDistribution(ctx, p.Root, reg.Home, productVersion, arch, p.Context, configuration.Distribution, mode)
		return err
	})
	if e != nil {
		return out, e
	}
	if e = update.VerifyComponentArtifacts(meta, configuration); e != nil {
		return out, e
	}
	p.Root = permanentRoot
	r.root = permanentRoot
	env, e := installEnv(p, configuration)
	if e != nil {
		return out, e
	}
	project := "nelvi-" + p.Instance
	base, e := reg.Dir(p.Instance)
	if e != nil {
		return out, e
	}
	r.base = base
	operation, e := randomHex()
	if e != nil {
		return out, e
	}
	if actual, e := (engine.Client{Context: p.Context}).DaemonHost(ctx); e != nil || actual != outerDaemon {
		return out, errors.New("INSTALL_OUTER_DAEMON_CHANGED")
	}
	launch := map[string]any{"schema": "nelvi.host-launch/v1", "instance": p.Instance, "engine": "dind", "dindContainer": outer, "daemonId": "", "installOperation": operation, "outerDaemonId": outerDaemon, "installStep": "carrier", "project": project, "release": p.Release, "mode": map[bool]string{false: "workspace", true: "compose"}[p.Compose], "phase": "installing", "updatedAt": time.Now().UTC().Format(time.RFC3339Nano)}
	launch["hostPort"] = port
	launch["adminWorkspace"] = configuration.AdminWorkspace
	launch["nativeRuntimeDisabled"] = configuration.NativeRuntimeDisabled
	launch["terminalRuntimeDisabled"] = configuration.TerminalRuntimeDisabled
	if consumerPort != 0 {
		launch["consumerHostPort"] = consumerPort
	}
	launch["frontendRuntimeImage"] = instances.FrontendRuntimeV3
	if p.Compose {
		launch["composeHostPort"] = composePort
	}
	inst, e := reg.PrepareInstallation(p.Instance, p.Release, project, mode, configuration, func(stage, final string) error {
		if e := prepareInstanceFiles(reg.Home, stage, final, p.Release, env, egressGID, "dind", p.NativeRuntimeDisabled, p.TerminalRuntimeDisabled); e != nil {
			return e
		}
		return persistInstallLaunch(filepath.Join(stage, "deployment", "launch.json"), launch)
	})
	if e != nil {
		return out, e
	}
	unlock, e := lockInstallActivation(base)
	if e != nil {
		return out, e
	}
	defer unlock()
	if _, e = reg.DeploymentConfiguration(inst); e != nil {
		return out, e
	}

	return continueInstallation(ctx, reg, p, inst, r, launch, meta, env, report)
}

// Both initial execution and recovery enter the same preparation/activation path.
// Once Compose is authorized, never recopy mutable instance directories or rebuild
// the pinned runtime images. The launch record is the durable stage boundary.
func continueInstallation(ctx context.Context, reg instances.Registry, p DinDOptions, inst instances.Instance, r dindRunner, launch map[string]any, meta update.Manifest, env []byte, report func(string)) (_ DinDResult, retErr error) {
	var out DinDResult
	var e error
	base, outer, project := r.base, r.outer, inst.DockerProject
	launchPath := filepath.Join(base, "deployment", "launch.json")
	configuration := *inst.Configuration
	port, composePort := configuration.WorkspacePort, configuration.ComposePort
	launcherClient := engine.Client{Context: p.Context, InnerContainer: outer}
	initialDaemon, e := ensureInstallCarrier(ctx, reg, r, inst, launch, report)
	if e != nil {
		return out, e
	}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, update.CleanupFailedInstallPreparation(ctx, reg, launcherClient, inst.ID, initialDaemon))
		}
	}()
	if e = update.RecoverInstallPreparation(ctx, reg, launcherClient, inst, initialDaemon); e != nil {
		return out, e
	}
	// Recovery must retire any abandoned compiler session even if the pinned
	// release was already published and no new compilation will be necessary.
	if e = update.RecoverSourceCompiler(ctx, reg.Home, launcherClient); e != nil {
		return out, e
	}
	r.egressDaemon = initialDaemon
	r.imageMount = true
	step, _ := launch["installStep"].(string)
	if step == "prepare" {
		if rows, err := launcherClient.Project(ctx, project); err != nil {
			return out, err
		} else if len(rows) != 0 {
			return out, errors.New("INSTALL_UNEXPECTED_PROJECT_BEFORE_ACTIVATION")
		}
		// Publish the verified deployment before any inner image build. The
		// carrier owns its context; no runtime build needs the outer image store.
		report("Verifizierte Release-Dateien in DinD übertragen")
		for _, dir := range []string{"/opt/nelvi/source", "/opt/nelvi/host/shared/releases", "/opt/nelvi/host/instances/" + p.Instance, "/opt/nelvi/host/instances/" + p.Instance + "/deployment"} {
			if _, e = r.run(ctx, time.Minute, "exec", outer, "mkdir", "-p", dir); e != nil {
				return out, e
			}
		}
		// Shared preparation keeps optional terminal selection and the controller
		// image contract identical to an update before any writer is started.
		report("Controller- und ausgewählte Terminal-Runtime-Images vorbereiten")
		controllerImageID, terminalImageID, e := update.PrepareDeploymentComponents(ctx, reg, launcherClient, inst, p.Root, p.Release, meta.Architecture, configuration, nil)
		if e != nil {
			return out, e
		}
		if terminalImageID != "" {
			launch["terminalImageId"] = terminalImageID
		}

		r.imageMount = true
		if r.egressGID != 0 || r.imageMount {
			if actual, err := launcherClient.Daemon(ctx); err != nil || actual != initialDaemon {
				return out, errors.New("INSTALL_RECOVERY_DAEMON_CHANGED")
			}
			if r.imageMount {
				if e = update.PrepareNativeImageMount(ctx, engine.Client{Context: p.Context, InnerContainer: outer}, p.Instance, r.egressDaemon); e != nil {
					return out, e
				}
			}
			if !configuration.NativeRuntimeDisabled {
				report("Native-Runtime-Basisimage vor dem Start bereitstellen")
				if r.nativeImageID, e = update.PrepareDeploymentNativeBase(ctx, reg, launcherClient, inst, p.Root, p.Release, meta.Architecture); e != nil {
					return out, e
				}
			}
			mounts, e := update.PrepareNativeV2InstallMounts(ctx, engine.Client{Context: p.Context, InnerContainer: outer}, p.Instance, r.egressDaemon)
			if e != nil {
				return out, e
			}
			r.nativeV2Mounts = &mounts
		}
		{
			report("Verifizierte Deployment- und Instanzdateien in DinD bereitstellen")
			if _, e = r.run(ctx, time.Minute, "exec", outer, "cp", "-a", "/opt/nelvi/host/shared/releases/"+p.Release+"/deployment/.", "/opt/nelvi/source"); e != nil {
				return out, e
			}
			entries, e := os.ReadDir(base)
			if e != nil {
				return out, e
			}
			for _, entry := range entries {
				if entry.Name() != "config" && entry.Name() != "deployment" && entry.Name() != "maintenance" && entry.Name() != "runtime" {
					if e = r.copy(ctx, filepath.Join(base, entry.Name()), outer+":/opt/nelvi/host/instances/"+p.Instance); e != nil {
						return out, e
					}
				}
			}
			if e = update.InitializeDinDRuntime(ctx, reg, launcherClient, p.Instance, p.Release); e != nil {
				return out, e
			}
			if _, e = r.run(ctx, time.Minute, "exec", outer, "chown", "-R", "65532:65532", "/opt/nelvi/host/instances/"+p.Instance+"/artifacts/nar-store"); e != nil {
				return out, e
			}
		}
		report("Einmalige Runtime-Images bauen")
		coreImageID, e := update.PrepareRuntimeLauncher(ctx, reg, launcherClient, p.Instance, p.Release, meta, "nelvi-core", "")
		if e != nil {
			return out, e
		}
		frontendID, e := update.PrepareRuntimeLauncher(ctx, reg, launcherClient, p.Instance, p.Release, meta, "nelvi-frontend", "")
		if e != nil {
			return out, e
		}
		image, e := update.PrepareRuntimeLauncher(ctx, reg, launcherClient, p.Instance, p.Release, meta, "services", "")
		if e != nil {
			return out, e
		}

		if e = update.VerifyFrontendLauncherFiles(ctx, engine.Client{Context: p.Context, InnerContainer: outer}, frontendID, p.Root); e != nil {
			return out, e
		}
		launch["frontendRuntimeImageId"] = frontendID
		launch["serviceRuntimeImageId"] = image
		launch["coreRuntimeImageId"] = coreImageID
		if meta.RuntimeLauncher != "" {
			launch["runtimeLauncher"] = meta.RuntimeLauncher
		}
		launch["controllerImageId"] = controllerImageID
		launch["nativeImageID"] = r.nativeImageID
		launch["nativeEgressGID"] = r.egressGID
		launch["nativeMountPlan"] = r.nativeV2Mounts
		launch["installStep"] = "compose"
		if e = persistInstallLaunch(launchPath, launch); e != nil {
			return out, e
		}
	} else if step != "compose" && step != "project" {
		return out, errors.New("INSTALL_RECOVERY_STEP_INVALID")
	}
	// Re-read the pinned proofs from the durable launch record even on the first run.
	proof, e := readInstallPreparation(launchPath)
	if e != nil {
		return out, e
	}
	r.nativeImageID = proof.NativeImageID
	r.nativeV2Mounts = proof.NativeMountPlan
	controllerImageID := proof.ControllerImageID
	if e = update.VerifyInstallPreparedImages(ctx, launcherClient, initialDaemon, p.Release, meta, configuration, proof.CoreRuntimeImageID, proof.FrontendRuntimeImageID, proof.ServiceRuntimeImageID, controllerImageID, proof.NativeImageID, proof.TerminalImageID); e != nil {
		return out, e
	}
	if e = update.VerifyDinDRelease(ctx, reg, launcherClient, p.Release); e != nil {
		return out, e
	}
	if e = update.VerifyDinDReleasePointers(ctx, launcherClient, p.Instance, p.Release); e != nil {
		return out, e
	}
	if e = update.VerifyFrontendLauncherFiles(ctx, launcherClient, proof.FrontendRuntimeImageID, p.Root); e != nil {
		return out, e
	}
	token, e := randomHex()
	if e != nil {
		return out, e
	}
	daemon := initialDaemon
	client, e := (engine.Client{Context: p.Context, InnerContainer: outer}).ForInstallation(inst)
	if e != nil {
		return out, e
	}
	var snapshot engine.Snapshot
	if proof.InstallStep == "compose" {
		// No persistent writer may start before its full graph and volume
		// creation identities have been recorded in the existing launch record.
		selected, err := r.compose(ctx, p.Instance, p.Release, token, p.Compose, "config", "--services")
		if err != nil {
			return out, err
		}
		definition, err := readInstallProjectDefinition(ctx, r, inst, token)
		if err != nil {
			return out, err
		}
		creation := r
		creation.initialProjectServices = strings.Fields(selected)
		creation.initialProjectVolumes, err = definition.managedVolumes(inst.DockerProject)
		if err != nil {
			return out, err
		}
		creation.initialProjectOperation = proof.InstallOperation
		if e = verifyPartialInstallProject(ctx, creation, inst, proof, definition); e != nil {
			return out, e
		}
		if _, e = creation.compose(ctx, p.Instance, p.Release, token, p.Compose, "up", "--no-start", "--no-build", "--no-recreate"); e != nil {
			return out, e
		}
		if e = verifyPartialInstallProject(ctx, creation, inst, proof, definition); e != nil {
			return out, e
		}
		snapshot, e = client.SnapshotProject(ctx, reg.Home, inst)
		if e != nil {
			return out, e
		}
		if e = verifyInstallSelectedServices(snapshot, selected); e != nil {
			return out, e
		}
		volumes, err := captureInstallProjectVolumes(ctx, client, snapshot)
		if err != nil {
			return out, err
		}
		if err = verifyInitialProjectVolumeConsumers(ctx, client, snapshot, volumes, definition, proof.InstallOperation); err != nil {
			return out, err
		}
		launch["nativeProject"] = snapshot
		launch["projectVolumes"] = volumes
		launch["installStep"] = "project"
		if e = persistInstallLaunch(launchPath, launch); e != nil {
			return out, e
		}
		proof, e = readInstallPreparation(launchPath)
		if e != nil {
			return out, e
		}
	}
	snapshot, e = recoverInstallProject(ctx, reg, client, inst, r, proof, launch, token)
	if e != nil {
		return out, e
	}
	proof, e = readInstallPreparation(launchPath)
	if e != nil {
		return out, e
	}
	snapshot, e = startPinnedInstallProject(ctx, reg, client, inst, r, proof, snapshot, token)
	if e != nil {
		return out, e
	}
	if e = waitInstallCoreFrontend(ctx, client, snapshot, p.Release, meta, report); e != nil {
		return out, e
	}
	if r.nativeV2Mounts == nil {
		return out, errors.New("P11_CONTROLLER_MOUNT_PLAN_MISSING")
	}
	var initialController engine.ContainerEvidence
	for _, c := range snapshot.Containers {
		if c.Service == "nelvi-service-controller" {
			if c.ImageID != controllerImageID || c.Image != update.ControllerRuntimeTag {
				return out, errors.New("INSTALL_CONTROLLER_IMAGE_MISMATCH")
			}
			if initialController.ID != "" {
				return out, errors.New("P11_CONTROLLER_IDENTITY_AMBIGUOUS")
			}
			if e = update.VerifyNativeV2InstalledMountIdentities(p.Instance, daemon, *r.nativeV2Mounts, c); e != nil {
				return out, e
			}
			initialController = c
		}
	}
	if initialController.ID == "" {
		return out, errors.New("P11_CONTROLLER_IDENTITY_MISSING")
	}
	ids, er := r.inner(ctx, time.Minute, "ps", "-q", "--no-trunc", "--filter", "label=com.docker.compose.project="+project, "--filter", "label=com.docker.compose.service=nelvi-service-controller")
	if er != nil || len(strings.Fields(ids)) != 1 {
		return out, errors.New("NATIVE_EGRESS_INSTALL_CONTROLLER_UNVERIFIED")
	}
	if er = update.VerifyDinDEgressMount(ctx, engine.Client{Context: p.Context, InnerContainer: outer}, strings.TrimSpace(ids)); er != nil {
		return out, er
	}
	// Stage both owned system containers using the shared P11 operation. The
	// launch identity is already verified. Do not mark the install complete
	// if staging fails, and do not register or start either candidate here.
	report("Native Runtime v2 und Gateway vorbereiten")
	operation, e := readInstallPreparation(launchPath)
	if e != nil {
		return out, e
	}
	topology, e := update.PrepareNativeV2Topology(ctx, reg, client, inst, p.Root, p.Release, meta.Architecture, daemon, true, operation.InstallOperation)
	if e != nil {
		return out, fmt.Errorf("NATIVE_V2_TOPOLOGY_INSTALL_PREPARATION_FAILED: %w", e)
	}
	// On a resumed project-stage installation, stopped candidates may already
	// consume the private volumes. Verify them against the staged proof, not
	// the pre-staging controller-only consumer inventory.
	stagedMounts := *r.nativeV2Mounts
	stagedMounts.Staged = &topology
	if e = update.VerifyNativeV2InstalledMounts(ctx, client, p.Instance, daemon, stagedMounts, initialController); e != nil {
		return out, e
	}
	// The graph was pinned before first start. Never replace the original
	// volume proof with a newly observed (possibly empty) data volume.
	if e = verifyInstallProjectVolumes(ctx, client, *proof.NativeProject, proof.ProjectVolumes); e != nil {
		return out, e
	}
	// Persist the exact stopped candidates and activation inputs before either writer starts.
	launch["nativeV2Topology"] = topology
	launch["nativeProject"] = snapshot
	launch["installStep"] = "native"
	launch["nativeImageID"] = r.nativeImageID
	launch["nativeEgressGID"] = r.egressGID
	launch["updatedAt"] = time.Now().UTC().Format(time.RFC3339Nano)
	if e = persistInstallLaunch(launchPath, launch); e != nil {
		return out, e
	}
	return finishNativeV2Installation(ctx, reg, p, inst, r, client, launch, topology, snapshot, env, port, composePort, token, report, false)
}

// Use the same Core and frontend readiness gate after initial activation and
// after recovering the already-pinned project.
func waitInstallCoreFrontend(ctx context.Context, client engine.Client, snapshot engine.Snapshot, release string, meta update.Manifest, report func(string)) error {
	var core, front string
	for _, c := range snapshot.Containers {
		switch c.Service {
		case "nelvi-core":
			core = c.ID
		case "nelvi-frontend":
			front = c.ID
		}
	}
	if core == "" || front == "" {
		return errors.New("INSTALL_CORE_FRONTEND_IDENTITY_MISSING")
	}
	report("Nelvi-Core und Frontend prüfen")
	bounded, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	var failure error
	for {
		if daemon, err := client.Daemon(bounded); err != nil || daemon != snapshot.DaemonID {
			return errors.New("INSTALL_READINESS_DAEMON_CHANGED")
		}
		_, failure = client.Run(bounded, "exec", core, "/nelvi/releases/"+release+"/bin/nelvi-core", "healthcheck")
		if failure == nil {
			failure = update.VerifyFrontendRelease(bounded, client, front, release, meta)
		}
		if failure == nil {
			return nil
		}
		select {
		case <-bounded.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("CORE_OR_FRONTEND_NOT_READY: %w", failure)
		case <-time.After(3 * time.Second):
		}
	}
}

func finishNativeV2Installation(ctx context.Context, reg instances.Registry, p DinDOptions, inst instances.Instance, r dindRunner, client engine.Client, launch map[string]any, topology update.NativeV2Topology, snapshot engine.Snapshot, env []byte, port, composePort int, token string, report func(string), recovering bool) (DinDResult, error) {
	var out DinDResult
	var e error
	base, outer, daemon := r.base, r.outer, r.egressDaemon
	launchPath := filepath.Join(base, "deployment", "launch.json")
	if topology.Disabled != p.NativeRuntimeDisabled {
		return out, errors.New("INSTALL_NATIVE_SELECTION_MISMATCH")
	}
	topology.Active = !topology.Disabled
	r.nativeV2Mounts.Staged = &topology
	proof, e := readInstallPreparation(launchPath)
	if e != nil {
		return out, e
	}
	if proof.InstallStep != "native" && proof.InstallStep != "controller" && proof.InstallStep != "complete" {
		return out, errors.New("INSTALL_RECOVERY_STEP_INVALID")
	}
	allowMissing := proof.InstallStep == "controller" && !topology.Disabled
	if e = verifyNativeInstallProject(proof, snapshot, inst, allowMissing); e != nil {
		return out, e
	}
	var initialController engine.ContainerEvidence
	for _, c := range snapshot.Containers {
		if c.Service == "nelvi-service-controller" {
			initialController = c
		}
	}
	if topology.Disabled && len(proof.NativeWriterRecovery) != 0 {
		return out, errors.New("INSTALL_NATIVE_DISABLED_RECOVERY_INTENT")
	}
	if recovering && !topology.Disabled {
		restored, changed, err := update.RecoverInstallNativeWriters(ctx, reg, client, inst, topology, initialController, proof.InstallOperation, proof.NativeWriterRecovery, func(intents map[string]string) error {
			launch["nativeWriterRecovery"] = intents
			return persistInstallLaunch(launchPath, launch)
		})
		if err != nil {
			return out, err
		}
		if changed {
			// Atomically bind the verified replacements before starting them.
			// Preserve the activation phase's existing on-disk semantics.
			recorded := restored
			recorded.Active = proof.InstallStep != "native"
			launch["nativeV2Topology"] = recorded
			// A sealed but uncommitted installation can lose a writer. The
			// final controller then references an obsolete writer ID. Return to
			// the existing controller cutover before sealing the new graph.
			if proof.InstallStep == "complete" {
				proof.InstallStep = "controller"
				launch["installStep"] = "controller"
				launch["phase"] = "installing"
				allowMissing = true
			}
			delete(launch, "nativeWriterRecovery")
			if e = persistInstallLaunch(launchPath, launch); e != nil {
				return out, e
			}
			topology = restored
			r.nativeV2Mounts.Staged = &topology
		}
	}
	if !topology.Disabled {
		switch proof.InstallStep {
		case "native":
			if recovering && !initialController.Running {
				// The verified snapshot pins the original controller. Never start a
				// name or replace a missing container in this earlier phase.
				if e = update.VerifyNativeV2InstalledMounts(ctx, client, p.Instance, daemon, *r.nativeV2Mounts, initialController); e != nil {
					return out, e
				}
				if _, e = client.Run(ctx, "start", initialController.ID); e != nil {
					return out, e
				}
			}
			if e = update.VerifyDinDEgressMount(ctx, client, initialController.ID); e != nil {
				return out, e
			}
			if e = update.ActivateNativeV2Writers(ctx, client, topology, initialController, true); e != nil {
				return out, e
			}
			// Seal writer activation before replacing the controller. A crash
			// after this boundary may leave the controller absent or stopped.
			launch["nativeV2Topology"] = topology
			launch["installStep"] = "controller"
			if e = persistInstallLaunch(launchPath, launch); e != nil {
				return out, e
			}
			proof.InstallStep = "controller"
		case "controller", "complete":
			if e = update.ResumeInstallNativeWriters(ctx, client, topology, initialController, allowMissing); e != nil {
				return out, e
			}
		}
		if proof.InstallStep == "controller" {
			if _, e = r.compose(ctx, p.Instance, p.Release, token, p.Compose, "up", "-d", "--no-deps", "--no-build", "--pull", "never", "nelvi-service-controller"); e != nil {
				return out, e
			}
		}
	}
	snapshot, e = client.SnapshotProject(ctx, reg.Home, inst)
	if e != nil {
		return out, e
	}
	if e = verifyNativeInstallProject(proof, snapshot, inst, false); e != nil {
		return out, e
	}

	meta, e := update.VerifyRelease(reg.Home, p.Release)
	if e != nil {
		return out, e
	}

	if recovering {
		snapshot, e = startPinnedInstallProject(ctx, reg, client, inst, r, proof, snapshot, token)
		if e != nil {
			return out, e
		}
		if e = waitInstallCoreFrontend(ctx, client, snapshot, p.Release, meta, report); e != nil {
			return out, e
		}
	}

	controllerVerified := false
	for _, c := range snapshot.Containers {
		if c.Service == "nelvi-service-controller" {
			if e = update.VerifyNativeV2InstalledMounts(ctx, client, p.Instance, daemon, *r.nativeV2Mounts, c); e != nil {
				return out, e
			}
			if e = update.VerifyDinDEgressMount(ctx, client, c.ID); e != nil {
				return out, e
			}
			if !topology.Disabled {
				if e = update.WaitNativeV2Controller(ctx, client, c.ID, true); e != nil {
					return out, e
				}
			}
			controllerVerified = true
		}
	}
	if !controllerVerified {
		return out, errors.New("NATIVE_V2_CONTROLLER_MISSING")
	}
	if meta.RuntimeContract != "" {
		image, e := update.ServiceRuntimeImage(ctx, client, meta.Architecture, meta.RuntimeLauncher)
		if e != nil {
			return out, e
		}
		if launch["serviceRuntimeImageId"] != image {
			return out, errors.New("MANAGED_SERVICE_LAUNCH_IMAGE_CHANGED")
		}
		if meta.RuntimeLauncher != "" {
			core, e := update.CoreRuntimeImage(ctx, client, meta.Architecture, meta.RuntimeLauncher)
			if e != nil || launch["coreRuntimeImageId"] != core || launch["runtimeLauncher"] != meta.RuntimeLauncher {
				return out, errors.New("CORE_RUNTIME_LAUNCH_IMAGE_CHANGED")
			}
		}
		if e = update.WaitManagedServiceReadiness(ctx, client, snapshot, meta, image); e != nil {
			return out, e
		}
		if e = update.VerifyFileIngressConfiguration(ctx, reg, client, snapshot); e != nil {
			return out, e
		}
	}
	if _, e = client.Audit(ctx, reg.Home, inst, true); e != nil {
		return out, e
	}
	if inst.Configuration == nil {
		return out, errors.New("INSTALL_CONFIGURATION_MISSING")
	}
	if e = update.VerifyQuiescentConfiguration(ctx, client, snapshot, meta, *inst.Configuration); e != nil {
		return out, e
	}
	// Seal the actually verified final controller, not the pre-cutover one.
	// If the process dies between launch persistence and registry commit, the
	// complete step can recover this exact graph or a durably authorized
	// replacement while the registry still marks the instance as prepared.
	committed, e := client.SnapshotProject(ctx, reg.Home, inst)
	if e != nil {
		return out, e
	}
	proof.NativeProject = &snapshot
	proof.InstallStep = "complete"
	if e = verifyNativeInstallProject(proof, committed, inst, false); e != nil {
		return out, e
	}
	if e = update.VerifyDeploymentStarted(ctx, client, committed); e != nil {
		return out, e
	}
	if e = verifyInstallProjectVolumes(ctx, client, *proof.NativeProject, proof.ProjectVolumes); e != nil {
		return out, e
	}
	launch["nativeProject"] = committed
	consumerPort := inst.Configuration.ConsumerPort
	launch["phase"] = "running"
	launch["installStep"] = "complete"
	launch["updatedAt"] = time.Now().UTC().Format(time.RFC3339Nano)
	launch["nativeV2Topology"] = topology
	if e = persistInstallLaunch(launchPath, launch); e != nil {
		return out, e
	}
	if _, e = reg.CommitDeployment(p.Instance, "", p.Release, p.BuildMode, inst.Configuration); e != nil {
		return out, e
	}
	out = DinDResult{Instance: p.Instance, Organization: p.Organization, Origin: p.Origin, Compose: p.Compose, NativeRuntimeDisabled: p.NativeRuntimeDisabled, TerminalRuntimeDisabled: p.TerminalRuntimeDisabled, Engine: "dind", OuterContainer: outer, Release: hostpath.ProductVersion(p.Release), BuildMode: p.BuildMode, Edition: p.Edition, HostPort: port, ComposePort: composePort, ConsumerPort: consumerPort, SetupTokenFile: filepath.Join(base, "config", "deployment.env"), AdminSetup: "browser"}
	out.NativeV2Topology = &topology
	if err := update.CleanupAppliedRuntime(ctx, reg, client, inst.ID, daemon, p.Release); err != nil {
		out.CleanupWarning = err.Error()
	}
	if p.Admin != nil {
		report("Ersten Administrator über Nelvi-Core einrichten")
		setupToken := ""
		for _, line := range strings.Split(string(env), "\n") {
			if strings.HasPrefix(line, "NELVI_WORKSPACE_SETUP_TOKEN=") {
				setupToken = strings.TrimPrefix(line, "NELVI_WORKSPACE_SETUP_TOKEN=")
				break
			}
		}
		if setupToken == "" {
			out.AdminSetup = "browser-fallback"
			out.AdminError = "SETUP_TOKEN_UNAVAILABLE"
		} else if err := completeInitialAdmin(ctx, port, p.Origin, p.Organization, setupToken, *p.Admin); err != nil {
			// Installation succeeded. The existing browser setup remains available
			// if the one-time Core API could not create the administrator.
			out.AdminSetup = "browser-fallback"
			out.AdminError = err.Error()
		} else {
			out.AdminSetup = "created"
		}
	}
	_ = inst
	return out, nil
}

// The deployment directory is the existing launch-record authority. Hold its
// inode lock throughout installation/activation; process death releases it.
func lockInstallActivation(base string) (func(), error) {
	dir := filepath.Join(base, "deployment")
	if e := hostpath.NoSymlinkPath(dir); e != nil {
		return nil, e
	}
	f, e := os.Open(dir)
	if e != nil {
		return nil, e
	}
	st, e := f.Stat()
	if e != nil || !st.IsDir() {
		f.Close()
		return nil, errors.New("INSTALL_DEPLOYMENT_DIRECTORY_INVALID")
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, errors.New("INSTALL_ACTIVATION_CONCURRENT")
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }, nil
}

// Resume the existing durable launch intent; never regenerate credentials or
// replace the installation. Native activation still requires exact candidates.
func resumeNativeV2Installation(ctx context.Context, reg instances.Registry, p DinDOptions, inst instances.Instance) (_ DinDResult, retErr error) {
	var out DinDResult
	base, e := reg.Dir(p.Instance)
	if e != nil {
		return out, e
	}
	unlock, e := lockInstallActivation(base)
	if e != nil {
		return out, e
	}
	defer unlock()
	fresh, e := reg.Read(p.Instance)
	if e != nil || fresh.Status != "prepared" || fresh.ActiveRelease != nil || fresh.SelectedRelease != p.Release || fresh.DockerProject != inst.DockerProject {
		return out, errors.New("INSTALL_RECOVERY_REGISTRY_CHANGED")
	}
	raw, e := hostpath.SafeFile(filepath.Join(base, "deployment", "launch.json"))
	if e != nil {
		return out, errors.New("INSTALL_RECOVERY_ACTIVATION_INTENT_MISSING")
	}
	var proof struct {
		Schema, Instance, Engine, Release, Project, Mode, Phase, DaemonID, DinDContainer, NativeImageID string
		NativeEgressGID                                                                                 uint32
		HostPort, ComposeHostPort                                                                       int
		NativeV2Topology                                                                                *update.NativeV2Topology
	}
	var launch map[string]any
	outer := "nelvi-dind-" + p.Instance
	mode := "workspace"
	if p.Compose {
		mode = "compose"
	}
	if json.Unmarshal(raw, &proof) != nil || json.Unmarshal(raw, &launch) != nil || proof.Schema != "nelvi.host-launch/v1" || proof.Instance != p.Instance || proof.Engine != "dind" || proof.Release != p.Release || proof.Project != fresh.DockerProject || proof.Project != "nelvi-"+p.Instance || proof.Mode != mode || proof.DinDContainer != outer || (proof.Phase != "installing" && proof.Phase != "running") {
		return out, errors.New("INSTALL_RECOVERY_ACTIVATION_INTENT_INVALID")
	}
	meta, e := update.VerifyRelease(reg.Home, p.Release)
	if e != nil {
		return out, e
	}
	if e = meta.CheckBuildSelection(p.BuildMode, ""); e != nil {
		return out, e
	}
	if meta.Deployment {
		root, _, _, err := update.DeploymentRelease(reg.Home, p.Release)
		if err != nil {
			return out, err
		}
		p.Root = root
	}
	config, e := reg.DeploymentConfiguration(fresh)
	if e != nil {
		return out, e
	}
	if config.TerminalRuntimeDisabled != p.TerminalRuntimeDisabled || config.NativeRuntimeDisabled != p.NativeRuntimeDisabled {
		mode := map[bool]string{false: "on", true: "off"}
		return out, fmt.Errorf("INSTALL_RECOVERY_COMPONENT_SELECTION_CHANGED: repeat with --native-mode %s --terminal-mode %s, or start over after %s", mode[config.NativeRuntimeDisabled], mode[config.TerminalRuntimeDisabled], discardCommand(p.Instance))
	}
	if (p.WorkspacePort != 0 && config.WorkspacePort != p.WorkspacePort) ||
		(p.ConsumerPort != 0 && config.ConsumerPort != p.ConsumerPort) ||
		(p.ComposePort != 0 && config.ComposePort != p.ComposePort) {
		return out, errors.New("INSTALL_RECOVERY_PORT_CONFIGURATION_CHANGED")
	}
	env, e := hostpath.SafeFile(filepath.Join(base, "config", "deployment.env"))
	if e != nil {
		return out, e
	}
	for _, line := range []string{"NELVI_PUBLIC_ORIGIN=" + strings.TrimRight(p.Origin, "/"), "NELVI_PRIMARY_ORGANIZATION_NAME='" + strings.TrimSpace(p.Organization) + "'", "NELVI_VERSION=" + p.Release, "NELVI_INSTALL_MODE=" + mode, "NELVI_INSTANCE_ID=" + p.Instance, "NELVI_EDITION=" + p.Edition} {
		if !strings.Contains("\n"+string(env), "\n"+line+"\n") {
			return out, errors.New("INSTALL_RECOVERY_CONFIGURATION_CHANGED")
		}
	}
	if config.Edition != p.Edition || config.ComposeEnabled != p.Compose || fresh.Configuration == nil {
		return out, errors.New("INSTALL_RECOVERY_CONFIGURATION_CHANGED")
	}
	step, _ := launch["installStep"].(string)
	if step == "carrier" || step == "prepare" || step == "compose" || step == "project" {
		if proof.Phase != "installing" || proof.NativeV2Topology != nil {
			return out, errors.New("INSTALL_RECOVERY_STEP_INVALID")
		}
		gid, err := update.PlanNativeEgressInstall(ctx, engine.Client{Context: p.Context})
		if err != nil {
			return out, err
		}
		r := dindRunner{root: p.Root, base: base, context: p.Context, outer: outer, egressGID: gid, nativeDisabled: p.NativeRuntimeDisabled}
		report := p.Progress
		if report == nil {
			report = func(string) {}
		}
		report("Unterbrochene Installation anhand des Launch-Datensatzes fortsetzen")
		return continueInstallation(ctx, reg, p, fresh, r, launch, meta, env, report)
	}
	if step != "native" && step != "controller" && step != "complete" {
		return out, errors.New("INSTALL_RECOVERY_STEP_INVALID")
	}
	if proof.DaemonID == "" || (!p.NativeRuntimeDisabled && proof.NativeImageID == "") || proof.NativeEgressGID != 65532 || proof.NativeV2Topology == nil {
		return out, errors.New("INSTALL_RECOVERY_ACTIVATION_INTENT_INVALID")
	}
	if (step == "complete") != (proof.Phase == "running") {
		return out, errors.New("INSTALL_RECOVERY_STEP_INVALID")
	}
	runner := dindRunner{root: p.Root, base: base, context: p.Context, outer: outer, egressGID: proof.NativeEgressGID, nativeDisabled: p.NativeRuntimeDisabled}
	report := p.Progress
	if report == nil {
		report = func(string) {}
	}
	daemon, err := ensureInstallCarrier(ctx, reg, runner, fresh, launch, report)
	if err != nil {
		return out, err
	}
	if daemon != proof.DaemonID {
		return out, errors.New("INSTALL_RECOVERY_DAEMON_CHANGED")
	}
	prepared, err := readInstallPreparation(filepath.Join(base, "deployment", "launch.json"))
	if err != nil {
		return out, err
	}
	launcherClient := engine.Client{Context: p.Context, InnerContainer: outer}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, update.CleanupFailedInstallPreparation(ctx, reg, launcherClient, fresh.ID, daemon))
		}
	}()
	if e = update.RecoverInstallPreparation(ctx, reg, launcherClient, fresh, daemon); e != nil {
		return out, e
	}
	if e = update.VerifyInstallPreparedImages(ctx, launcherClient, daemon, p.Release, meta, config, prepared.CoreRuntimeImageID, prepared.FrontendRuntimeImageID, prepared.ServiceRuntimeImageID, prepared.ControllerImageID, prepared.NativeImageID, prepared.TerminalImageID); e != nil {
		return out, e
	}
	if e = update.VerifyFrontendLauncherFiles(ctx, launcherClient, prepared.FrontendRuntimeImageID, p.Root); e != nil {
		return out, e
	}

	if e = update.VerifyDinDRelease(ctx, reg, engine.Client{Context: p.Context, InnerContainer: outer}, p.Release); e != nil {
		return out, e
	}
	if e = update.VerifyDinDReleasePointers(ctx, launcherClient, p.Instance, p.Release); e != nil {
		return out, e
	}
	t := *proof.NativeV2Topology
	if (step == "controller" && (t.Disabled || !t.Active)) || (step == "native" && t.Active) || t.Disabled != p.NativeRuntimeDisabled || (!t.Disabled && !t.Staged) || t.Candidates.Release != p.Release || t.Candidates.Architecture != meta.Architecture || t.Candidates.Instance != p.Instance || t.Candidates.DaemonID != proof.DaemonID || (proof.Phase == "running" && !t.Active && !t.Disabled) {
		return out, errors.New("INSTALL_RECOVERY_TOPOLOGY_INVALID")
	}
	if !t.Disabled || len(t.Candidates.Images) != 0 {
		if e = update.VerifyNativeV2ReleaseArtifacts(meta, t.Candidates); e != nil {
			return out, e
		}
	}
	client, e := (engine.Client{Context: p.Context, InnerContainer: outer}).ForInstallation(fresh)
	if e != nil {
		return out, e
	}
	r := dindRunner{root: p.Root, base: base, context: p.Context, outer: outer, egressDaemon: proof.DaemonID, egressGID: proof.NativeEgressGID, imageMount: true, nativeImageID: proof.NativeImageID, nativeDisabled: p.NativeRuntimeDisabled, nativeV2Mounts: &update.NativeV2MountPlan{ControlVolume: t.ControlVolume, GatewayVolume: t.GatewayVolume, Staged: &t}}
	token, e := randomHex()
	if e != nil {
		return out, e
	}
	snap, e := recoverInstallProject(ctx, reg, client, fresh, r, prepared, launch, token)
	if e != nil {
		return out, e
	}
	report("Verifizierte Native-v2-Aktivierung fortsetzen")
	return finishNativeV2Installation(ctx, reg, p, fresh, r, client, launch, t, snap, env, proof.HostPort, proof.ComposeHostPort, token, report, true)
}
