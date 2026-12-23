//go:build linux

package servicecontroller

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"
	"runtime"
	"slices"
	"sort"
	"strings"

	"nelvi/internal/nar"
	"nelvi/internal/networkgateway"
	"nelvi/internal/runtimeprovider"
)

// NativeV2DeploymentPolicy is the trusted deployment input to the existing
// controller. It is not accepted from NAR, the browser or a job. The release
// build supplies explicit installation budgets and immutable APK keys.
// RuntimeImageID is the verified system image ID, not a mutable image tag.
type NativeV2DeploymentPolicy struct {
	RuntimeImageID              string
	Repositories                []NativeV2RepositoryAuthority
	InstallLimits               NativeV2InstallLimits
	MaxInput, MaxDB             int64
	StorageBytes, StorageInodes uint64
	// App I/O limits are separately supplied by deployment authority; worker
	// budgets must never silently become application defaults.
	SessionReadBPS, SessionWriteBPS int64
}

// These aliases expose the existing resolver inputs without a second schema.
type NativeV2RepositoryAuthority = nativeV2RepositoryAuthority
type NativeV2RepositoryKey = nativeV2RepositoryKey
type NativeV2InstallLimits = nativeV2Limits

func (p NativeV2DeploymentPolicy) validate() error {
	bad := errors.New("P4_DEPLOYMENT_POLICY_INVALID")
	l := p.InstallLimits
	if !strings.HasPrefix(p.RuntimeImageID, "sha256:") || !containerIDPattern.MatchString(strings.TrimPrefix(p.RuntimeImageID, "sha256:")) || len(p.Repositories) == 0 || len(p.Repositories) > 16 || l.Memory <= 0 || l.CPUQuota <= 0 || l.CPUPeriod < 1000 || l.CPUPeriod > 1000000 || l.Tasks <= 0 || l.ReadBPS <= 0 || l.WriteBPS <= 0 || p.MaxInput <= 0 || p.MaxInput > 1<<30 || p.MaxDB <= 0 || p.MaxDB > 1<<30 || p.StorageBytes == 0 || p.StorageBytes > 1<<63-1 || p.StorageInodes == 0 || p.StorageInodes > 1<<63-1 || p.SessionReadBPS <= 0 || p.SessionWriteBPS <= 0 {
		return bad
	}
	// Reuse the canonical signed request validator and repository input validator.
	ids := make([]string, 0, len(p.Repositories))
	for _, r := range p.Repositories {
		ids = append(ids, r.ID)
	}
	spec := nar.NativeInstallSpec{BaseContract: nar.NativeRuntimeContractV2, Distribution: "alpine:3.22", Repositories: ids, Packages: []string{"busybox"}, Launcher: []string{"/usr/bin/busybox"}}
	_, urls, err := nativeV2RepositoryInputs(spec, "x86_64", p.Repositories)
	if err != nil {
		return bad
	}
	if _, err = nativeV2RepositoryHosts(urls); err != nil {
		return bad
	}
	return nil
}

func nativeV2RepositoryHosts(urls map[string]string) ([]string, error) {
	hosts := map[string]bool{}
	for _, raw := range urls {
		u, e := url.Parse(raw)
		if e != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.Hostname() == "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Path == "" || (u.Port() != "" && u.Port() != "443") {
			return nil, errors.New("P4_DEPLOYMENT_REPOSITORY_URL_INVALID")
		}
		hosts[u.Hostname()] = true
	}
	out := make([]string, 0, len(hosts))
	for h := range hosts {
		out = append(out, h)
	}
	sort.Strings(out)
	// Reuse the gateway's actual DNS-name policy; no independent allowlist rules.
	scope := networkgateway.NativeGatewayScope{Kind: "install", ID: "policy-validation", Denied: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Repositories: out}
	if err := scope.Validate(); err != nil {
		return nil, err
	}
	return out, nil
}

// derive binds only the signed roots/repository IDs to independently trusted
// deployment settings. Current guard evidence is passed from the real guard
// loader. No manifest field can widen hosts, limits or key authority.
func (p NativeV2DeploymentPolicy) derive(proof runtimeprovider.NativeAPKInstallProof, d nar.NativeInstallDeclaration, arch string, denied []netip.Prefix) (nativeAPKPreparationPolicy, error) {
	var out nativeAPKPreparationPolicy
	if err := p.validate(); err != nil {
		return out, err
	}
	if !proof.Valid() || proof.AppID != d.AppID || proof.ArtifactSHA256 != d.ArtifactSHA256 || d.Runtime.ValidateInstall(d.Install) != nil {
		return out, errors.New("P4_DEPLOYMENT_DECLARATION_INVALID")
	}
	byID := map[string]nativeV2RepositoryAuthority{}
	for _, r := range p.Repositories {
		byID[r.ID] = r
	}
	for _, id := range d.Install.Repositories {
		r, ok := byID[id]
		if !ok {
			return out, errors.New("P4_REPOSITORY_NOT_APPROVED")
		}
		r.Keys = slices.Clone(r.Keys)
		out.Repositories = append(out.Repositories, r)
	}
	_, urls, e := nativeV2RepositoryInputs(d.Install, arch, out.Repositories)
	if e != nil {
		return nativeAPKPreparationPolicy{}, e
	}
	hosts, e := nativeV2RepositoryHosts(urls)
	if e != nil {
		return nativeAPKPreparationPolicy{}, e
	}
	out.Scope = networkgateway.NativeGatewayScope{Kind: "install", ID: proof.JobID, Denied: slices.Clone(denied), Repositories: hosts}
	if e = out.Scope.Validate(); e != nil {
		return nativeAPKPreparationPolicy{}, e
	}
	out.Request = nativeV2InstallRequest{Job: proof.JobID, App: d.AppID, Artifact: d.ArtifactSHA256, Base: strings.TrimPrefix(p.RuntimeImageID, "sha256:"), Architecture: arch, Distribution: d.Install.Distribution, Limits: p.InstallLimits, MaxInput: p.MaxInput, MaxDB: p.MaxDB}
	out.Request.Budget.Bytes = p.StorageBytes
	out.Request.Budget.Inodes = p.StorageInodes
	return out, nil
}

