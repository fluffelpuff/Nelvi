package instances

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"nelvi.host/internal/hostpath"
)

const FrontendRuntimeV2 = "nelvi-frontend-host-runtime:nginx-1.27-v2"
const FrontendRuntimeV3 = "nelvi-frontend-host-runtime:nginx-1.27-v3"

func SupportedFrontendRuntime(image string) bool {
	return image == FrontendRuntimeV2 || image == FrontendRuntimeV3
}

// SystemConfiguration is the non-secret operator configuration stored in the
// existing instance record. A prepared instance has a desired configuration;
// it becomes applied only when the instance is marked running. Deployment env
// and launch records remain the execution inputs and evidence, respectively.
// The build mode and selected/active release already live in Instance.
type SystemConfiguration struct {
	Organization            string `json:"organization"`
	Edition                 string `json:"edition,omitempty"`
	PublicOrigin            string `json:"publicOrigin"`
	Distribution            string `json:"distribution"`
	WorkspacePort           int    `json:"workspacePort"`
	ConsumerPort            int    `json:"consumerHostPort,omitempty"`
	AdminWorkspace          bool   `json:"adminWorkspace,omitempty"`
	ComposeEnabled          bool   `json:"composeEnabled"`
	NativeRuntimeDisabled   bool   `json:"nativeRuntimeDisabled,omitempty"`
	TerminalRuntimeDisabled bool   `json:"terminalRuntimeDisabled,omitempty"`
	ComposePort             int    `json:"composePort,omitempty"`
}

func ValidateInstallationIdentity(organization, origin string, edition ...string) error {
	if organization == "" || organization != strings.TrimSpace(organization) || utf8.RuneCountInString(organization) > 120 || strings.ContainsAny(organization, "\x00\r\n'") {
		return errors.New("INVALID_PRIMARY_ORGANIZATION_NAME")
	}
	return ValidateWorkspaceOrigin(origin, edition...)
}

// ValidateWorkspaceOrigin is independent of the primary organization so the
// configuration menu can edit fields in any order.
func ValidateWorkspaceOrigin(origin string, edition ...string) error {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return errors.New("INVALID_PUBLIC_ORIGIN")
	}
	for _, ch := range u.Host {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '.' || ch == ':' || ch == '[' || ch == ']') {
			return errors.New("INVALID_PUBLIC_ORIGIN_HOST")
		}
	}
	domainIndependent := len(edition) == 1 && (edition[0] == "basic" || edition[0] == "enterprise")
	if u.Scheme != "https" && !(u.Scheme == "http" && (domainIndependent || u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1")) {
		return errors.New("HTTPS_PUBLIC_ORIGIN_REQUIRED")
	}
	if u.Scheme == "http" {
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return errors.New("WORKSPACE_HTTP_PORT_REQUIRED")
		}
	}
	return nil
}

// WorkspaceHostBind is the canonical IPv4 host publication policy. Public
// HTTPS and localhost HTTP use loopback; explicitly selected LAN HTTP uses
// the existing all-interface publication. Consumer and Compose stay local.
func WorkspaceHostBind(origin string) string {
	u, err := url.Parse(origin)
	if err == nil && u.Scheme == "http" {
		host := u.Hostname()
		ip := net.ParseIP(host)
		if !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
			return "0.0.0.0"
		}
	}
	return "127.0.0.1"
}

// NormalizeEdition validates the canonical operator selection. An empty value
// is not an explicit edition choice and is handled by the caller.
func NormalizeEdition(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if value != "basic" && value != "enterprise" {
		return "", errors.New("INVALID_NELVI_EDITION")
	}
	return value, nil
}

// ComponentModes contains only explicit operator overrides. An omitted mode
// preserves the current selection. Native and Terminal are independent;
// neither runtime owns the shared controller.
type ComponentModes struct {
	Compose, Native, Terminal string
}

