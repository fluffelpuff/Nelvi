package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"nelvi.host/internal/backup"
	"nelvi.host/internal/deployment"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	hostinstall "nelvi.host/internal/install"
	"nelvi.host/internal/instances"
	"nelvi.host/internal/services"
	"nelvi.host/internal/update"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

type Request struct {
	Name               string
	ID                 string
	Action             string
	Instance           string
	Instances          []string
	Home               string
	Target             string
	Core               string
	Frontend           string
	SourceRoot         string
	RegistryOutput     string
	PublishPrefix      string
	EnvFile            string
	Organization       string
	Origin             string
	Compose            bool
	ComposeMode        string
	NativeMode         string
	TerminalMode       string
	Distribution       string
	BuildMode          string
	Edition            string
	WorkspacePort      int
	ConsumerPort       int
	ComposePort        int
	Architecture       string
	BackupDir          string
	Context            string
	ExpectedDaemon     string
	Confirm            bool
	AdoptExisting      bool
	JSON               bool
	Plain              bool
	Lang               string
	Progress           func(string)
	AdminDuringInstall bool
	// ReplaceUnfinished is set only after the TUI has shown what gets removed.
	ReplaceUnfinished bool
	// Replace permits a restore to delete the existing instance of that name.
	Replace          bool
	AdminUsername    string
	AdminDisplayName string
	AdminPassword    string
}
type Result struct {
	Schema string `json:"schema"`
	Code   string `json:"code"`
	Status string `json:"status"`
	Data   any    `json:"data,omitempty"`
}
type Registry struct{}

func Parse(args []string) (Request, error) {
	r := Request{Lang: "en"}
	position := []string{}
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--version" || a == "--help" {
			position = append(position, a)
			continue
		}
		if a == "--json" {
			r.JSON = true
			continue
		}
		if a == "--plain" || a == "--no-tui" {
			r.Plain = true
			continue
		}
		if a == "--confirm" {
			r.Confirm = true
			continue
		}
		if a == "--compose" {
			r.Compose = true
			continue
		}
		if a == "--replace" {
			r.Replace = true
			continue
		}
		if a == "--adopt-existing" {
			r.AdoptExisting = true
			continue
		}
		if strings.HasPrefix(a, "--") {
			p := strings.TrimPrefix(a, "--")
			var key, val string
			if strings.Contains(p, "=") {
				chunks := strings.SplitN(p, "=", 2)
				key, val = chunks[0], chunks[1]
			} else {
				key = p
				if i+1 >= len(args) {
					return r, fmt.Errorf("missing value for --%s", key)
				}
				i++
				val = args[i]
			}
			if val == "" || strings.ContainsAny(val, "\x00\r\n") || seen[key] {
				return r, fmt.Errorf("invalid or repeated option --%s", key)
			}
			seen[key] = true
			switch key {
			case "organization":
				r.Organization = val
			case "origin":
				r.Origin = val
			case "instance":
				r.Instance = val
			case "instances":
				ids, err := update.ParseInstanceIDs(val)
				if err != nil {
					return r, err
				}
				r.Instances = ids
			case "id":
				r.ID = val
			case "home":
				r.Home = val
			case "release", "to":
				r.Target = val
			case "core":
				r.Core = val
			case "frontend":
				r.Frontend = val
			case "source-root":
				r.SourceRoot = val
			case "output":
				r.RegistryOutput = val
			case "publish-prefix":
				r.PublishPrefix = val
			case "env-file":
				r.EnvFile = val
			case "distribution":
				r.Distribution = val
			case "edition":
				edition, err := instances.NormalizeEdition(val)
				if err != nil {
					return r, err
				}
				r.Edition = edition
			case "native-mode":
				if val != "on" && val != "off" {
					return r, errors.New("INVALID_NATIVE_MODE")
				}
				r.NativeMode = val
			case "terminal-mode":
				if val != "on" && val != "off" {
					return r, errors.New("INVALID_TERMINAL_MODE")
				}
				r.TerminalMode = val
			case "compose-mode":
				if val != "on" && val != "off" {
					return r, errors.New("INVALID_COMPOSE_MODE")
				}
				r.ComposeMode = val
			case "workspace-port", "consumer-port", "compose-port":
				port, err := strconv.Atoi(val)
				if err != nil || port < 1 || port > 65535 {
					return r, fmt.Errorf("INVALID_HOST_PORT: --%s", key)
				}
				switch key {
				case "workspace-port":
					r.WorkspacePort = port
				case "consumer-port":
					r.ConsumerPort = port
				case "compose-port":
					r.ComposePort = port
				}
			case "build-mode":
				if _, err := update.ResolveBuildMode(val); err != nil {
					return r, err
				}
				r.BuildMode = val
			case "arch":
				r.Architecture = val
			case "backup-dir":
				r.BackupDir = val
			case "docker-context":
				r.Context = val
			case "expected-daemon":
				r.ExpectedDaemon = val
			case "lang":
				if val != "de" && val != "en" {
					return r, fmt.Errorf("unsupported language")
				}
				r.Lang = val
			default:
				return r, fmt.Errorf("unsupported flag --%s", key)
			}
		} else {
			position = append(position, a)
		}
	}
	if len(position) > 2 {
		return r, errors.New("too many command arguments")
	}
	if len(position) > 0 {
		r.Name = position[0]
	}
	if len(position) > 1 {
		r.Action = position[1]
	}
	return r, nil
}
func backupOptions(r Request) (backup.InstanceOptions, error) {
	root := r.SourceRoot
	if root == "" {
		executable, err := os.Executable()
		if err != nil {
			return backup.InstanceOptions{}, err
		}
		root = filepath.Dir(filepath.Dir(executable))
	}
	return backup.InstanceOptions{Root: root, Context: r.Context, Progress: r.Progress}, nil
}

