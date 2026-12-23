package sandbox

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// APKRevisionPlan is local manager evidence, NOT a NAR manifest or a Core
// admission record. A trusted resolver must derive it from a verified artifact,
// approved repository keys and signed indexes. Hashes alone prove no signature.
// This candidate is not an active wire contract; P8/P9 retain canonical authority.
type APKRevisionPlan struct {
	App, ArtifactDigest, Architecture, Distribution, RuntimeBaseDigest string
	Repositories                                                       []APKRepository
	Packages                                                           []APKPackage
	// RequestedPackages is the signed nativeInstall root package set, not
	// the dependency closure. The controller checks it against the NAR.
	RequestedPackages []string
	// Launcher is the exact ordered argument vector from the signed NAPP.
	Launcher []string
}
type APKRepository struct {
	ID, IndexDigest string
	Keys            []APKKey
}
type APKKey struct{ Name, Digest string }
type APKPackage struct{ Name, Version, Repository, Digest string }

var apkName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9+_.-]{0,127}$`)
var apkVersion = regexp.MustCompile(`^[0-9][a-zA-Z0-9+_.-]{0,127}$`)
var apkKeyName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9@_.-]{0,127}\.rsa\.pub$`)
var apkLauncher = regexp.MustCompile(`^/usr/bin/[a-zA-Z0-9][a-zA-Z0-9+_.-]{0,127}$`)

func (p APKRevisionPlan) canonical() (APKRevisionPlan, error) {
	return p.canonicalInput(true)
}

func (p APKRevisionPlan) canonicalInput(resolved bool) (APKRevisionPlan, error) {
	bad := errors.New("P4_INVALID_RESOLUTION")
	if len(p.App) > 128 || !appID.MatchString(p.App) || !digest.MatchString(p.ArtifactDigest) || !digest.MatchString(p.RuntimeBaseDigest) || p.Distribution != "alpine:3.22" || (p.Architecture != "aarch64" && p.Architecture != "x86_64") || len(p.Repositories) == 0 || (resolved && len(p.Packages) == 0) || (!resolved && len(p.Packages) != 0) {
		return p, bad
	}
	if len(p.Launcher) == 0 || len(p.Launcher) > 32 || !apkLauncher.MatchString(p.Launcher[0]) {
		return p, bad
	}
	for _, arg := range p.Launcher {
		if len(arg) > 4096 || !utf8.ValidString(arg) || strings.IndexByte(arg, 0) >= 0 {
			return p, bad
		}
	}
	p.Launcher = append([]string(nil), p.Launcher...)
	p.Repositories = append([]APKRepository(nil), p.Repositories...)
	p.Packages = append([]APKPackage(nil), p.Packages...)
	repos := map[string]bool{}
	for i := range p.Repositories {
		r := &p.Repositories[i]
		if !apkName.MatchString(r.ID) || repos[r.ID] || !digest.MatchString(r.IndexDigest) || len(r.Keys) == 0 {
			return p, bad
		}
		repos[r.ID] = true
		r.Keys = append([]APKKey(nil), r.Keys...)
		sort.Slice(r.Keys, func(i, j int) bool { return r.Keys[i].Name < r.Keys[j].Name })
		for j, k := range r.Keys {
			if !apkKeyName.MatchString(k.Name) || !digest.MatchString(k.Digest) || (j > 0 && r.Keys[j-1].Name == k.Name) {
				return p, bad
			}
		}
	}
	sort.Slice(p.Repositories, func(i, j int) bool { return p.Repositories[i].ID < p.Repositories[j].ID })
	sort.Slice(p.Packages, func(i, j int) bool { return p.Packages[i].Name < p.Packages[j].Name })
	for i, v := range p.Packages {
		if !apkName.MatchString(v.Name) || !apkVersion.MatchString(v.Version) || !repos[v.Repository] || !digest.MatchString(v.Digest) || (i > 0 && p.Packages[i-1].Name == v.Name) {
			return p, bad
		}
	}
	// Do not treat every resolved dependency as an explicitly requested
	// package: that would allow the native solver to accept a superset.
	if len(p.RequestedPackages) == 0 || len(p.RequestedPackages) > 64 {
		return p, bad
	}
	p.RequestedPackages = append([]string(nil), p.RequestedPackages...)
	sort.Strings(p.RequestedPackages)
	for i, name := range p.RequestedPackages {
		if !apkName.MatchString(name) || strings.HasSuffix(name, "+") || strings.HasSuffix(name, "-") || (i > 0 && p.RequestedPackages[i-1] == name) {
			return p, bad
		}
		if !resolved {
			continue
		}
		j := sort.Search(len(p.Packages), func(j int) bool { return p.Packages[j].Name >= name })
		if j == len(p.Packages) || p.Packages[j].Name != name {
			return p, bad
		}
	}
	return p, nil
}

// RevisionID binds the exact resolution, artifact, architecture and runtime
// base. It intentionally does not certify trust, completeness or publication.
func (p APKRevisionPlan) RevisionID() (string, error) {
	c, err := p.canonical()
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(append([]byte("nelvi.native-runtime/v2:apk-revision\x00"), raw...))), nil
}

// OfflineAPKArgs is for a disposable isolated install job ONLY. The job must
// mount the staged input read-only, have a private initialized root and no network.
// It must mount the approved union key directory read-only at rootfs/etc/apk/keys
// (apk keys-dir is relative to --root), after separate per-repository verification.
// Repository indexes and package membership must be verified before assembly.
// Only the signed roots and fixed release-owned runtime roots enter apk's world. APK chooses dependencies
// from the staged signed indexes; the installed database must then exactly
// match the preverified resolved package set. Missing or extra dependencies
// prevent publication. The manager never runs scripts with its own authority.
func (p APKRevisionPlan) OfflineAPKArgs() ([]string, error) {
	c, err := p.canonical()
	if err != nil {
		return nil, err
	}
	args := append(apkOfflinePrefix(c.Architecture), "add")
	args = append(args, apkRuntimeRoots(c.RequestedPackages)...)
	return args, nil
}

func apkOfflinePrefix(arch string) []string {
	return []string{"--root", "/install/rootfs", "--arch", arch, "--keys-dir", "/etc/apk/keys", "--repositories-file", "/install/input/repositories", "--no-network", "--no-cache"}
}