func (c SystemConfiguration) WithComponentModes(m ComponentModes) (SystemConfiguration, error) {
	for _, setting := range []struct {
		name, mode string
		flag       *bool
		inverted   bool
	}{
		{"COMPOSE", m.Compose, &c.ComposeEnabled, false},
		{"NATIVE", m.Native, &c.NativeRuntimeDisabled, true},
		{"TERMINAL", m.Terminal, &c.TerminalRuntimeDisabled, true},
	} {
		switch setting.mode {
		case "":
		case "on", "off":
			*setting.flag = (setting.mode == "on") != setting.inverted
		default:
			return SystemConfiguration{}, fmt.Errorf("INVALID_%s_MODE", setting.name)
		}
	}
	if !c.ComposeEnabled {
		c.ComposePort = 0
	}
	if err := c.validateComponentDependencies(); err != nil {
		return SystemConfiguration{}, err
	}
	return c, nil
}

func (c SystemConfiguration) InstallMode() string {
	if c.ComposeEnabled {
		return "compose"
	}
	return "workspace"
}

func (c SystemConfiguration) validateComponentDependencies() error {
	if c.ComposeEnabled && c.Distribution != "nelvi" {
		return errors.New("COMPOSE_DISTRIBUTION_NOT_SUPPORTED")
	}
	if !c.ComposeEnabled && c.ComposePort != 0 {
		return errors.New("COMPOSE_PORT_REQUIRES_ENABLED_COMPOSE")
	}
	if !c.AdminWorkspace && c.ConsumerPort != 0 {
		return errors.New("CONSUMER_PORT_REQUIRES_ENTERPRISE")
	}
	return nil
}

// ResolveHostPorts is shared by install and update. Explicit selections are
// excluded from automatic allocations. Owned ports may be reused only by the
// instance whose existing publication has been independently verified by the
// caller. Reservations cover other desired configurations in the same batch.
// This is a read-only probe; Docker remains the final exclusive bind authority.
func (c SystemConfiguration) ResolveHostPorts(owned, reserved []int) (SystemConfiguration, error) {
	if err := c.validateComponentDependencies(); err != nil {
		return SystemConfiguration{}, err
	}
	requests := []struct {
		port       *int
		bind, name string
		start      int
		enabled    bool
	}{
		{&c.WorkspacePort, WorkspaceHostBind(c.PublicOrigin), "WORKSPACE", 8080, true},
		{&c.ConsumerPort, "127.0.0.1", "CONSUMER", 8081, c.AdminWorkspace},
		{&c.ComposePort, "127.0.0.1", "COMPOSE", 4300, c.ComposeEnabled},
	}
	used := append([]int(nil), reserved...)
	// Reserve all explicit fields first, even if a preceding field is automatic.
	for _, r := range requests {
		if !r.enabled || *r.port == 0 {
			continue
		}
		if *r.port < 1 || *r.port > 65535 {
			return SystemConfiguration{}, errors.New("INVALID_REQUESTED_HOST_PORT")
		}
		if slices.Contains(used, *r.port) {
			return SystemConfiguration{}, errors.New("WORKSPACE_CONSUMER_COMPOSE_PORT_CONFLICT")
		}
		used = append(used, *r.port)
	}
	for _, r := range requests {
		if !r.enabled {
			continue
		}
		if *r.port != 0 {
			if !slices.Contains(owned, *r.port) {
				if _, err := ChooseHostPort(r.bind, *r.port, r.start, r.name); err != nil {
					return SystemConfiguration{}, err
				}
			}
			continue
		}
		port, err := ChooseHostPort(r.bind, 0, r.start, r.name, used...)
		if err != nil {
			return SystemConfiguration{}, err
		}
		*r.port = port
		used = append(used, port)
	}
	if err := c.Validate(); err != nil {
		return SystemConfiguration{}, err
	}
	return c, nil
}