func errResult(code string, e error) (Result, error) {
	return Result{Schema: "nelvi.host-cli-result/v1", Code: code, Status: "blocked", Data: map[string]string{"message": e.Error()}}, e
}
func ok(data any) (Result, error) {
	return Result{Schema: "nelvi.host-cli-result/v1", Code: "OK", Status: "completed", Data: data}, nil
}
func (Registry) Execute(ctx context.Context, r Request) (Result, error) {
	if r.Name == "update" && r.Action == "" {
		r.Name, r.Action = "upgrades", "batch"
	}
	batch := r.Name == "upgrades" && r.Action == "batch"
	if r.NativeMode != "" && ((!batch && r.Name != "install") || (r.NativeMode != "on" && r.NativeMode != "off")) {
		return errResult("INVALID_ARGUMENTS", errors.New("native-mode requires install or update and on or off"))
	}
	if r.TerminalMode != "" && ((!batch && r.Name != "install") || (r.TerminalMode != "on" && r.TerminalMode != "off")) {
		return errResult("INVALID_ARGUMENTS", errors.New("terminal-mode requires install or update and on or off"))
	}
	if r.ComposeMode != "" && (!batch || r.Compose || (r.ComposeMode != "on" && r.ComposeMode != "off")) {
		return errResult("INVALID_ARGUMENTS", errors.New("compose-mode requires update and on or off"))
	}
	if ((r.WorkspacePort != 0 || r.ConsumerPort != 0 || r.ComposePort != 0) && !batch || (r.Edition != "" && !(r.Name == "upgrades" && (r.Action == "configuration" || r.Action == "batch")))) && r.Name != "install" {
		return errResult("INVALID_ARGUMENTS", errors.New("edition or host port change is not supported by this operation"))
	}
	if r.Name != "install" && ((r.Origin != "" && !batch) || r.Organization != "" || (r.Compose && !(r.Name == "releases" && r.Action == "build-registry-images"))) {
		return errResult("INVALID_ARGUMENTS", errors.New("organization, origin and Compose configuration cannot be applied by this operation"))
	}
	if r.BuildMode != "" {
		if _, err := update.ResolveBuildMode(r.BuildMode); err != nil {
			return errResult("INVALID_ARGUMENTS", err)
		}
		if !(r.Name == "install" || (r.Name == "update" && r.Action == "") || (r.Name == "upgrades" && (r.Action == "batch" || r.Action == "build-source" || r.Action == "apply" || r.Action == "plan")) || (r.Name == "releases" && (r.Action == "build-source" || r.Action == "verify" || r.Action == "build-registry-images"))) {
			return errResult("INVALID_ARGUMENTS", errors.New("build-mode is not supported by this operation"))
		}
	}
	if r.Replace && (r.Name != "instances" || r.Action != "restore") {
		return errResult("INVALID_ARGUMENTS", errors.New("replace requires instances restore"))
	}
	if r.Name == "version" || r.Name == "--version" {
		return ok(map[string]string{"version": Version, "manager": "go-host"})
	}
	if r.Name == "help" || r.Name == "--help" {
		return ok(Help())
	}
	home, err := hostpath.Home(r.Home)
	if err != nil {
		return errResult("INVALID_HOST_PATH", err)
	}
	reg := instances.Registry{Home: home}
	cli := engine.Client{Context: r.Context}
	if r.Confirm && ((r.Name == "runtime" && (r.Action == "prepare-native" || r.Action == "prepare-native-v2-images" || r.Action == "prepare-native-v2-topology" || r.Action == "start" || r.Action == "stop" || r.Action == "resume")) || (r.Name == "install" && hostpath.ValidateID(r.Instance) == nil && r.Organization != "" && r.Origin != "") || (r.Name == "upgrades" && (r.Action == "batch" || r.Action == "apply" || r.Action == "resume" || r.Action == "build-source")) || (r.Name == "releases" && (r.Action == "build-source" || r.Action == "stage" || r.Action == "build-registry-images")) || (r.Name == "instances" && r.Action == "init" && r.Instance == "" && hostpath.ValidateID(r.ID) == nil) || (r.Name == "instances" && r.Action == "discard" && hostpath.ValidateID(r.Instance) == nil) || (r.Name == "instances" && (r.Action == "backup" || r.Action == "restore"))) {
		lockedCtx, unlock, e := update.LockReleaseLifecycleContext(ctx, home)
		if e != nil {
			return errResult("RELEASE_LIFECYCLE_BUSY", e)
		}
		defer unlock()
		ctx = lockedCtx
	}
	switch r.Name {
	case "update-nexa":
		root := r.SourceRoot
		if root == "" {
			executable, e := os.Executable()
			if e != nil {
				return errResult("SOURCE_ROOT_UNKNOWN", e)
			}
			root = filepath.Dir(filepath.Dir(executable))
		}
		architecture := r.Architecture
		if architecture == "" {
			architecture = runtime.GOARCH
		}
		v, e := update.UpdateNexa(ctx, root, home, architecture, r.Context)
		if e != nil {
			return errResult("NEXA_UPDATE_FAILED", e)
		}
		return ok(v)
	case "install":
		if !r.Confirm || r.Instance == "" || r.Organization == "" || r.Origin == "" {
			return errResult("INVALID_ARGUMENTS", errors.New("install requires --instance, --organization, --origin and --confirm"))
		}
		root := r.SourceRoot
		if root == "" {
			executable, e := os.Executable()
			if e != nil {
				return errResult("SOURCE_ROOT_UNKNOWN", e)
			}
			root = filepath.Dir(filepath.Dir(executable))
		}
		release := r.Target
		if release == "" {
			release = Version
		}
		var initialAdmin *hostinstall.InitialAdmin
		if r.AdminDuringInstall {
			initialAdmin = &hostinstall.InitialAdmin{Username: r.AdminUsername, DisplayName: r.AdminDisplayName, Password: r.AdminPassword}
		}
		v, e := hostinstall.InstallInstance(ctx, reg, hostinstall.DinDOptions{Instance: r.Instance, Organization: r.Organization, Origin: r.Origin, Compose: r.Compose, NativeRuntimeDisabled: r.NativeMode != "on", TerminalRuntimeDisabled: r.TerminalMode == "off", ReplaceUnfinished: r.ReplaceUnfinished, Root: root, Release: release, BuildMode: r.BuildMode, Edition: r.Edition, WorkspacePort: r.WorkspacePort, ConsumerPort: r.ConsumerPort, ComposePort: r.ComposePort, Context: r.Context, Progress: r.Progress, Admin: initialAdmin})
		if e != nil {
			return errResult("INSTALL_FAILED", e)
		}
		return ok(v)
	case "instances":
		switch r.Action {
		case "backup":
			if !r.Confirm || r.Instance == "" || r.BackupDir == "" {
				return errResult("INVALID_ARGUMENTS", errors.New("instances backup requires --instance, --backup-dir and --confirm"))
			}
			options, err := backupOptions(r)
			if err != nil {
				return errResult("SOURCE_ROOT_UNKNOWN", err)
			}
			v, err := backup.BackupInstance(ctx, reg, r.Instance, r.BackupDir, options)
			if err != nil {
				return errResult("INSTANCE_BACKUP_FAILED", err)
			}
			return ok(v)
		case "backup-verify":
			if r.BackupDir == "" {
				return errResult("INVALID_ARGUMENTS", errors.New("instances backup-verify requires --backup-dir"))
			}
			v, err := backup.VerifyInstanceBackup(r.BackupDir)
			if err != nil {
				return errResult("BACKUP_NOT_VERIFIED", err)
			}
			return ok(v)
		case "restore":
			if !r.Confirm || r.BackupDir == "" || r.Instance != "" {
				return errResult("INVALID_ARGUMENTS", errors.New("instances restore requires --backup-dir and --confirm; the instance name comes from the backup"))
			}
			options, err := backupOptions(r)
			if err != nil {
				return errResult("SOURCE_ROOT_UNKNOWN", err)
			}
			v, err := backup.RestoreInstance(ctx, reg, r.BackupDir, r.Replace, options)
			if err != nil {
				return errResult("INSTANCE_RESTORE_FAILED", err)
			}
			return ok(v)
		case "discard":
			if !r.Confirm || r.Instance == "" || r.ID != "" {
				return errResult("INVALID_ARGUMENTS", errors.New("instances discard requires --instance and --confirm"))
			}
			if err := hostinstall.DiscardUnfinishedInstallation(ctx, reg, r.Instance, r.Context); err != nil {
				return errResult("INSTALL_DISCARD_FAILED", err)
			}
			return ok(map[string]string{"instance": r.Instance, "removed": "unfinished installation"})
		case "init":
			if !r.Confirm || r.ID == "" || r.Instance != "" {
				return errResult("INVALID_ARGUMENTS", errors.New("instances init requires --id and --confirm; --instance is not valid"))
			}
			v, err := reg.Prepare(r.ID, "dind")
			if err != nil {
				return errResult("INSTANCE_PREPARATION_FAILED", err)
			}
			return ok(v)
		case "list":
			rows, err := reg.List()
			if err != nil {
				return errResult("REGISTRY_INVALID", err)
			}
			return ok(rows)
		case "status":
			xs, e := reg.List()
			if e != nil {
				return errResult("REGISTRY_INVALID", e)
			}
			rows := []map[string]any{}
			for _, inst := range xs {
				item := map[string]any{"id": inst.ID, "registryState": inst.Status, "activeRelease": inst.ActiveRelease, "engine": inst.Engine, "dockerState": "unknown", "runningContainers": 0}
				if inner, selectErr := cli.ForInstance(ctx, reg.Home, inst); selectErr == nil {
					project, _ := inst.Project()
					containers, e := inner.Project(ctx, project)
					if e == nil {
						running := 0
						for _, v := range containers {
							if v.State.Running {
								running++
							}
						}
						item["runningContainers"] = running
						item["totalContainers"] = len(containers)
						if running > 0 {
							item["dockerState"] = "running"
						} else if len(containers) > 0 {
							item["dockerState"] = "stopped"
						} else {
							item["dockerState"] = "absent"
						}
					}
				}
				locked, e := reg.Locked(inst.ID)
				item["recoveryLock"] = locked
				if e != nil {
					item["recoveryLockError"] = e.Error()
				}
				rows = append(rows, item)
			}
			return ok(rows)
		case "inspect":
			if r.Instance == "" {
				return errResult("INVALID_ARGUMENTS", errors.New("--instance required"))
			}
			v, err := reg.Read(r.Instance)
			if err != nil {
				return errResult("INSTANCE_NOT_FOUND", err)
			}
			locked, err := reg.Locked(r.Instance)
			if err != nil {
				return errResult("RECOVERY_JOURNAL_INVALID", err)
			}
			return ok(map[string]any{"instance": v, "recoveryLock": locked})
		default:
			return errResult("NOT_IMPLEMENTED", errors.New("unsupported instances action"))
		}
	case "releases":
		switch r.Action {
		case "build-registry-images":
			if !r.Confirm || r.Target == "" || r.SourceRoot == "" || r.RegistryOutput == "" {
				return errResult("INVALID_ARGUMENTS", errors.New("registry image build requires --release, --source-root, --output and --confirm"))
			}
			artifacts, e := update.BuildRegistryImages(ctx, r.SourceRoot, home, r.Target, r.BuildMode, r.Context, r.RegistryOutput, r.PublishPrefix, r.Compose)
			if e != nil {
				return errResult("REGISTRY_IMAGE_BUILD_FAILED", e)
			}
			if e = update.WriteRegistryBuildArtifacts(r.RegistryOutput, artifacts); e != nil {
				return errResult("REGISTRY_IMAGE_ATTESTATION_FAILED", e)
			}
			return ok(artifacts)
		case "build-source":
			if !r.Confirm || r.Target == "" || (r.Architecture != "amd64" && r.Architecture != "arm64") {
				return errResult("INVALID_ARGUMENTS", errors.New("releases build-source requires --release, --arch amd64|arm64 and --confirm"))
			}
			root := r.SourceRoot
			if root == "" {
				executable, e := os.Executable()
				if e != nil {
					return errResult("SOURCE_ROOT_UNKNOWN", e)
				}
				root = filepath.Dir(filepath.Dir(executable))
			}
			distribution := r.Distribution
			if distribution == "" {
				distribution = "nelvi"
			}
			v, e := update.BuildSourceDistribution(ctx, root, home, r.Target, r.Architecture, r.Context, distribution, r.BuildMode)
			if e != nil {
				return errResult("SOURCE_BUILD_FAILED", e)
			}
			return ok(v)
		case "list":
			v, err := update.ListReleases(home)
			if err != nil {
				return errResult("RELEASE_STORE_INVALID", err)
			}
			return ok(v)
		case "stage":
			if !r.Confirm || r.Target == "" || r.Core == "" || r.Frontend == "" {
				return errResult("INVALID_ARGUMENTS", errors.New("releases stage requires --release, --core, --frontend and --confirm"))
			}
			v, err := update.StageRelease(ctx, home, r.Target, r.Core, r.Frontend)
			if err != nil {
				return errResult("RELEASE_STAGE_FAILED", err)
			}
			return ok(v)
		case "verify":
			ref, err := update.ReleaseArtifact(r.Target, r.BuildMode)
			if err != nil {
				return errResult("INVALID_ARGUMENTS", err)
			}
			v, err := update.VerifyRelease(home, ref)
			if err != nil {
				return errResult("RELEASE_NOT_VERIFIED", err)
			}
			return ok(v)
		default:
			return errResult("NOT_IMPLEMENTED", errors.New("supported: build-source, list, verify, stage"))
		}
	case "runtime":
		if r.Instance == "" {
			return errResult("INVALID_ARGUMENTS", errors.New("--instance required"))
		}
		v, err := reg.Read(r.Instance)
		if err != nil {
			return errResult("INSTANCE_NOT_FOUND", err)
		}
		cli, err = cli.ForInstance(ctx, home, v)
		if err != nil {
			return errResult("INSTANCE_ENGINE_UNAVAILABLE", err)
		}
		switch r.Action {
		case "prepare-native-v2-topology":
			out, err := update.PrepareNativeV2Topology(ctx, reg, cli, v, r.SourceRoot, r.Target, r.Architecture, r.ExpectedDaemon, r.Confirm)
			if err != nil {
				return Result{Schema: "nelvi.host-cli-result/v1", Code: "NATIVE_V2_TOPOLOGY_BLOCKED", Status: "blocked", Data: map[string]any{"message": err.Error(), "preparation": out}}, err
			}
			return ok(out)
		case "prepare-native-v2-images":
			out, err := update.PrepareNativeV2Candidates(ctx, reg, cli, v, r.SourceRoot, r.Target, r.Architecture, r.ExpectedDaemon, r.Confirm)
			if err != nil {
				return Result{Schema: "nelvi.host-cli-result/v1", Code: "NATIVE_V2_IMAGES_BLOCKED", Status: "blocked", Data: map[string]any{"message": err.Error(), "preparation": out}}, err
			}
			return ok(out)
		case "assess-native-v2-migration":
			out, err := update.AssessNativeV2Migration(ctx, reg, cli, v)
			if err != nil {
				return errResult("NATIVE_V2_MIGRATION_ASSESSMENT_BLOCKED", err)
			}
			return ok(out)
		case "prepare-native":
			out, err := services.PrepareNative(ctx, reg, cli, v, r.ExpectedDaemon, r.Confirm)
			if err != nil {
				return Result{Schema: "nelvi.host-cli-result/v1", Code: "NATIVE_PREPARATION_BLOCKED", Status: "blocked", Data: map[string]any{"message": err.Error(), "preparation": out}}, err
			}
			return ok(out)
		case "audit":
			out, err := cli.Audit(ctx, home, v, true)
			if err != nil {
				return errResult("OWNER_MISMATCH", err)
			}
			return ok(out)
		case "plan-stop", "plan-start":
			a := strings.TrimPrefix(r.Action, "plan-")
			out, err := services.Plan(ctx, reg, cli, r.Instance, a, update.NativeV2Lifecycle{Registry: reg, Docker: cli})
			if err != nil {
				return errResult("SERVICE_PREFLIGHT_BLOCKED", err)
			}
			return ok(out)
		case "resume":
			if !r.Confirm || r.ExpectedDaemon == "" {
				return errResult("INVALID_ARGUMENTS", errors.New("runtime resume requires --expected-daemon and --confirm"))
			}
			result, err := services.Resume(ctx, reg, cli, r.Instance, r.ExpectedDaemon, r.Confirm, update.NativeV2Lifecycle{Registry: reg, Docker: cli})
			if err != nil {
				return errResult("SERVICE_RECOVERY_REQUIRED", err)
			}
			return ok(result)
		case "stop", "start":
			if !r.Confirm || r.ExpectedDaemon == "" {
				return errResult("INVALID_ARGUMENTS", errors.New("runtime start/stop requires --expected-daemon from runtime plan and --confirm"))
			}
			result, err := services.Apply(ctx, reg, cli, r.Instance, r.Action, r.ExpectedDaemon, r.Confirm, update.NativeV2Lifecycle{Registry: reg, Docker: cli})
			if err != nil {
				return errResult("SERVICE_OPERATION_FAILED", err)
			}
			return ok(result)
		default:
			return errResult("NOT_IMPLEMENTED", errors.New("supported: audit, plan-start, plan-stop, start, stop, prepare-native, prepare-native-v2-images, prepare-native-v2-topology, assess-native-v2-migration"))
		}
	case "upgrades":
		if r.Action == "batch" {
			if !r.Confirm || len(r.Instances) == 0 {
				return errResult("INVALID_ARGUMENTS", errors.New("upgrades batch requires --instances ID1,ID2 and --confirm"))
			}
			root := r.SourceRoot
			if root == "" {
				executable, e := os.Executable()
				if e != nil {
					return errResult("SOURCE_ROOT_UNKNOWN", e)
				}
				root = filepath.Dir(filepath.Dir(executable))
			}
			target := r.Target
			if target == "" {
				data, e := os.ReadFile(filepath.Join(root, "VERSION"))
				if e != nil {
					return errResult("SOURCE_VERSION_UNAVAILABLE", e)
				}
				target = strings.TrimSpace(string(data))
			}
			results, e := update.BatchApplySettings(ctx, reg, cli, r.Instances, target, root, r.Distribution, r.BuildMode, update.ConfigurationChanges{Edition: r.Edition, Origin: r.Origin, WorkspacePort: r.WorkspacePort, ConsumerPort: r.ConsumerPort, ComposePort: r.ComposePort, ComposeMode: r.ComposeMode, NativeMode: r.NativeMode, TerminalMode: r.TerminalMode}, r.Progress)
			if e != nil {
				return errResult("BATCH_UPDATE_FAILED", e)
			}
			return ok(results)
		}
		if r.Instance == "" {
			return errResult("INVALID_ARGUMENTS", errors.New("--instance required"))
		}
		// All instance-specific updater operations use the selected instance's
		// inner daemon. The source compiler resolves the same instance authority
		// before starting any compiler work.
		instanceDocker := cli
		if r.Action != "assess" && r.Action != "status" && r.Action != "journal" && r.Action != "build-source" {
			instance, e := reg.Read(r.Instance)
			if e != nil {
				return errResult("INSTANCE_NOT_FOUND", e)
			}
			if r.Action == "resume" {
				if !r.Confirm || r.ExpectedDaemon == "" || r.Target != "" {
					return errResult("INVALID_ARGUMENTS", errors.New("upgrades resume requires --expected-daemon and --confirm; target is taken from journal"))
				}
				if e = update.RecoverPendingDinDOuter(ctx, reg, cli, r.Instance, r.ID, r.ExpectedDaemon); e != nil {
					return errResult("UPGRADE_FAILED_OR_RECOVERY_REQUIRED", e)
				}
			}
			instanceDocker, e = cli.ForInstance(ctx, reg.Home, instance)
			if e != nil {
				return errResult("INSTANCE_ENGINE_UNAVAILABLE", e)
			}
		}
		switch r.Action {
		case "assess", "status":
			v, err := update.Assess(reg, r.Instance)
			if err != nil {
				return errResult("UPGRADE_JOURNAL_INVALID", err)
			}
			return ok(v)
		case "journal":
			v, err := reg.Journal(r.Instance)
			if os.IsNotExist(err) {
				return ok(map[string]any{"instance": r.Instance, "locked": false})
			}
			if err != nil {
				return errResult("UPGRADE_JOURNAL_INVALID", err)
			}
			if v["schema"] == "nelvi.host-update/v2" {
				j, e := (update.JournalStore{Registry: reg, InstanceID: r.Instance}).Read()
				if e != nil {
					return errResult("UPGRADE_JOURNAL_INVALID", e)
				}
				return ok(j)
			}
			return ok(v)
		case "recovery-diagnose":
			v, err := update.DiagnoseRecovery(ctx, reg, instanceDocker, r.Instance)
			if err != nil {
				return errResult("RECOVERY_DIAGNOSIS_FAILED", err)
			}
			return ok(v)
		case "configuration":
			v, err := update.ObserveConfiguration(ctx, reg, instanceDocker, r.Instance, r.Edition)
			if err != nil {
				return errResult("CONFIGURATION_OBSERVATION_FAILED", err)
			}
			return ok(v)
		case "update-status":
			v, err := deployment.Observe(ctx, reg, instanceDocker, r.Instance)
			if err != nil {
				return errResult("UPDATE_STATUS_FAILED", err)
			}
			return ok(v)
		case "frontend-diagnose":
			v, err := update.Diagnose(ctx, reg, instanceDocker, r.Instance)
			if err != nil {
				return errResult("FRONTEND_DIAGNOSIS_FAILED", err)
			}
			return ok(v)
		case "container-snapshot":
			inst, err := reg.Read(r.Instance)
			if err != nil {
				return errResult("INSTANCE_NOT_FOUND", err)
			}
			result, err := instanceDocker.SnapshotProject(ctx, home, inst)
			if err != nil {
				return errResult("CONTAINER_EVIDENCE_UNVERIFIED", err)
			}
			return ok(result)
		case "backup-postgres":
			if !r.Confirm {
				return errResult("INVALID_ARGUMENTS", errors.New("--confirm required for a database backup"))
			}
			v, err := backup.ExportPostgres(ctx, reg, instanceDocker, r.Instance)
			if err != nil {
				return errResult("POSTGRES_BACKUP_FAILED", err)
			}
			return ok(v)
		case "backup-verify":
			if r.BackupDir == "" {
				return errResult("INVALID_ARGUMENTS", errors.New("--backup-dir required"))
			}
			v, err := backup.VerifyPostgresBackup(reg, r.Instance, r.BackupDir)
			if err != nil {
				return errResult("BACKUP_NOT_VERIFIED", err)
			}
			return ok(v)
		case "plan":
			if r.Target == "" {
				return errResult("INVALID_ARGUMENTS", errors.New("--release target required"))
			}
			mode := r.BuildMode
			if mode == "" {
				instance, e := reg.Read(r.Instance)
				if e != nil {
					return errResult("INSTANCE_NOT_FOUND", e)
				}
				mode = instance.BuildMode
			}
			ref, err := update.ReleaseArtifact(r.Target, mode)
			if err != nil {
				return errResult("INVALID_ARGUMENTS", err)
			}
			v, err := update.PlanUpgrade(ctx, reg, instanceDocker, r.Instance, ref)
			if err != nil {
				return errResult("PREFLIGHT_BLOCKED", err)
			}
			return ok(v)
		case "apply":
			if !r.Confirm || r.Target == "" || r.ExpectedDaemon == "" {
				return errResult("INVALID_ARGUMENTS", errors.New("upgrades apply requires --instance, --release, --expected-daemon and --confirm"))
			}
			inst, err := reg.Read(r.Instance)
			if err != nil || inst.ActiveRelease == nil {
				return errResult("INSTANCE_NOT_RUNNING", errors.New("active release required"))
			}
			source, err := update.VerifyRelease(home, *inst.ActiveRelease)
			if err != nil {
				return errResult("SOURCE_RELEASE_NOT_VERIFIED", err)
			}
			mode := r.BuildMode
			if mode == "" {
				mode = source.BuildMode
			}
			ref, err := update.ReleaseArtifact(r.Target, mode)
			if err != nil {
				return errResult("INVALID_ARGUMENTS", err)
			}
			target, err := update.VerifyRelease(home, ref)
			if err != nil {
				return errResult("TARGET_RELEASE_NOT_VERIFIED", err)
			}
			if err = target.CheckBuildSelection(mode, ""); err != nil {
				return errResult("BUILD_SELECTION_FAILED", err)
			}
			v, err := (update.LiveUpdate{Registry: reg, Docker: instanceDocker}).Apply(ctx, r.Instance, ref, r.ExpectedDaemon, true)
			if err != nil {
				return errResult("UPGRADE_FAILED_OR_RECOVERY_REQUIRED", err)
			}
			return ok(v)
		case "resume":
			if !r.Confirm || r.ExpectedDaemon == "" || r.Target != "" {
				return errResult("INVALID_ARGUMENTS", errors.New("upgrades resume requires --instance, --expected-daemon and --confirm; target is taken only from original journal"))
			}
			v, err := (update.LiveUpdate{Registry: reg, Docker: instanceDocker}).Resume(ctx, r.Instance, r.ID, r.ExpectedDaemon, true)
			if err != nil {
				return errResult("UPGRADE_FAILED_OR_RECOVERY_REQUIRED", err)
			}
			return ok(v)
		case "build-source":
			if !r.Confirm || r.Target == "" || (r.Architecture != "amd64" && r.Architecture != "arm64") {
				return errResult("INVALID_ARGUMENTS", errors.New("build-source requires --instance, --release, --arch amd64|arm64 and --confirm"))
			}
			inst, e := reg.Read(r.Instance)
			if e != nil || inst.ActiveRelease == nil || inst.Status != "running" {
				return errResult("INSTANCE_NOT_RUNNING", errors.New("source build requires a registered running native host instance"))
			}
			current, e := update.VerifyRelease(home, *inst.ActiveRelease)
			if e != nil || current.Architecture != r.Architecture {
				return errResult("SOURCE_ARCHITECTURE_CHANGED", errors.New("compiler architecture must match the current verified Core"))
			}
			mode := r.BuildMode
			if mode == "" {
				mode = current.BuildMode
			}
			ref, e := update.ReleaseArtifact(r.Target, mode)
			if e != nil {
				return errResult("INVALID_ARGUMENTS", e)
			}
			newer, e := update.CanApplyRelease(ref, *inst.ActiveRelease)
			if e != nil || !newer {
				return errResult("SOURCE_RELEASE_NOT_NEWER", errors.New("source release must be newer than the currently running version"))
			}
			root := r.SourceRoot
			if root == "" {
				executable, e := os.Executable()
				if e != nil {
					return errResult("SOURCE_ROOT_UNKNOWN", e)
				}
				root = filepath.Dir(filepath.Dir(executable))
			}
			distribution := r.Distribution
			if distribution == "" {
				distribution = "nelvi"
			}
			v, e := update.BuildSourceForInstance(ctx, root, home, r.Target, r.Architecture, engine.Client{Context: r.Context}, inst, distribution, mode)
			if e != nil {
				return errResult("SOURCE_BUILD_FAILED", e)
			}
			return ok(v)
		default:
			return errResult("NOT_IMPLEMENTED", errors.New("supported: assess, status, journal, recovery-diagnose, update-status, frontend-diagnose, container-snapshot, plan, apply, resume"))
		}
	default:
		return errResult("INVALID_ARGUMENTS", fmt.Errorf("unrecognized command: %q", r.Name))
	}
}
func Help() string {
	return `Nelvi native Go host manager
	./nelvi.sh                                  language selection and interactive menu
	./nelvi.sh install                          interactive installation
	./nelvi.sh update                           interactive update and automatic recovery
	./nelvi.sh update --plain --instances ID1,ID2 [--build-mode MAIN|DEV] [--edition basic|enterprise] [--origin URL] [--workspace-port PORT] [--consumer-port PORT] [--compose-mode on|off] [--native-mode on|off] [--terminal-mode on|off] [--compose-port PORT] --confirm
	./nelvi.sh install --instance ID --organization NAME --origin https://example.com [--compose] [--native-mode on|off] [--terminal-mode on|off] [--edition basic|enterprise] [--workspace-port PORT] [--consumer-port PORT] [--compose-port PORT] [--build-mode MAIN|DEV] --confirm
	The experimental Native Runtime is off unless --native-mode on is given.
  ./nelvi.sh update-nexa [--arch amd64|arm64]     take the newest Nexa release, compile every app with it, then write src/nexa-release.json
  ./nelvi.sh releases build-source --release VERSION --arch amd64|arm64 --distribution nelvi|nelvi-minimal --source-root /abs/source [--build-mode MAIN|DEV] --confirm
  Internal registry builder (invoked by src/tools/nelvi-build.mjs):
  ./nelvi.sh releases build-registry-images --release VERSION --source-root /abs/source --output /abs/output [--build-mode MAIN|DEV] [--publish-prefix REGISTRY/OWNER] [--compose] --confirm
  ./nelvi.sh instances init --id ID --confirm
  ./nelvi.sh instances discard --instance ID --confirm   remove an installation that never completed
  ./nelvi.sh instances backup --instance ID --backup-dir /absolute/new/directory --confirm   full backup; the instance stops meanwhile
  ./nelvi.sh instances backup-verify --backup-dir /absolute/directory
  ./nelvi.sh instances restore --backup-dir /absolute/directory [--replace] --confirm      --replace deletes the existing instance
  ./nelvi.sh instances list --json             registry inventory
  ./nelvi.sh instances inspect --instance ID --json
  ./nelvi.sh instances status --json
  ./nelvi.sh releases list --json
  ./nelvi.sh releases verify --release VERSION [--build-mode MAIN|DEV] --json
  ./nelvi.sh upgrades build-source --instance ID --release VERSION --arch amd64|arm64 [--build-mode MAIN|DEV] --confirm
  ./nelvi.sh releases stage --release VERSION --core /abs/nelvi-core --frontend /abs/dist --confirm
  ./nelvi.sh runtime audit --instance ID --json
  Go source DEV only: runtime prepare-native --instance ID --expected-daemon ID --confirm
  Go source DEV only: runtime prepare-native-v2-images --instance ID --expected-daemon ID --source-root /abs/source --release VERSION --arch amd64|arm64 --confirm
  Go source DEV only: runtime prepare-native-v2-topology --instance ID --expected-daemon ID --source-root /abs/source --release VERSION --arch amd64|arm64 --confirm
  Go source DEV only: runtime assess-native-v2-migration --instance ID --json
  ./nelvi.sh runtime plan-stop --instance ID --json
  ./nelvi.sh runtime plan-start --instance ID --json
  ./nelvi.sh runtime stop --instance ID --expected-daemon DAEMON_ID --confirm
  ./nelvi.sh runtime start --instance ID --expected-daemon DAEMON_ID --confirm
  ./nelvi.sh runtime resume --instance ID --expected-daemon DAEMON_ID --confirm
  ./nelvi.sh upgrades assess --instance ID --json
  ./nelvi.sh upgrades frontend-diagnose --instance ID --json
  ./nelvi.sh upgrades configuration --instance ID [--edition basic|enterprise] --json
  ./nelvi.sh upgrades update-status --instance ID --json
  ./nelvi.sh upgrades recovery-diagnose --instance ID --json
  ./nelvi.sh upgrades container-snapshot --instance ID --json
  ./nelvi.sh upgrades plan --instance ID --release VERSION [--build-mode MAIN|DEV] --json
  ./nelvi.sh upgrades backup-postgres --instance ID --confirm --json
  ./nelvi.sh upgrades backup-verify --instance ID --backup-dir /absolute/private/backup --json
  ./nelvi.sh upgrades apply --instance ID --release VERSION --expected-daemon DAEMON_ID [--build-mode MAIN|DEV] --confirm
  ./nelvi.sh upgrades resume --instance ID --expected-daemon DAEMON_ID --id ORIGINAL_OPERATION_ID --confirm
Updates require a verified staged release and an unchanged, verified instance engine.`
}
func Encode(result Result, request Request) string {
	if request.JSON {
		var b []byte
		if result.Code == "OK" {
			b, _ = json.MarshalIndent(result.Data, "", "  ")
		} else {
			b, _ = json.MarshalIndent(result, "", "  ")
		}
		return string(b)
	}
	if result.Code != "OK" {
		return fmt.Sprintf("[%s] %s", result.Code, result.Data)
	}
	switch v := result.Data.(type) {
	case string:
		return v
	default:
		b, _ := json.MarshalIndent(v, "", "  ")
		return string(b)
	}
}
func ExitCode(result Result, errorValue error) int {
	if errorValue == nil {
		return 0
	}
	if result.Code == "INVALID_ARGUMENTS" {
		return 2
	}
	if result.Code == "UPGRADE_BLOCKED" || result.Code == "OWNER_MISMATCH" || result.Code == "SERVICE_PREFLIGHT_BLOCKED" {
		return 3
	}
	if strings.Contains(result.Code, "JOURNAL") {
		return 5
	}
	return 4
}
