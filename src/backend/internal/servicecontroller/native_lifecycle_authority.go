package servicecontroller

import (
	"context"
	"errors"
	"nelvi/internal/runtimeprovider"
)

func (c *DockerController) authorizeNativeLifecycle(ctx context.Context, id, action string, expected *runtimeprovider.Session, orphan *runtimeprovider.NativeContainerIdentity) error {
	if c.cfg.NativeLifecycleAuthorize == nil {
		// Only the explicit development fixture/lab path may omit the managed callback.
		if c.nativeImageProviderEnabled() {
			return errors.New("managed native lifecycle authority unavailable")
		}
		return nil
	}
	if expected == nil && orphan == nil {
		return errors.New("native lifecycle proof required")
	}
	if expected != nil && (expected.ID != id || expected.Native == nil || expected.ProviderID != c.cfg.NativeProviderID) {
		return errors.New("native lifecycle identity mismatch")
	}
	if orphan != nil && (orphan.SessionID != id || action != "terminate" || expected != nil) {
		return errors.New("native orphan identity mismatch")
	}
	return c.cfg.NativeLifecycleAuthorize(ctx, runtimeprovider.NativeLifecycleAuthorization{ProviderID: c.cfg.NativeProviderID, SessionID: id, Action: action, Generation: c.cfg.NativeGeneration, Expected: expected, Orphan: orphan})
}

func nativeInspectionMatchesBinding(n *nativeInspection, id string, req runtimeprovider.ActionRequest) bool {
	l := n.Config.Labels
	identity := runtimeprovider.NativeContainerIdentity{SessionID: id, OrganizationID: l[organizationIDLabel], UserID: l[userIDLabel], AppID: l[serviceIDLabel], ArtifactSHA256: l[nativeArtifactLabel], Image: l[nativeImageLabel]}
	if req.NativeOrphan != nil {
		return identity == *req.NativeOrphan && l[componentLabel] == nativeInstalledComponent
	}
	if req.NativeSession != nil {
		return runtimeprovider.NativeInventoryMatches(identity, *req.NativeSession) && l[componentLabel] == nativeInstalledComponent
	}
	return false
}