func (c SystemConfiguration) Validate() error {
	if err := c.validateComponentDependencies(); err != nil {
		return err
	}
	if c.Edition != "" {
		if edition, err := NormalizeEdition(c.Edition); err != nil || edition != c.Edition {
			return errors.New("INVALID_NELVI_EDITION")
		}
	}
	if c.AdminWorkspace != (c.Edition == "enterprise") {
		return errors.New("ADMIN_WORKSPACE_REQUIRES_ENTERPRISE")
	}
	if c.AdminWorkspace && c.ConsumerPort == 0 {
		return errors.New("CONSUMER_WORKSPACE_PORT_REQUIRED")
	}
	if c.ConsumerPort != 0 && (!c.AdminWorkspace || c.ConsumerPort < 1 || c.ConsumerPort > 65535 || c.ConsumerPort == c.WorkspacePort || c.ConsumerPort == c.ComposePort) {
		return errors.New("INVALID_CONSUMER_WORKSPACE_PORT")
	}
	if err := ValidateInstallationIdentity(c.Organization, c.PublicOrigin, c.Edition); err != nil {
		return err
	}
	if c.PublicOrigin != strings.TrimRight(c.PublicOrigin, "/") {
		return errors.New("INVALID_CANONICAL_PUBLIC_ORIGIN")
	}
	if c.Distribution != "nelvi" && c.Distribution != "nelvi-minimal" {
		return errors.New("INVALID_DISTRIBUTION")
	}
	if c.WorkspacePort < 1 || c.WorkspacePort > 65535 || (c.ComposeEnabled && (c.ComposePort < 1 || c.ComposePort > 65535 || c.ComposePort == c.WorkspacePort)) || (!c.ComposeEnabled && c.ComposePort != 0) {
		return errors.New("INVALID_WORKSPACE_PORT_CONFIGURATION")
	}
	u, _ := url.Parse(c.PublicOrigin)
	if u.Scheme == "http" && u.Port() != strconv.Itoa(c.WorkspacePort) {
		return errors.New("WORKSPACE_ORIGIN_PORT_MISMATCH")
	}
	return nil
}

// DeploymentConfiguration validates the non-secret configuration against the
// actual persisted launch inputs. Older installed instances can recover their
// configuration from those same files; no credentials are copied or replaced.
func (r Registry) DeploymentConfiguration(inst Instance) (SystemConfiguration, error) {
	return r.deploymentConfiguration(inst, "")
}

