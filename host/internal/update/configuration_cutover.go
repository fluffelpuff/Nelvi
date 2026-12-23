package update

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"nelvi.host/internal/deployment"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
)

// ConfigurationCutover is bound to the existing release journal. Only the
// nonsecret desired settings and hashes of the exact source/target env are
// persisted. The actual secrets stay exclusively in deployment.env.
type ConfigurationCutover struct {
	Source          instances.SystemConfiguration `json:"source"`
	Target          instances.SystemConfiguration `json:"target"`
	SourceEnvSHA256 string                        `json:"sourceEnvSha256"`
	TargetEnvSHA256 string                        `json:"targetEnvSha256"`
}

func (p *ConfigurationCutover) editionChanged() bool {
	return p != nil && p.Source.Edition != p.Target.Edition
}

func (p *ConfigurationCutover) originChanged() bool {
	return p != nil && p.Source.PublicOrigin != p.Target.PublicOrigin
}
func (p *ConfigurationCutover) composeChanged() bool {
	return p != nil && p.Source.ComposeEnabled != p.Target.ComposeEnabled
}

func (p *ConfigurationCutover) terminalChanged() bool {
	return p != nil && p.Source.TerminalRuntimeDisabled != p.Target.TerminalRuntimeDisabled
}

func (p ConfigurationCutover) validate() error {
	if p.Source.Validate() != nil || p.Target.Validate() != nil || p.Source.Edition == "" || p.Target.Edition == "" || p.Source == p.Target || !releaseFileDigest.MatchString(p.SourceEnvSHA256) || !releaseFileDigest.MatchString(p.TargetEnvSHA256) {
		return errors.New("INVALID_CONFIGURATION_CUTOVER")
	}
	expected := p.Source
	expected.Edition, expected.AdminWorkspace, expected.ConsumerPort = p.Target.Edition, p.Target.AdminWorkspace, p.Target.ConsumerPort
	expected.ComposeEnabled = p.Target.ComposeEnabled
	expected.NativeRuntimeDisabled = p.Target.NativeRuntimeDisabled
	expected.TerminalRuntimeDisabled = p.Target.TerminalRuntimeDisabled
	expected.WorkspacePort, expected.ComposePort, expected.PublicOrigin = p.Target.WorkspacePort, p.Target.ComposePort, p.Target.PublicOrigin
	if (!p.editionChanged() && !p.originChanged() && !p.composeChanged() && !p.terminalChanged()) != (p.SourceEnvSHA256 == p.TargetEnvSHA256) {
		return errors.New("CONFIGURATION_ENV_PROOF_MISMATCH")
	}
	if expected != p.Target {
		return errors.New("UNSUPPORTED_CONFIGURATION_CUTOVER_FIELDS")
	}
	return nil
}

// Rewrite only the workspace fields. Do not copy secret values into the
// journal, parse them as shell code or rebuild the complete environment.
func editionEnvironment(raw []byte, source, target instances.SystemConfiguration) ([]byte, error) {
	from, to := source.DeploymentEnvironment(), target.DeploymentEnvironment()
	if source.TerminalRuntimeDisabled == target.TerminalRuntimeDisabled {
		delete(from, "NELVI_TERMINAL_RUNTIME_DISABLED")
		delete(to, "NELVI_TERMINAL_RUNTIME_DISABLED")
	}
	lines := strings.Split(string(raw), "\n")
	seen := map[string]bool{}
	for i, line := range lines {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		old, selected := from[k]
		if !selected {
			continue
		}
		if seen[k] || v != old {
			return nil, fmt.Errorf("SOURCE_WORKSPACE_ENV_CHANGED: %s", k)
		}
		seen[k] = true
		lines[i] = k + "=" + to[k]
	}
	for _, k := range []string{"NELVI_EDITION", "NELVI_WORKSPACE_ADMIN_ADDR", "NELVI_FRONTEND_WORKSPACE_PORT", "NELVI_FRONTEND_CONSUMER_MAPPING", "NELVI_PUBLIC_ORIGIN", "NELVI_SERVER_URL", "NELVI_INSTALL_MODE"} {
		if seen[k] {
			continue
		}
		if from[k] != "" {
			return nil, fmt.Errorf("SOURCE_WORKSPACE_ENV_MISSING: %s", k)
		}
		lines = append([]string{k + "=" + to[k]}, lines...)
	}
	if _, selected := to["NELVI_TERMINAL_RUNTIME_DISABLED"]; selected && !seen["NELVI_TERMINAL_RUNTIME_DISABLED"] {
		if source.TerminalRuntimeDisabled {
			return nil, errors.New("SOURCE_TERMINAL_CONFIGURATION_MISSING")
		}
		lines = append([]string{"NELVI_TERMINAL_RUNTIME_DISABLED=" + to["NELVI_TERMINAL_RUNTIME_DISABLED"]}, lines...)
	}
	return []byte(strings.Join(lines, "\n")), nil
}

