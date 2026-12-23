// Package deployment implements the existing Core's private host-only RPC.
// The host manager never exposes the socket or forwards a token to the Core.
package deployment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
	"regexp"
)

// Runner is deliberately small so response validation can be tested without Docker.
type Runner interface {
	Run(context.Context, ...string) (string, error)
}

var operationIDPattern = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
var containerID = regexp.MustCompile(`^[a-f0-9]{12,64}$`)
var releaseID = hostpath.ArtifactReleasePattern

type Status struct {
	Schema        string `json:"schema"`
	Instance      string `json:"instance"`
	DaemonID      string `json:"daemonId"`
	ContainerID   string `json:"containerId"`
	CoreVersion   string `json:"coreVersion"`
	OperationID   string `json:"operationId,omitempty"`
	TargetRelease string `json:"targetRelease,omitempty"`
	Phase         string `json:"phase"`
	Error         string `json:"error,omitempty"`
}

type responseEnvelope struct {
	CoreVersion string `json:"coreVersion"`
	BuildMode   string `json:"buildMode,omitempty"`
	Response    struct {
		Protocol string          `json:"protocol"`
		Type     string          `json:"type"`
		ID       string          `json:"id"`
		OK       bool            `json:"ok"`
		Result   json.RawMessage `json:"result"`
		Error    *struct {
			Code string `json:"code"`
		} `json:"error,omitempty"`
	} `json:"response"`
}

// rpcReadStatus accepts only the read-only method; future update transitions
// must each introduce separate, checked proof and re-audit before invocation.
func rpcReadResult(ctx context.Context, runner Runner, id, version, method string) (json.RawMessage, error) {
	return rpcResult(ctx, runner, id, version, method, "{}")
}
func rpcResult(ctx context.Context, runner Runner, id, version, method, params string) (json.RawMessage, error) {
	if method != "system.deployment.status" && method != "system.maintenance.configuration" && method != "system.deployment.prepare" {
		return nil, errors.New("CORE_RPC_INVALID_READ_METHOD")
	}
	if !containerID.MatchString(id) || !releaseID.MatchString(version) || runner == nil {
		return nil, errors.New("CORE_RPC_INVALID_IDENTITY")
	}
	out, err := runner.Run(ctx, "exec", "--user", "0", id, "/nelvi/releases/"+version+"/bin/nelvi-core", "host-maintenance", "rpc", method, params)
	if err != nil {
		return nil, fmt.Errorf("CORE_RPC_UNAVAILABLE: %w", err)
	}
	if len(out) > 16<<10 {
		return nil, errors.New("CORE_RPC_RESPONSE_TOO_LARGE")
	}
	var envelope responseEnvelope
	if err := json.Unmarshal([]byte(out), &envelope); err != nil {
		return nil, errors.New("CORE_RPC_INVALID_RESPONSE")
	}
	r := envelope.Response
	if !envelope.matchesArtifact(version) || r.Protocol != "nelvi/1" || r.Type != "response" || r.ID != "host-maintenance" || !r.OK || r.Error != nil || len(r.Result) == 0 {
		return nil, errors.New("CORE_RPC_UNVERIFIED_RESPONSE")
	}
	return r.Result, nil
}

func rpcReadStatus(ctx context.Context, runner Runner, id, version string) (Status, error) {
	raw, err := rpcReadResult(ctx, runner, id, version, "system.deployment.status")
	if err != nil {
		return Status{}, err
	}
	var st Status
	if err = json.Unmarshal(raw, &st); err != nil {
		return st, err
	}
	switch st.Phase {
	case "idle":
		if st.OperationID != "" || st.TargetRelease != "" {
			return st, errors.New("INVALID_CORE_UPDATE_STATUS")
		}
	case "pending", "completed", "failed":
		if st.OperationID == "" || !releaseID.MatchString(st.TargetRelease) {
			return st, errors.New("INVALID_CORE_UPDATE_STATUS")
		}
	default:
		return st, errors.New("INVALID_CORE_UPDATE_STATUS")
	}
	st.Schema = "nelvi.host-update-observation/v1"
	st.CoreVersion = version
	st.ContainerID = id
	return st, nil
}

// Observe first audits ownership and ensures the Core binary observed through
// Docker is the same exact immutable release recorded for this instance.
func Observe(ctx context.Context, reg instances.Registry, cli engine.Client, id string) (Status, error) {
	state, owner, err := observeCore(ctx, reg, cli, id, rpcReadStatus)
	if err != nil {
		return Status{}, err
	}
	state.Instance, state.DaemonID = id, owner
	return state, nil
}

func observeCore[T any](ctx context.Context, reg instances.Registry, cli engine.Client, id string, read func(context.Context, Runner, string, string) (T, error)) (T, string, error) {
	var zero T
	inst, err := reg.Read(id)
	if err != nil {
		return zero, "", err
	}
	if inst.ActiveRelease == nil || !releaseID.MatchString(*inst.ActiveRelease) {
		return zero, "", errors.New("CORE_RELEASE_NOT_SELECTED")
	}
	owner, err := cli.Audit(ctx, reg.Home, inst, true)
	if err != nil {
		return zero, "", fmt.Errorf("CORE_OWNERSHIP_UNVERIFIED: %w", err)
	}
	coreID := ""
	for _, service := range owner.Observed {
		if service.Name == "core" && service.Running {
			coreID = service.ID
		}
	}
	if !containerID.MatchString(coreID) {
		return zero, "", errors.New("CORE_CONTAINER_UNVERIFIED")
	}
	selected, err := cli.Run(ctx, "exec", coreID, "cat", "/nelvi/instance/runtime/active-release")
	if err != nil || selected != *inst.ActiveRelease {
		return zero, "", errors.New("CORE_RELEASE_MISMATCH")
	}
	state, err := read(ctx, cli, coreID, selected)
	if err != nil {
		return zero, "", err
	}
	daemon, err := cli.Daemon(ctx)
	if err != nil || daemon != owner.DaemonID {
		return zero, "", errors.New("DOCKER_ENGINE_CHANGED")
	}
	again, err := cli.Inspect(ctx, coreID)
	if err != nil || !again.State.Running || again.Config.Labels["org.nelvi.instance"] != id || again.Config.Labels["org.nelvi.component"] != "core" {
		return zero, "", errors.New("CORE_CONTAINER_CHANGED")
	}
	// Reject a changed active reference even if the original container survives.
	current, err := reg.Read(id)
	if err != nil || current.ActiveRelease == nil || *current.ActiveRelease != selected {
		return zero, "", errors.New("CORE_RELEASE_MISMATCH")
	}
	return state, daemon, nil
}

// ReadContainerStatus reads the private Core socket in an already identity-
// verified container. Unlike Observe it does not depend on the instance
// registry pointing at the new release during an unfinished cutover.
// The caller MUST bind the container and daemon to the original update journal.
func ReadContainerStatus(ctx context.Context, runner Runner, containerID, version string) (Status, error) {
	return rpcReadStatus(ctx, runner, containerID, version)
}

func (e responseEnvelope) matchesArtifact(ref string) bool {
	if e.CoreVersion != hostpath.ProductVersion(ref) {
		return false
	}
	if hostpath.ArtifactMode(ref) == "DEV" {
		return e.BuildMode == "DEV"
	}
	// Old MAIN release responses omitted mode.
	return e.BuildMode == "" || e.BuildMode == "MAIN"
}
