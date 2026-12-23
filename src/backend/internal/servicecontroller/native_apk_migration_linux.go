//go:build linux

package servicecontroller

import (
	"context"
	"errors"
	"reflect"
	"strings"

	"nelvi/internal/nar"
	"nelvi/internal/runtimeprovider"
)

func nativeV2APKMigrator(u unixNativeV2Runtime, load func(context.Context) (NativeV2DeploymentPolicy, error)) func(context.Context, string, nar.NativeAPKPublication) (nar.NativeAPKPublication, error) {
	return func(ctx context.Context, job string, receipt nar.NativeAPKPublication) (out nar.NativeAPKPublication, err error) {
		policy, err := load(ctx)
		if err != nil {
			return out, err
		}
		if err = policy.validate(); err != nil {
			return out, err
		}
		// Supply the independent release policy, never repository keys supplied
		// by a caller or by the previously published application.
		keys := make(map[string][]nativeV2RepositoryKey, len(policy.Repositories))
		for _, repo := range policy.Repositories {
			keys[repo.ID] = repo.Keys
		}
		in := struct {
			Receipt         nar.NativeAPKPublication
			Job, Base       string
			ApprovedKeys    map[string][]nativeV2RepositoryKey
			Limits          nativeV2Limits
			MaxInput, MaxDB int64
			Budget          struct{ Bytes, Inodes uint64 }
		}{Receipt: receipt, Job: job, Base: strings.TrimPrefix(policy.RuntimeImageID, "sha256:"), ApprovedKeys: keys, Limits: policy.InstallLimits, MaxInput: policy.MaxInput, MaxDB: policy.MaxDB}
		in.Budget.Bytes, in.Budget.Inodes = policy.StorageBytes, policy.StorageInodes
		if err = u.call(ctx, nativeV2ControlRoot+"/migrate", in, &out); err != nil {
			return nar.NativeAPKPublication{}, err
		}
		current, err := load(ctx)
		if err != nil || !reflect.DeepEqual(current, policy) || !validNativeMigrationResult(receipt, out) {
			return nar.NativeAPKPublication{}, errors.New("NATIVE_MIGRATION_AUTHORITY_CHANGED")
		}
		return out, ctx.Err()
	}
}

func (c *DockerController) MigrateNativeAPK(ctx context.Context, proof runtimeprovider.NativeAPKInstallProof) (nar.NativeAPKPublication, error) {
	var zero nar.NativeAPKPublication
	if !validNativeMigrationInput(proof) || proof.ProviderID != c.cfg.NativeProviderID || proof.Generation != c.cfg.NativeGeneration || c.cfg.NativeAPKAuthorize == nil || c.cfg.NativeV2 == nil || c.cfg.NativeV2.migrateAPK == nil {
		return zero, errors.New("NATIVE_MIGRATION_AUTHORITY_REQUIRED")
	}
	if err := c.lockNativeOperation(ctx); err != nil {
		return zero, err
	}
	defer c.mu.Unlock()
	if err := c.nativeV2Ready(ctx); err != nil {
		return zero, err
	}
	declaration, err := c.cfg.NativeAPKAuthorize(ctx, proof)
	if err != nil || declaration.AppID != proof.AppID || declaration.ArtifactSHA256 != proof.ArtifactSHA256 || declaration.Runtime.ValidateInstall(declaration.Install) != nil {
		return zero, errors.New("NATIVE_MIGRATION_AUTHORITY_REQUIRED")
	}
	out, err := c.cfg.NativeV2.migrateAPK(ctx, proof.JobID, *proof.Migration)
	if err != nil {
		return zero, err
	}
	if err = c.nativeV2Ready(ctx); err != nil {
		return zero, err
	}
	current, err := c.cfg.NativeAPKAuthorize(ctx, proof)
	if err != nil || !reflect.DeepEqual(current, declaration) {
		return zero, errors.New("NATIVE_MIGRATION_AUTHORITY_LOST")
	}
	return out, nil
}
