package update

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
)

// BatchApply prepares and verifies every selected release before announcing
// maintenance, then uses the existing Go update driver for offline cutover.
// A single host release is shared only by instances with the same Core arch.
func BatchApply(ctx context.Context, reg instances.Registry, cli engine.Client, ids []string, target, sourceRoot, distribution string, report func(string)) ([]UpdateResult, error) {
	return BatchApplyMode(ctx, reg, cli, ids, target, sourceRoot, distribution, "", report)
}

func BatchApplyMode(ctx context.Context, reg instances.Registry, cli engine.Client, ids []string, target, sourceRoot, distribution, requestedMode string, report func(string)) ([]UpdateResult, error) {
	return BatchApplyConfiguration(ctx, reg, cli, ids, target, sourceRoot, distribution, requestedMode, "", 0, report)
}

// The same batch and journal own edition changes alongside a release update.
func BatchApplyConfiguration(ctx context.Context, reg instances.Registry, cli engine.Client, ids []string, target, sourceRoot, distribution, requestedMode, requestedEdition string, requestedConsumerPort int, report func(string)) ([]UpdateResult, error) {
	return BatchApplySettings(ctx, reg, cli, ids, target, sourceRoot, distribution, requestedMode, ConfigurationChanges{Edition: requestedEdition, ConsumerPort: requestedConsumerPort}, report)
}

// ConfigurationChanges carries only explicit operator overrides. Zero ports and
// an empty origin preserve the applied configuration (or allocate on edition change).
type ConfigurationChanges struct {
	Edition, Origin, ComposeMode, NativeMode, TerminalMode string
	WorkspacePort, ConsumerPort, ComposePort               int
}