func planConfigurationCutover(reg instances.Registry, inst instances.Instance, target instances.SystemConfiguration) (*ConfigurationCutover, error) {
	if inst.Configuration == nil {
		return nil, errors.New("EDITION_CONFIGURATION_NOT_EXPLICIT")
	}
	source, err := reg.DeploymentConfiguration(inst)
	if err != nil {
		return nil, err
	}
	if source == target {
		return nil, nil
	}
	base, err := reg.Dir(inst.ID)
	if err != nil {
		return nil, err
	}
	raw, err := hostpath.SafeFile(filepath.Join(base, "config", "deployment.env"))
	if err != nil {
		return nil, err
	}
	if !strings.Contains("\n"+string(raw)+"\n", "\nNELVI_FRONTEND_RUNTIME_IMAGE="+instances.FrontendRuntimeV3+"\n") {
		return nil, errors.New("EDITION_CUTOVER_REQUIRES_CURRENT_FRONTEND_RUNTIME")
	}
	projected, err := editionEnvironment(raw, source, target)
	if err != nil {
		return nil, err
	}
	p := ConfigurationCutover{Source: source, Target: target, SourceEnvSHA256: hashBytes(raw), TargetEnvSHA256: hashBytes(projected)}
	if err = p.validate(); err != nil {
		return nil, err
	}
	return &p, nil
}

func (j DurableJournal) editionIntent() *deployment.EditionDeployment {
	if j.ConfigurationCutover == nil {
		return nil
	}
	p := j.ConfigurationCutover
	if !p.editionChanged() {
		return nil
	}
	return &deployment.EditionDeployment{OperationID: j.OperationID, Source: p.Source.Edition, Target: p.Target.Edition, Artifact: j.TargetRelease}
}

func (j DurableJournal) verifyConfigurationSource(reg instances.Registry, inst instances.Instance) error {
	p := j.ConfigurationCutover
	if p == nil {
		return nil
	}
	source, err := reg.DeploymentConfiguration(inst)
	if err != nil {
		return err
	}
	if source != p.Source {
		return errors.New("SOURCE_CONFIGURATION_CHANGED")
	}
	base, err := reg.Dir(inst.ID)
	if err != nil {
		return err
	}
	raw, err := hostpath.SafeFile(filepath.Join(base, "config", "deployment.env"))
	if err != nil {
		return err
	}
	if hashBytes(raw) != p.SourceEnvSHA256 {
		return errors.New("SOURCE_DEPLOYMENT_ENV_CHANGED")
	}
	return nil
}