// The verified deployment supplies the current policy on each authorization
// check. A changed policy or guard inventory causes the existing install lease
// to fail closed. No static fallback or application-supplied URLs are used.
func nativeV2APKPolicy(load func(context.Context) (NativeV2DeploymentPolicy, error)) func(context.Context, runtimeprovider.NativeAPKInstallProof, nar.NativeInstallDeclaration) (nativeAPKPreparationPolicy, error) {
	return func(ctx context.Context, proof runtimeprovider.NativeAPKInstallProof, d nar.NativeInstallDeclaration) (nativeAPKPreparationPolicy, error) {
		var zero nativeAPKPreparationPolicy
		if load == nil || ctx.Err() != nil {
			return zero, errors.New("P4_DEPLOYMENT_POLICY_UNAVAILABLE")
		}
		policy, e := load(ctx)
		if e != nil {
			return zero, e
		}
		_, denied, _, verify, e := networkgateway.LoadManagedEgress(ctx)
		if e != nil {
			return zero, e
		}
		arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
		out, e := policy.derive(proof, d, arch, denied)
		if e != nil {
			return zero, e
		}
		if e = verify(ctx); e != nil {
			return zero, e
		}
		return out, nil
	}
}

// Use the manager's persisted verified plan and the current independently
// authorized repository policy. The manager owns canonical plan hashing;
// controller checks only the fields needed to bind identity and authority.
type nativeV2RevisionResolution struct {
	Identity nativeV2Identity `json:"identity"`
	Plan     json.RawMessage  `json:"plan"`
}

func (p NativeV2DeploymentPolicy) resolvePublished(s runtimeprovider.Session, evidence nativeV2RevisionResolution) (NativeV2Resolution, error) {
	var out NativeV2Resolution
	bad := errors.New("P8_PUBLISHED_REVISION_AUTHORITY_MISMATCH")
	if s.Native == nil || s.Native.Spec.ValidateAPKRuntime() != nil || !containerIDPattern.MatchString(s.Native.RevisionSHA256) || evidence.Identity != nativeV2IdentityFor(s) || p.validate() != nil {
		return out, bad
	}
	var plan struct {
		App, ArtifactDigest, Architecture, Distribution, RuntimeBaseDigest string
		Repositories                                                       []struct {
			ID   string
			Keys []struct{ Name, Digest string }
		}
		RequestedPackages, Launcher []string
	}
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	if json.Unmarshal(evidence.Plan, &plan) != nil || plan.App != s.AppID || plan.ArtifactDigest != s.Native.ArtifactSHA256 || plan.RuntimeBaseDigest != strings.TrimPrefix(p.RuntimeImageID, "sha256:") || arch == "" || plan.Architecture != arch {
		return out, bad
	}
	allowed := map[string]NativeV2RepositoryAuthority{}
	for _, r := range p.Repositories {
		allowed[r.ID] = r
	}
	ids := make([]string, 0, len(plan.Repositories))
	for _, repo := range plan.Repositories {
		a, ok := allowed[repo.ID]
		if !ok || len(repo.Keys) == 0 {
			return out, bad
		}
		ids = append(ids, repo.ID)
		for _, key := range repo.Keys {
			if !slices.ContainsFunc(a.Keys, func(k NativeV2RepositoryKey) bool { return k.Name == key.Name && k.Digest == key.Digest }) {
				return out, bad
			}
		}
	}
	declaration := nar.NativeInstallSpec{BaseContract: nar.NativeRuntimeContractV2, Distribution: plan.Distribution, Repositories: ids, Packages: plan.RequestedPackages, Launcher: plan.Launcher}
	if declaration.Validate() != nil {
		return out, bad
	}
	return NativeV2Resolution{Revision: s.Native.RevisionSHA256, Plan: slices.Clone(evidence.Plan), Args: slices.Clone(plan.Launcher), ReadBPS: p.SessionReadBPS, WriteBPS: p.SessionWriteBPS}, nil
}

func nativeV2PublishedResolver(u unixNativeV2Runtime, verify func(context.Context) error, load func(context.Context) (NativeV2DeploymentPolicy, error)) func(context.Context, runtimeprovider.Session) (NativeV2Resolution, error) {
	return func(ctx context.Context, s runtimeprovider.Session) (NativeV2Resolution, error) {
		var out NativeV2Resolution
		if s.Native == nil || verify == nil || load == nil {
			return out, errors.New("P8_RUNTIME_AUTHORITY_REQUIRED")
		}
		if err := verify(ctx); err != nil {
			return out, err
		}
		var evidence nativeV2RevisionResolution
		if err := u.call(ctx, nativeV2ControlRoot+"/revision", nativeV2IdentityFor(s), &evidence); err != nil {
			return out, err
		}
		policy, err := load(ctx)
		if err != nil {
			return out, err
		}
		out, err = policy.resolvePublished(s, evidence)
		if err != nil {
			return NativeV2Resolution{}, err
		}
		if err = verify(ctx); err != nil {
			return NativeV2Resolution{}, err
		}
		return out, ctx.Err()
	}
}