func BatchApplySettings(ctx context.Context, reg instances.Registry, cli engine.Client, ids []string, target, sourceRoot, distribution, requestedMode string, changes ConfigurationChanges, report func(string)) (_ []UpdateResult, retErr error) {
	requestedEdition, requestedConsumerPort := changes.Edition, changes.ConsumerPort
	if (changes.Origin != "" || changes.WorkspacePort != 0 || changes.ComposePort != 0 || changes.ComposeMode != "") && len(ids) != 1 {
		return nil, errors.New("NETWORK_CONFIGURATION_REQUIRES_SINGLE_INSTANCE")
	}

	if requestedEdition != "" {
		canonical, err := instances.NormalizeEdition(requestedEdition)
		if err != nil {
			return nil, err
		}
		requestedEdition = canonical
	}
	if requestedConsumerPort != 0 && (requestedEdition == "basic" || len(ids) != 1) {
		return nil, errors.New("CONSUMER_PORT_REQUIRES_SINGLE_ENTERPRISE_INSTANCE")
	}

	if len(ids) == 0 || sourceRoot == "" || target == "" {
		return nil, errors.New("UPDATE_REQUIRES_SELECTED_INSTANCES_AND_SOURCE")
	}
	if _, err := ResolveBuildMode(requestedMode); err != nil {
		return nil, err
	}
	if report == nil {
		report = func(string) {}
	}
	recovered, takeovers, err := recoverBatch(ctx, reg, cli, ids, target, report)
	if err != nil {
		return recovered, err
	}
	results := append([]UpdateResult(nil), recovered...)
	type selected struct {
		id, from                        string
		instance                        instances.Instance
		target, mode, root, manifestSHA string
		controllerImageID               string
		terminalImageID                 string
		nativeRuntimeImageID            string
		nativeV2Prepared                *NativeV2Candidates
		outerPrepared                   *preparedDinDOuter
		docker                          engine.Client
		daemon                          string
		managed                         bool
		snapshot                        engine.Snapshot
		desired                         *instances.SystemConfiguration
		configuration                   instances.SystemConfiguration
		preparationStarted              bool
		takeover                        *DurableJournal
	}
	chosen := make([]selected, 0, len(ids))
	sealed := map[string]bool{}
	defer func() {
		for _, inst := range chosen {
			if inst.preparationStarted && !sealed[inst.id] {
				retErr = errors.Join(retErr, cleanupNativePreparation(ctx, reg, inst.docker, inst.id))
			}
		}
	}()

	seen := make(map[string]bool, len(ids))
	arch := ""
	reservedPorts := []int{}
	for _, id := range ids {
		if seen[id] {
			return results, fmt.Errorf("INSTANZ_DOPPELT: %s", id)
		}
		seen[id] = true
		inst, e := reg.Read(id)
		if e != nil {
			return results, e
		}
		instanceDocker, e := cli.ForInstance(ctx, reg.Home, inst)
		if e != nil {
			return results, fmt.Errorf("DIND_ENGINE_%s: %w", id, e)
		}
		daemon, e := instanceDocker.Daemon(ctx)
		if e != nil {
			return results, fmt.Errorf("DOCKER_DAEMON_%s: %w", id, e)
		}
		if e = RecoverSourceCompiler(ctx, reg.Home, instanceDocker); e != nil {
			return results, fmt.Errorf("SOURCE_COMPILER_RECOVERY_%s: %w", id, e)
		}
		if inst.Status != "running" || inst.ActiveRelease == nil || inst.Legacy != nil {
			return results, fmt.Errorf("INSTANZ_NICHT_IM_GO_HOSTPFAD: %s", id)
		}
		configuration, e := reg.DeploymentConfiguration(inst)
		if e != nil {
			return results, fmt.Errorf("SYSTEM_CONFIGURATION_%s: %w", id, e)
		}
		if distribution == "" {
			distribution = configuration.Distribution
		}
		if distribution != configuration.Distribution {
			return results, fmt.Errorf("UPDATE_DISTRIBUTION_CHANGE_NOT_SUPPORTED: %s", id)
		}
		takeover := takeovers[id]
		if locked, e := reg.Locked(id); e != nil || (locked && takeover == nil) {
			return results, fmt.Errorf("UPDATE_ODER_RECOVERY_BEREITS_AKTIV: %s: %v", id, e)
		}
		if e = recoverNativePreparation(ctx, reg, instanceDocker, id); e != nil {
			return results, e
		}
		newer, e := IsNewerRelease(target, *inst.ActiveRelease)
		if e != nil || (!newer && target != hostpath.ProductVersion(*inst.ActiveRelease)) {
			return results, fmt.Errorf("KEIN_NEUERES_RELEASE_FUER_%s: %s → %s", id, *inst.ActiveRelease, target)
		}
		source, e := VerifyRelease(reg.Home, *inst.ActiveRelease)
		if e != nil {
			return results, fmt.Errorf("AKTUELLES_RELEASE_NICHT_VERIFIZIERT_%s: %w", id, e)
		}
		if e = VerifyDistribution(reg.Home, *inst.ActiveRelease, configuration.Distribution); e != nil {
			return results, e
		}
		currentMode, e := ResolveBuildMode(source.BuildMode)
		if e != nil {
			return results, e
		}
		if inst.BuildMode != "" && inst.BuildMode != currentMode {
			return results, fmt.Errorf("INSTANCE_BUILD_MODE_MISMATCH: %s", id)
		}
		mode := requestedMode
		if mode == "" {
			mode = currentMode
		}
		_, e = ValidateSourceBuildSelection(sourceRoot, target, mode)
		if e != nil {
			return results, e
		}
		artifact, e := ReleaseArtifact(target, mode)
		if e != nil {
			return results, e
		}
		var desired *instances.SystemConfiguration
		next := configuration
		sourceVerified := false
		if requestedEdition != "" && requestedEdition != configuration.Edition {
			if configuration.Edition == "" {
				return results, errors.New("EDITION_CONFIGURATION_NOT_EXPLICIT")
			}
			observed, e := ObserveConfiguration(ctx, reg, instanceDocker, id, requestedEdition)
			if e != nil {
				return results, e
			}
			if !observed.EditionEligible {
				return results, errors.New(observed.Blocker)
			}
			sourceVerified = true
			next.Edition = requestedEdition
			next.AdminWorkspace = requestedEdition == "enterprise"
			if !next.AdminWorkspace {
				next.ConsumerPort = 0
			}
		}
		if changes.Origin != "" {
			next.PublicOrigin = strings.TrimRight(changes.Origin, "/")
		}
		if err := instances.ValidateWorkspaceOrigin(next.PublicOrigin, next.Edition); err != nil {
			return results, err
		}
		origin, _ := url.Parse(next.PublicOrigin)
		if origin.Scheme == "http" {
			originPort, _ := strconv.Atoi(origin.Port())
			if changes.WorkspacePort != 0 {
				if changes.Origin != "" && changes.WorkspacePort != originPort {
					return results, errors.New("WORKSPACE_ORIGIN_PORT_MISMATCH")
				}
				originPort = changes.WorkspacePort
				origin.Host = net.JoinHostPort(origin.Hostname(), strconv.Itoa(originPort))
				next.PublicOrigin = origin.String()
			}
			next.WorkspacePort = originPort
		} else if changes.WorkspacePort != 0 {
			next.WorkspacePort = changes.WorkspacePort
		}
		next, e = next.WithComponentModes(instances.ComponentModes{Compose: changes.ComposeMode, Native: changes.NativeMode, Terminal: changes.TerminalMode})
		if e != nil {
			return results, e
		}

		if changes.ComposePort != 0 {
			if !next.ComposeEnabled {
				return results, errors.New("COMPOSE_PORT_REQUIRES_ENABLED_COMPOSE")
			}
			next.ComposePort = changes.ComposePort
		}
		if requestedConsumerPort != 0 {
			if !next.AdminWorkspace {
				return results, errors.New("CONSUMER_PORT_REQUIRES_ENTERPRISE")
			}
			next.ConsumerPort = requestedConsumerPort
		}
		// A probe may reuse only this instance's owned ports; the source
		// topology is verified before any changed configuration is admitted.
		owned := []int{}
		for _, p := range configuration.OuterPublications() {
			owned = append(owned, p.HostPort)
		}
		others, e := reg.ReservedHostPorts(id)
		if e != nil {
			return results, e
		}
		skip, e := next.ReserveHostPorts(others, owned)
		if e != nil {
			return results, e
		}
		next, e = next.ResolveHostPorts(owned, append(skip, reservedPorts...))
		if e != nil {
			return results, e
		}
		for _, p := range next.OuterPublications() {
			reservedPorts = append(reservedPorts, p.HostPort)
		}

		if next != configuration {
			if configuration.Edition == "" || inst.Configuration == nil {
				return results, errors.New("CONFIGURATION_NOT_EXPLICIT")
			}
			// Verify ownership/topology before reusing a currently bound port.
			if !sourceVerified {
				snap, e := instanceDocker.SnapshotProject(ctx, reg.Home, inst)
				if e != nil {
					return results, e
				}
				if snap.DaemonID != daemon {
					return results, errors.New("DOCKER_ENGINE_CHANGED")
				}
				if e = VerifyWorkspacePortTopology(ctx, instanceDocker, configuration, snap); e != nil {
					return results, e
				}
			}

			desired = &next
		}
		if takeover != nil && desired != nil {
			return results, fmt.Errorf("UPDATE_TAKEOVER_WITHOUT_CONFIGURATION_CHANGE: %s: repeat without changing settings and apply them afterwards", id)
		}
		if artifact == *inst.ActiveRelease && desired == nil {
			if e = source.CheckSourceSelection(sourceRoot, mode); e != nil {
				return results, e
			}
			if e = verifyAlreadyUpdated(ctx, reg, instanceDocker, id, artifact); e != nil {
				return results, fmt.Errorf("UPDATE_CURRENT_RELEASE_UNVERIFIED_%s: %w", id, e)
			}
			if !recoveryIncluded(recovered, id, artifact) {
				result := UpdateResult{Schema: "nelvi.host-update-result/v1", Instance: id, From: artifact, To: artifact, Phase: Committed, AlreadyCurrent: true}
				if e = CleanupAppliedRuntime(ctx, reg, instanceDocker, id, daemon, artifact); e != nil {
					result.RetentionWarning = e.Error()
					report(fmt.Sprintf("%s: Release cleanup incomplete: %s", id, result.RetentionWarning))
				}
				results = append(results, result)
			}
			report("NELVI_UPDATE_PHASE|" + id + "|" + string(Committed))
			report(fmt.Sprintf("%s: Update abgeschlossen (%s)", id, artifact))
			continue
		}
		if arch == "" {
			arch = source.Architecture
		} else if arch != source.Architecture {
			return results, errors.New("AUSGEWAEHLTE_INSTANZEN_HABEN_UNTERSCHIEDLICHE_ARCHITEKTUREN")
		}
		snapshot, e := instanceDocker.SnapshotProject(ctx, reg.Home, inst)
		if e != nil {
			return results, e
		}
		if e = VerifyComponentServiceProfile(snapshot, configuration.ComposeEnabled); e != nil {
			return results, e
		}
		chosen = append(chosen, selected{takeover: takeover, instance: inst, target: artifact, mode: mode, id: id, from: *inst.ActiveRelease, docker: instanceDocker, daemon: daemon, snapshot: snapshot, desired: desired, configuration: next})
	}
	if len(chosen) == 0 {
		return results, nil
	}
	// All artifact preparation must finish before any new maintenance window is
	// scheduled. A pre-existing window is never silently cancelled or replaced.
	for _, inst := range chosen {
		report("NELVI_UPDATE_STEP_START|" + inst.id + "|" + string(BuiltVerified))
	}
	report("Unveränderliches Release und Deployment-Artefakte vorbereiten")
	type preparedVariant struct {
		root, sha string
		manifest  Manifest
	}
	prepared := map[string]preparedVariant{}
	for i := range chosen {
		inst := &chosen[i]
		v, ok := prepared[inst.target]
		if !ok {
			root, manifest, sha, e := PrepareDeploymentRelease(ctx, reg.Home, inst.target, sourceRoot, inst.mode, arch, distribution, func(ctx context.Context) error {
				_, err := BuildSourceForInstance(ctx, sourceRoot, reg.Home, target, arch, cli, inst.instance, distribution, inst.mode)
				return err
			})
			if e != nil {
				return results, e
			}
			v = preparedVariant{root, sha, manifest}
			prepared[inst.target] = v
		}
		// Even reused artifacts must satisfy this instance's target selection.
		if e := VerifyComponentArtifacts(v.manifest, inst.configuration); e != nil {
			return results, e
		}
		inst.root, inst.manifestSHA = v.root, v.sha
		inst.docker.WorkDir = v.root
	}
	// Preflight every selected instance before any new build starts. The actual
	// per-instance preparation uses the same path as an individual update.
	for i := range chosen {
		inst := &chosen[i]
		managed, e := planUpdateImagePreparation(ctx, inst.docker, inst.snapshot, inst.root, inst.target)
		if e != nil {
			return results, e
		}
		inst.managed = managed
	}
	for i := range chosen {
		inst := &chosen[i]
		inst.preparationStarted = true
		report("NELVI_UPDATE_STEP_START|" + inst.id + "|" + string(BuiltVerified))
		images, e := prepareUpdateImages(ctx, reg, inst.docker, inst.instance, inst.snapshot, inst.root, inst.target, arch, inst.daemon, inst.configuration, inst.managed, inst.desired != nil, func(message string) {
			report(inst.id + ": " + message)
		})
		if e != nil {
			return results, fmt.Errorf("UPDATE_IMAGE_PREPARATION_%s: %w", inst.id, e)
		}
		inst.controllerImageID, inst.terminalImageID, inst.nativeRuntimeImageID = images.controller, images.terminal, images.nativeBase
		inst.nativeV2Prepared, inst.outerPrepared = images.native, images.outer
	}
	// Verify the exact bytes and daemon-specific image IDs after all builds,
	// before even the first Core maintenance request is sent.
	for _, inst := range chosen {
		if _, _, digest, e := DeploymentRelease(reg.Home, inst.target); e != nil || digest != inst.manifestSHA {
			return results, errors.New("UPDATE_PINNED_RELEASE_MANIFEST_CHANGED")
		}
		if e := verifyPreparedOuter(ctx, inst.docker, inst.id, inst.target, *inst.outerPrepared); e != nil {
			return results, e
		}
		j := DurableJournal{InstanceID: inst.id, EngineID: inst.daemon, TargetRelease: inst.target, ControllerImageID: inst.controllerImageID, ControllerArtifact: true, TerminalImageID: inst.terminalImageID, NativeRuntimeImageID: inst.nativeRuntimeImageID, NativeV2Candidates: inst.nativeV2Prepared}
		if e := verifyPreparedReleaseImages(ctx, inst.docker, j, arch, inst.configuration.NativeRuntimeDisabled); e != nil {
			return results, e
		}
	}
	// Seal each prepared instance before any new maintenance RPC. The normal
	// transaction driver schedules with the durable intent's exact time window.
	type planned struct {
		host  LiveUpdate
		store JournalStore
	}
	plans := make([]planned, 0, len(chosen))
	journals := make([]DurableJournal, 0, len(chosen))
	for _, inst := range chosen {
		report("NELVI_UPDATE_STEP_START|" + inst.id + "|" + string(BuiltVerified))
		host := LiveUpdate{Registry: reg, Docker: inst.docker, nativeV2Prepared: inst.nativeV2Prepared, outerPrepared: inst.outerPrepared, desiredConfiguration: inst.desired, takeover: inst.takeover, releaseManifestSHA: inst.manifestSHA, Progress: func(id string, phase Phase) { report("NELVI_UPDATE_PHASE|" + id + "|" + string(phase)) }, PhaseStarted: func(id string, phase Phase) { report("NELVI_UPDATE_STEP_START|" + id + "|" + string(phase)) }}
		j, e := host.planUpdate(ctx, inst.id, inst.target, inst.daemon, inst.controllerImageID, inst.terminalImageID, inst.nativeRuntimeImageID, inst.root)
		if e != nil {
			return results, fmt.Errorf("UPDATE_PLAN_%s: %w", inst.id, e)
		}
		plans = append(plans, planned{host, JournalStore{Registry: reg, InstanceID: inst.id}})
		journals = append(journals, j)
	}
	for i, p := range plans {
		var e error
		if old := p.host.takeover; old != nil {
			e = p.store.Supersede(*old, journals[i])
		} else {
			e = p.store.Create(journals[i])
		}
		if e != nil {
			return results, fmt.Errorf("UPDATE_JOURNAL_%s: %w", p.store.InstanceID, e)
		}
		sealed[p.store.InstanceID] = true
	}
	for _, p := range plans {
		res, e := p.host.execute(ctx, p.store)
		if e != nil {
			return results, fmt.Errorf("UPDATE_FEHLGESCHLAGEN_%s: %w", p.store.InstanceID, e)
		}
		results = append(results, res)
		report(fmt.Sprintf("%s: Update abgeschlossen (%s)", p.store.InstanceID, res.To))
		if res.RetentionWarning != "" {
			report(fmt.Sprintf("%s: Release cleanup incomplete: %s", p.store.InstanceID, res.RetentionWarning))
		}
	}
	return results, nil
}

// ParseInstanceIDs consumes the explicitly selected instance IDs without ever
// interpolating them into a shell command.
func ParseInstanceIDs(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("NO_INSTANCES_SELECTED")
	}
	ids := strings.Split(raw, ",")
	for _, id := range ids {
		if id == "" || strings.TrimSpace(id) != id {
			return nil, errors.New("INVALID_INSTANCE_SELECTION")
		}
	}
	return ids, nil
}
