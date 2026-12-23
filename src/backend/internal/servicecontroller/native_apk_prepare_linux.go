//go:build linux

package servicecontroller

import (
	"context"
	"errors"
	"reflect"

	"nelvi/internal/nar"
	"nelvi/internal/networkgateway"
	"nelvi/internal/runtimeprovider"
)

// The topology/policy owner must supply the independently approved repository
// keys, base, architecture and install budgets. No NAR may choose them.
// This is an adapter to the existing resolver, not a second trust store.
type nativeAPKPreparationPolicy struct {
	Request      nativeV2InstallRequest
	Scope        networkgateway.NativeGatewayScope
	Repositories []nativeV2RepositoryAuthority
}

func (c *DockerController) PrepareNativeAPK(ctx context.Context, proof runtimeprovider.NativeAPKInstallProof) (receipt nar.NativeAPKPublication, result error) {
	defer func() {
		if result != nil {
			result = runtimeprovider.NewNativeAPKFailure(runtimeprovider.APKAuthority, result)
		}
	}()
	var zero nar.NativeAPKPublication
	if !proof.Valid() || proof.Phase != "" || proof.Migration != nil || proof.ProviderID != c.cfg.NativeProviderID || proof.Generation != c.cfg.NativeGeneration || c.cfg.NativeAPKAuthorize == nil || c.cfg.NativeV2 == nil || c.cfg.NativeV2.apkPolicy == nil {
		return zero, errors.New("P4_INSTALL_AUTHORITY_REQUIRED")
	}
	if err := c.nativeV2Ready(ctx); err != nil {
		return zero, err
	}
	declaration, err := c.cfg.NativeAPKAuthorize(ctx, proof)
	if err != nil || declaration.AppID != proof.AppID || declaration.ArtifactSHA256 != proof.ArtifactSHA256 || declaration.Runtime.ValidateInstall(declaration.Install) != nil {
		return zero, errors.New("P4_INSTALL_DECLARATION_DENIED")
	}
	policy, err := c.cfg.NativeV2.apkPolicy(ctx, proof, declaration)
	if err != nil {
		return zero, err
	}
	// The policy provides only trusted operational settings, while the actual
	// signed component and job remain bound to the canonical Core proof.
	p := policy.Request
	if p.Job != proof.JobID || p.App != proof.AppID || p.Artifact != proof.ArtifactSHA256 || p.Distribution != declaration.Install.Distribution || policy.Scope.Kind != "install" || policy.Scope.ID != proof.JobID {
		return zero, errors.New("P4_INSTALL_POLICY_IDENTITY_MISMATCH")
	}
	authorize := func(run context.Context) error {
		current, e := c.cfg.NativeAPKAuthorize(run, proof)
		if e != nil || !reflect.DeepEqual(current, declaration) {
			return errors.New("P4_INSTALL_AUTHORITY_LOST")
		}
		// Recheck independent repository/budget authority throughout acquisition.
		currentPolicy, e := c.cfg.NativeV2.apkPolicy(run, proof, current)
		if e != nil || !reflect.DeepEqual(currentPolicy, policy) {
			return errors.New("P4_INSTALL_POLICY_CHANGED")
		}
		return run.Err()
	}
	ctx = context.WithValue(ctx, nativeAPKProgressKey{}, func(run context.Context, phase runtimeprovider.NativeAPKPhase) error {
		report := proof
		report.Phase = phase
		current, e := c.cfg.NativeAPKAuthorize(run, report)
		if e != nil || !reflect.DeepEqual(current, declaration) {
			return errors.New("P4_INSTALL_PROGRESS_DENIED")
		}
		return run.Err()
	})
	published, err := c.installNativeV2FromRepositories(ctx, p, declaration.Install, policy.Scope, policy.Repositories, authorize)
	if err != nil {
		return zero, err
	}
	if err = reportNativeAPKPhase(ctx, runtimeprovider.APKPublication); err != nil {
		return zero, runtimeprovider.NewNativeAPKFailure(runtimeprovider.APKPublication, err)
	}
	if err = authorize(ctx); err != nil {
		return zero, runtimeprovider.NewNativeAPKFailure(runtimeprovider.APKPublication, err)
	}
	return nar.NativeAPKPublication{AppID: proof.AppID, ArtifactSHA256: proof.ArtifactSHA256, ProviderID: proof.ProviderID, RevisionSHA256: published.Revision, RootSHA256: published.RootDigest}, nil
}

type nativeAPKProgressKey struct{}

func reportNativeAPKPhase(ctx context.Context, phase runtimeprovider.NativeAPKPhase) error {
	if f, ok := ctx.Value(nativeAPKProgressKey{}).(func(context.Context, runtimeprovider.NativeAPKPhase) error); ok {
		return f(ctx, phase)
	}
	return ctx.Err()
}