func (r Registry) deploymentConfiguration(inst Instance, expectedRelease string) (SystemConfiguration, error) {
	var result SystemConfiguration
	base, err := r.Dir(inst.ID)
	if err != nil {
		return result, err
	}
	raw, err := hostpath.SafeFile(filepath.Join(base, "deployment", "launch.json"))
	if err != nil {
		return result, err
	}
	var launch struct {
		Schema, Instance, Engine, Mode, Phase, Project, Release        string
		HostPort, ComposeHostPort, ConsumerHostPort                    int
		AdminWorkspace, NativeRuntimeDisabled, TerminalRuntimeDisabled bool
		NativeV2Topology                                               *struct{ Disabled, Active bool }
		FrontendRuntimeImage                                           string
	}
	if json.Unmarshal(raw, &launch) != nil || launch.Schema != "nelvi.host-launch/v1" || launch.Instance != inst.ID || launch.Engine != inst.Engine || launch.Project != inst.DockerProject || (launch.Mode != "workspace" && launch.Mode != "compose") || (launch.Phase != "running" && launch.Phase != "installing") {
		return result, errors.New("INVALID_CONFIGURATION_LAUNCH_IDENTITY")
	}
	if (launch.NativeV2Topology != nil && launch.NativeV2Topology.Disabled != launch.NativeRuntimeDisabled) || (launch.NativeRuntimeDisabled && launch.Phase == "running" && (launch.NativeV2Topology == nil || launch.NativeV2Topology.Active)) {
		return result, errors.New("NATIVE_RUNTIME_CONFIGURATION_MISMATCH")
	}
	if expectedRelease != "" && launch.Release != expectedRelease {
		return result, errors.New("DEPLOYMENT_RELEASE_MISMATCH")
	}
	if inst.Status == "running" && launch.Phase != "running" {
		return result, errors.New("CONFIGURATION_NOT_APPLIED")
	}
	raw, err = hostpath.SafeFile(filepath.Join(base, "config", "deployment.env"))
	if err != nil {
		return result, err
	}
	// Never return the raw env or include secret values in diagnostics.
	fields := map[string]string{}
	wanted := map[string]bool{"NELVI_INSTANCE_ID": true, "NELVI_CONTAINER_ENGINE": true, "NELVI_PRIMARY_ORGANIZATION_NAME": true, "NELVI_PUBLIC_ORIGIN": true, "NELVI_SERVER_URL": true, "NELVI_DISTRIBUTION": true, "NELVI_INSTALL_MODE": true, "NELVI_TERMINAL_RUNTIME_DISABLED": true, "NELVI_EDITION": true, "NELVI_WORKSPACE_ADMIN_ADDR": true, "NELVI_FRONTEND_WORKSPACE_PORT": true, "NELVI_FRONTEND_RUNTIME_IMAGE": true, "NELVI_FRONTEND_CONSUMER_MAPPING": true}
	for _, line := range strings.Split(string(raw), "\n") {
		key, val, ok := strings.Cut(line, "=")
		if !ok || !wanted[key] {
			continue
		}
		if _, exists := fields[key]; exists {
			return result, fmt.Errorf("DUPLICATE_CONFIGURATION_FIELD: %s", key)
		}
		fields[key] = val
	}
	if fields["NELVI_INSTANCE_ID"] != inst.ID || fields["NELVI_CONTAINER_ENGINE"] != inst.Engine || fields["NELVI_INSTALL_MODE"] != launch.Mode || fields["NELVI_SERVER_URL"] != fields["NELVI_PUBLIC_ORIGIN"] {
		return result, errors.New("DEPLOYMENT_CONFIGURATION_IDENTITY_MISMATCH")
	}
	if value := fields["NELVI_TERMINAL_RUNTIME_DISABLED"]; (value != "" && value != "false" && value != "true") || (value == "true") != launch.TerminalRuntimeDisabled {
		return result, errors.New("TERMINAL_RUNTIME_CONFIGURATION_MISMATCH")
	}
	name := fields["NELVI_PRIMARY_ORGANIZATION_NAME"]
	if len(name) < 2 || name[0] != '\'' || name[len(name)-1] != '\'' {
		return result, errors.New("INVALID_DEPLOYMENT_ORGANIZATION")
	}
	runtimeImage := fields["NELVI_FRONTEND_RUNTIME_IMAGE"]
	if launch.FrontendRuntimeImage != runtimeImage || (runtimeImage != "" && !SupportedFrontendRuntime(runtimeImage)) {
		return result, errors.New("FRONTEND_RUNTIME_CONFIGURATION_MISMATCH")
	}
	result = SystemConfiguration{AdminWorkspace: launch.AdminWorkspace, Edition: fields["NELVI_EDITION"], Organization: name[1 : len(name)-1], PublicOrigin: fields["NELVI_PUBLIC_ORIGIN"], Distribution: fields["NELVI_DISTRIBUTION"], WorkspacePort: launch.HostPort, ConsumerPort: launch.ConsumerHostPort, ComposeEnabled: launch.Mode == "compose", ComposePort: launch.ComposeHostPort, NativeRuntimeDisabled: launch.NativeRuntimeDisabled, TerminalRuntimeDisabled: launch.TerminalRuntimeDisabled}
	if err = result.Validate(); err != nil {
		return SystemConfiguration{}, err
	}
	for key, want := range result.WorkspaceEnvironment() {
		if result.Edition == "" && key == "NELVI_FRONTEND_WORKSPACE_PORT" && fields[key] == "" {
			continue
		}
		if fields[key] != want {
			return SystemConfiguration{}, fmt.Errorf("WORKSPACE_DEPLOYMENT_FIELD_MISMATCH: %s", key)
		}
	}
	if result.AdminWorkspace && !SupportedFrontendRuntime(runtimeImage) {
		return SystemConfiguration{}, errors.New("INVALID_ADMIN_WORKSPACE_DEPLOYMENT")
	}
	// Verify all selections on the read-only plan used by Core, not only
	// the controller environment and launch topology.
	if raw, planErr := hostpath.SafeFile(filepath.Join(base, "runtime", "host-plan.json")); planErr == nil {
		var plan struct {
			Schema, Instance, Release                      string
			NativeRuntimeDisabled, TerminalRuntimeDisabled bool
		}
		if json.Unmarshal(raw, &plan) != nil || plan.Schema != "nelvi.host-runtime-plan/v1" || plan.Instance != inst.ID || (launch.Release != "" && plan.Release != launch.Release) {
			return SystemConfiguration{}, errors.New("COMPONENT_RUNTIME_PLAN_IDENTITY_MISMATCH")
		}
		if plan.NativeRuntimeDisabled != result.NativeRuntimeDisabled || plan.TerminalRuntimeDisabled != result.TerminalRuntimeDisabled {
			return SystemConfiguration{}, errors.New("COMPONENT_RUNTIME_PLAN_SELECTION_MISMATCH")
		}
	} else if expectedRelease != "" || inst.Configuration != nil || result.NativeRuntimeDisabled || result.TerminalRuntimeDisabled {
		return SystemConfiguration{}, errors.New("COMPONENT_RUNTIME_PLAN_MISSING")
	}
	if inst.Configuration != nil && *inst.Configuration != result {
		return SystemConfiguration{}, errors.New("APPLIED_SYSTEM_CONFIGURATION_MISMATCH")
	}
	return result, nil
}