func (j DurableJournal) targetEnvironment(reg instances.Registry) ([]byte, error) {
	p := j.ConfigurationCutover
	if p == nil {
		return nil, errors.New("CONFIGURATION_CUTOVER_MISSING")
	}
	base, err := reg.Dir(j.InstanceID)
	if err != nil {
		return nil, err
	}
	raw, err := hostpath.SafeFile(filepath.Join(base, "config", "deployment.env"))
	if err != nil {
		return nil, err
	}
	if hashBytes(raw) == p.TargetEnvSHA256 {
		return raw, nil
	}
	if hashBytes(raw) != p.SourceEnvSHA256 {
		return nil, errors.New("DEPLOYMENT_ENV_CHANGED_DURING_CUTOVER")
	}
	out, err := editionEnvironment(raw, p.Source, p.Target)
	if err != nil {
		return nil, err
	}
	if hashBytes(out) != p.TargetEnvSHA256 {
		return nil, errors.New("TARGET_DEPLOYMENT_ENV_CHANGED")
	}
	return out, nil
}

func (j DurableJournal) activateConfigurationEnvironment(reg instances.Registry) error {
	if j.ConfigurationCutover == nil {
		return nil
	}
	if j.PendingStep != FilesActivated || j.OperationID == "" {
		return errors.New("CONFIGURATION_CUTOVER_PHASE_INVALID")
	}
	raw, err := j.targetEnvironment(reg)
	if err != nil {
		return err
	}
	base, err := reg.Dir(j.InstanceID)
	if err != nil {
		return err
	}
	if j.ConfigurationCutover.SourceEnvSHA256 == j.ConfigurationCutover.TargetEnvSHA256 {
		return nil
	}
	return atomicRuntimeFile(filepath.Join(base, "config", "deployment.env"), raw, 0600)
}

func (j DurableJournal) verifyTargetConfiguration(reg instances.Registry) error {
	if j.ConfigurationCutover == nil {
		return nil
	}
	inst, err := reg.Read(j.InstanceID)
	if err != nil {
		return err
	}
	if inst.Configuration == nil || (*inst.Configuration != j.ConfigurationCutover.Source && *inst.Configuration != j.ConfigurationCutover.Target) {
		return errors.New("APPLIED_CONFIGURATION_CHANGED_DURING_CUTOVER")
	}
	// The committed instance record is intentionally still source until the
	// final commit. Read actual launch inputs independently at this boundary.
	inst.Configuration = nil
	config, err := reg.DeploymentConfiguration(inst)
	if err != nil {
		return err
	}
	if config != j.ConfigurationCutover.Target {
		return errors.New("TARGET_CONFIGURATION_NOT_ACTIVE")
	}
	base, err := reg.Dir(j.InstanceID)
	if err != nil {
		return err
	}
	raw, err := hostpath.SafeFile(filepath.Join(base, "config", "deployment.env"))
	if err != nil {
		return err
	}
	if hashBytes(raw) != j.ConfigurationCutover.TargetEnvSHA256 {
		return errors.New("TARGET_DEPLOYMENT_ENV_CHANGED")
	}
	return nil
}

// Verify the actual Core's durable edition using the already pinned daemon
// and container. During cutover the registry still points at the source.
func verifyCoreConfiguration(ctx context.Context, cli engine.Client, snap engine.Snapshot, artifact string, config instances.SystemConfiguration, expected *deployment.EditionDeployment, allowCompleted bool) error {
	if config.Edition == "" {
		return nil
	}
	core, err := service(snap, "nelvi-core")
	if err != nil {
		return err
	}
	live, err := deployment.ReadContainerEdition(ctx, cli, core.ID, artifact)
	if err != nil {
		return err
	}
	if live.Edition != config.Edition || live.AdminWorkspace != config.AdminWorkspace {
		return errors.New("CORE_APPLIED_EDITION_MISMATCH")
	}
	if expected == nil {
		if live.Deployment != nil {
			return errors.New("UNEXPECTED_EDITION_DEPLOYMENT")
		}
		return nil
	}
	if live.Deployment == nil && allowCompleted {
		st, e := deployment.ReadContainerStatus(ctx, cli, core.ID, artifact)
		if e == nil && st.OperationID == expected.OperationID && st.Phase == "completed" {
			return nil
		}
	}
	if live.Deployment == nil || *live.Deployment != *expected {
		return errors.New("CORE_EDITION_DEPLOYMENT_AUTHORITY_CHANGED")
	}
	return nil
}

