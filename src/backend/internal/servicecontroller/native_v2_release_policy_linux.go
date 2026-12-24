//go:build linux

package servicecontroller

import (
	"context"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"embed"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"runtime"
	"slices"
	"strings"
)

// Trust originates in the immutable, digest-pinned Alpine image selected by
// the existing Controller build. Only public keys are embedded, not apk or
// other executables from the trust source image.
//
//go:embed native_apk_trust
var nativeV2ReleaseTrust embed.FS

const nativeV2AlpineBase = "https://dl-cdn.alpinelinux.org/alpine/v3.22/"

func nativeV2ReleaseKeys(bundle fs.FS, arch string) ([]NativeV2RepositoryKey, error) {
	bad := errors.New("P4_RELEASE_REPOSITORY_TRUST_UNAVAILABLE")
	if bundle == nil || (arch != "x86_64" && arch != "aarch64") {
		return nil, bad
	}
	marker, err := fs.ReadFile(bundle, "architecture")
	if err != nil || string(marker) != arch+"\n" {
		return nil, bad
	}
	entries, err := fs.ReadDir(bundle, ".")
	if err != nil {
		return nil, bad
	}
	var keys []NativeV2RepositoryKey
	for _, entry := range entries {
		name := entry.Name()
		// The README exists in several languages (README.md, README.de.md, …).
		if (strings.HasPrefix(name, "README.") && strings.HasSuffix(name, ".md")) || name == "architecture" {
			continue
		}
		if !entry.Type().IsRegular() || !nativeV2APKKey.MatchString(name) || len(keys) >= 64 {
			return nil, bad
		}
		data, err := fs.ReadFile(bundle, name)
		if err != nil || len(data) == 0 || len(data) > 8192 || !nativeV2ReleaseRSAKey(data) {
			return nil, bad
		}
		keys = append(keys, NativeV2RepositoryKey{Name: name, Digest: fmt.Sprintf("%x", sha256.Sum256(data)), data: string(data)})
	}
	if len(keys) == 0 {
		return nil, bad
	}
	return keys, nil
}

func nativeV2ReleaseRSAKey(raw []byte) bool {
	block, rest := pem.Decode(raw)
	if block == nil || strings.TrimSpace(string(rest)) != "" || len(block.Headers) != 0 {
		return false
	}
	var key *rsa.PublicKey
	switch block.Type {
	case "PUBLIC KEY":
		public, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return false
		}
		key, _ = public.(*rsa.PublicKey)
	case "RSA PUBLIC KEY":
		var err error
		key, err = x509.ParsePKCS1PublicKey(block.Bytes)
		if err != nil {
			return false
		}
	}
	return key != nil && key.N.BitLen() >= 2048
}

func nativeV2EmbeddedReleaseKeys() ([]NativeV2RepositoryKey, error) {
	bundle, err := fs.Sub(nativeV2ReleaseTrust, "native_apk_trust")
	if err != nil {
		return nil, err
	}
	return nativeV2ReleaseKeys(bundle, map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH])
}

// VerifyNativeV2ReleaseTrust is invoked by the normal managed Controller
// entry point, independently of v2 topology selection. The release image
// must actually contain the immutable keys. No user configuration.
func VerifyNativeV2ReleaseTrust() error {
	_, err := nativeV2EmbeddedReleaseKeys()
	return err
}

func nativeV2ReleasePolicy(bundle fs.FS, image, arch string) (NativeV2DeploymentPolicy, error) {
	keys, err := nativeV2ReleaseKeys(bundle, arch)
	if err != nil {
		return NativeV2DeploymentPolicy{}, err
	}
	var p NativeV2DeploymentPolicy
	// Fixed DEV installation ceilings, within the existing 512 MiB / 1 CPU /
	// 128-task manager cgroup. Native App Containers have no CPU or RAM ceilings;
	// task and I/O policy remain separate.
	p = NativeV2DeploymentPolicy{
		RuntimeImageID: image,
		InstallLimits:  NativeV2InstallLimits{Memory: 1 << 30, CPUQuota: 50000, CPUPeriod: 100000, Tasks: 64, ReadBPS: 32 << 20, WriteBPS: 32 << 20},
		MaxInput:       1 << 30, MaxDB: 64 << 20, StorageBytes: 4 << 30, StorageInodes: 200000,
		SessionReadBPS: 32 << 20, SessionWriteBPS: 32 << 20,
	}
	for _, id := range []string{"main", "community"} {
		p.Repositories = append(p.Repositories, NativeV2RepositoryAuthority{ID: id, BaseURL: nativeV2AlpineBase + id, Keys: slices.Clone(keys)})
	}
	if err := p.validate(); err != nil {
		return NativeV2DeploymentPolicy{}, err
	}
	return p, nil
}

func nativeV2PolicyForImage(image string) (NativeV2DeploymentPolicy, error) {
	bundle, err := fs.Sub(nativeV2ReleaseTrust, "native_apk_trust")
	if err != nil {
		return NativeV2DeploymentPolicy{}, err
	}
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	return nativeV2ReleasePolicy(bundle, image, arch)
}

// A fresh verified system image identity is required for each policy read.
// The v1 environment image, a tag or an app-provided identity is not a fallback.
func nativeV2ReleasePolicyLoader(verify func(context.Context) error, imageID func(context.Context) (string, error)) func(context.Context) (NativeV2DeploymentPolicy, error) {
	return func(ctx context.Context) (NativeV2DeploymentPolicy, error) {
		var zero NativeV2DeploymentPolicy
		if ctx.Err() != nil || verify == nil || imageID == nil {
			return zero, errors.New("P4_DEPLOYMENT_POLICY_UNAVAILABLE")
		}
		if err := verify(ctx); err != nil {
			return zero, err
		}
		image, err := imageID(ctx)
		if err != nil {
			return zero, err
		}
		policy, err := nativeV2PolicyForImage(image)
		if err != nil {
			return zero, err
		}
		if err := verify(ctx); err != nil {
			return zero, err
		}
		again, err := imageID(ctx)
		if err != nil || image != again {
			return zero, errors.New("P4_DEPLOYMENT_IMAGE_CHANGED")
		}
		return policy, ctx.Err()
	}
}