// PortPublication describes a Docker publication at either boundary of the
// instance. The container port is fixed; the outer host port is operator-owned.
type PortPublication struct {
	Bind          string
	HostPort      int
	ContainerPort int
}

func (p PortPublication) DockerArgument() string {
	return net.JoinHostPort(p.Bind, strconv.Itoa(p.HostPort)) + ":" + strconv.Itoa(p.ContainerPort) + "/tcp"
}
func (c SystemConfiguration) OuterPublications() []PortPublication {
	result := []PortPublication{{WorkspaceHostBind(c.PublicOrigin), c.WorkspacePort, 8080}}
	if c.ConsumerPort != 0 {
		result = append(result, PortPublication{"127.0.0.1", c.ConsumerPort, 8081})
	}
	if c.ComposeEnabled {
		result = append(result, PortPublication{"127.0.0.1", c.ComposePort, 4300})
	}
	return result
}
func (c SystemConfiguration) FrontendPublications() []PortPublication {
	if c.AdminWorkspace {
		return []PortPublication{{"0.0.0.0", 8080, 8081}, {"0.0.0.0", 8081, 8080}}
	}
	return []PortPublication{{"0.0.0.0", 8080, 8080}}
}
func (c SystemConfiguration) WorkspaceEnvironment() map[string]string {
	adminAddr, frontendPort, consumer := "", "8080", ""
	if c.AdminWorkspace {
		adminAddr, frontendPort, consumer = ":8082", "8081", "0.0.0.0:8081:8080"
	}
	return map[string]string{"NELVI_EDITION": c.Edition, "NELVI_WORKSPACE_ADMIN_ADDR": adminAddr, "NELVI_FRONTEND_WORKSPACE_PORT": frontendPort, "NELVI_FRONTEND_CONSUMER_MAPPING": consumer}
}

// DeploymentEnvironment is the canonical non-secret configuration projection
// used by initial deployment and by subsequent configuration cutovers.
func (c SystemConfiguration) DeploymentEnvironment() map[string]string {
	env := c.WorkspaceEnvironment()
	env["NELVI_PUBLIC_ORIGIN"] = c.PublicOrigin
	env["NELVI_SERVER_URL"] = c.PublicOrigin
	env["NELVI_INSTALL_MODE"] = c.InstallMode()
	env["NELVI_TERMINAL_RUNTIME_DISABLED"] = strconv.FormatBool(c.TerminalRuntimeDisabled)
	return env
}

// Probe, not a reservation: the Docker bind is authoritative. Both install and
// reconfiguration use this allocator and exclude other selected host ports.
func ChooseHostPort(bind string, requested, start int, name string, exclude ...int) (int, error) {
	if requested < 0 || requested > 65535 {
		return 0, errors.New("INVALID_REQUESTED_HOST_PORT")
	}
	if requested != 0 {
		if slices.Contains(exclude, requested) {
			return 0, errors.New("WORKSPACE_CONSUMER_COMPOSE_PORT_CONFLICT")
		}
		l, err := net.Listen("tcp4", net.JoinHostPort(bind, strconv.Itoa(requested)))
		if err != nil {
			return 0, fmt.Errorf("REQUESTED_%s_PORT_IN_USE: %d: %w", name, requested, err)
		}
		_ = l.Close()
		return requested, nil
	}
	for port := start; port < start+150 && port <= 65535; port++ {
		if slices.Contains(exclude, port) {
			continue
		}
		l, err := net.Listen("tcp4", net.JoinHostPort(bind, strconv.Itoa(port)))
		if err == nil {
			_ = l.Close()
			return port, nil
		}
	}
	return 0, errors.New("NO_FREE_LOCAL_PORT")
}