// verifyAppliedConfiguration is the common configuration gate for initial
// activation, update cutover and an already-current instance. The caller has
// already established the snapshot's ownership and release authority.
func verifyAppliedConfiguration(ctx context.Context, cli engine.Client, snap engine.Snapshot, artifact string, config instances.SystemConfiguration, expected *deployment.EditionDeployment, allowCompleted bool) error {
	if daemon, err := cli.Daemon(ctx); err != nil || daemon != snap.DaemonID {
		return errors.New("CONFIGURATION_READINESS_DAEMON_CHANGED")
	}
	core, err := service(snap, "nelvi-core")
	if err != nil {
		return err
	}
	if !core.Running {
		return errors.New("CORE_STOPPED")
	}
	if active, err := cli.Run(ctx, "exec", core.ID, "cat", "/nelvi/instance/runtime/active-release"); err != nil || active != artifact {
		return errors.New("CORE_ACTIVE_RELEASE_MISMATCH")
	}
	if err := VerifyComponentServiceProfile(snap, config.ComposeEnabled); err != nil {
		return err
	}
	if err := VerifyWorkspacePortTopology(ctx, cli, config, snap); err != nil {
		return err
	}
	if err := verifyCoreConfiguration(ctx, cli, snap, artifact, config, expected, allowCompleted); err != nil {
		return err
	}
	controller, err := service(snap, "nelvi-service-controller")
	if err != nil {
		return err
	}
	if err = VerifyTerminalController(ctx, cli, controller.ID, snap.Instance, artifact, config.TerminalRuntimeDisabled); err != nil {
		return err
	}
	if config.NativeRuntimeDisabled {
		return VerifyNativeControllerDisabled(ctx, cli, controller.ID)
	}
	return nil
}

// VerifyQuiescentConfiguration applies the same configuration gate outside a
// maintenance transaction. Initial installation and same-release no-op must
// both prove the actual edition, component selection and frontend identity.
func VerifyQuiescentConfiguration(ctx context.Context, cli engine.Client, snap engine.Snapshot, meta Manifest, config instances.SystemConfiguration) error {
	artifact := meta.artifactRef()
	if err := verifyAppliedConfiguration(ctx, cli, snap, artifact, config, nil, false); err != nil {
		return err
	}
	return verifyDeploymentAccess(ctx, cli, snap, meta, &config, !config.NativeRuntimeDisabled)
}

// The runtime access gate is shared by initial activation, update cutover and
// an unchanged deployment. Maintenance phase and edition intent remain the
// responsibility of the existing entry-specific journal.
func verifyDeploymentAccess(ctx context.Context, cli engine.Client, snap engine.Snapshot, meta Manifest, config *instances.SystemConfiguration, nativeEnabled bool) error {
	if daemon, err := cli.Daemon(ctx); err != nil || daemon != snap.DaemonID {
		return errors.New("CONFIGURATION_READINESS_DAEMON_CHANGED")
	}
	if nativeEnabled {
		controller, err := service(snap, "nelvi-service-controller")
		if err != nil {
			return err
		}
		if _, err = cli.Run(ctx, "exec", controller.ID, "wget", "-q", "-O", "/dev/null", "http://127.0.0.1:8091/native-registeredz"); err != nil {
			return fmt.Errorf("NATIVE_V2_CONTROLLER_NOT_READY: %w", err)
		}
	}
	front, err := service(snap, "nelvi-frontend")
	if err != nil {
		return err
	}
	if err = VerifyFrontendRelease(ctx, cli, front.ID, meta.artifactRef(), meta); err != nil {
		return err
	}
	if config != nil {
		return VerifyPublishedWorkspace(ctx, *config)
	}
	return nil
}
