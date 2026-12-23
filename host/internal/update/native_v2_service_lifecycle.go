package update

import (
	"context"
	"encoding/json"
	"errors"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
	"path/filepath"
)

// NativeV2Lifecycle attaches the selected runtime to the existing host service
// operation journal. The launch record is the sole authority for writer IDs.
type NativeV2Lifecycle struct {
	Registry instances.Registry
	Docker   engine.Client
}

func (x NativeV2Lifecycle) Plan(ctx context.Context, inst instances.Instance, snap engine.Snapshot) (json.RawMessage, error) {
	base, e := x.Registry.Dir(inst.ID)
	if e != nil {
		return nil, e
	}
	raw, e := hostpath.SafeFile(filepath.Join(base, "deployment", "launch.json"))
	if e != nil {
		return nil, e
	}
	var launch struct {
		Schema, Instance, DaemonID string
		NativeRuntimeDisabled      bool
		NativeV2Topology           *NativeV2Topology `json:"nativeV2Topology"`
	}
	if json.Unmarshal(raw, &launch) != nil || launch.Schema != "nelvi.host-launch/v1" || launch.Instance != inst.ID || launch.DaemonID != snap.DaemonID {
		return nil, errors.New("NATIVE_V2_LAUNCH_IDENTITY_INVALID")
	}
	t := launch.NativeV2Topology
	if t == nil || (!t.Active && !t.Disabled) || t.Disabled != launch.NativeRuntimeDisabled || (inst.Configuration != nil && t.Disabled != inst.Configuration.NativeRuntimeDisabled) {
		return nil, errors.New("NATIVE_V2_LAUNCH_NOT_ACTIVE")
	}
	if len(t.Candidates.Images) == 2 && (t.Candidates.Images[0].ArtifactSHA256 != "" || t.Candidates.Images[1].ArtifactSHA256 != "") {
		meta, err := VerifyRelease(x.Registry.Home, t.Candidates.Release)
		if err != nil {
			return nil, err
		}
		if err = VerifyNativeV2ReleaseArtifacts(meta, t.Candidates); err != nil {
			return nil, err
		}
	}
	controller, e := service(snap, "nelvi-service-controller")
	if e != nil {
		return nil, e
	}
	// Verify the installed writers before stopping or starting them.
	if e = verifyNativeV2InstalledMounts(ctx, x.Docker, inst.ID, snap.DaemonID, nativeV2PlanFor(*t), controller); e != nil {
		return nil, e
	}
	if t.Disabled {
		if e = verifyNativeControllerDisabled(ctx, x.Docker, controller.ID, false); e != nil {
			return nil, e
		}
	}
	return json.Marshal(t)
}
func (x NativeV2Lifecycle) Reconcile(ctx context.Context, inst instances.Instance, snap engine.Snapshot, proof json.RawMessage, start, final bool) error {
	current, e := x.Plan(ctx, inst, snap)
	if e != nil {
		return e
	}
	var t, observed NativeV2Topology
	if json.Unmarshal(proof, &t) != nil || json.Unmarshal(current, &observed) != nil || !sameNativeV2Topology(&t, &observed) {
		return errors.New("NATIVE_V2_SERVICE_JOURNAL_CHANGED")
	}
	c, e := service(snap, "nelvi-service-controller")
	if e != nil {
		return e
	}
	if t.Disabled {
		return nil
	}
	if !final {
		return ActivateNativeV2Writers(ctx, x.Docker, t, c, start)
	}
	ok, e := nativeV2WritersRunning(ctx, x.Docker, &t, start)
	if e != nil {
		return e
	}
	if !ok {
		return errors.New("NATIVE_V2_SERVICE_STATE_UNVERIFIED")
	}
	if start {
		return WaitNativeV2Controller(ctx, x.Docker, c.ID, true)
	}
	return nil
}
