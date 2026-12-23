//go:build linux

package servicecontroller

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"

	"nelvi/internal/nar"
	"nelvi/internal/networkgateway"
	"nelvi/internal/runtimeprovider"
)

// These are controller-internal, independently approved repository inputs.
// A NAR declares only logical IDs. Neither its publisher nor its manifest
// may supply these URLs or trust keys. A canonical Core authority must supply
// this exact policy and the live job authorization callback.
type nativeV2RepositoryAuthority struct {
	ID, BaseURL string
	Keys        []nativeV2RepositoryKey
}
type nativeV2RepositoryKey struct {
	Name, Digest string
	data         string
}
type nativeV2SelectedPackage struct {
	Repository, Name, Version, Architecture, Checksum string
	Size                                              int64
}
type nativeV2Selection struct {
	Snapshot string
	Packages []nativeV2SelectedPackage
}

var nativeV2APKName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9+_.-]{0,127}$`)
var nativeV2APKVersion = regexp.MustCompile(`^[0-9][a-zA-Z0-9+_.-]{0,127}$`)
var nativeV2APKKey = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9@_.-]{0,127}\.rsa\.pub$`)

func nativeV2LocalKeyValid(k nativeV2RepositoryKey) bool {
	if len(k.data) == 0 || len(k.data) > 8192 {
		return false
	}
	h := sha256.Sum256([]byte(k.data))
	return hex.EncodeToString(h[:]) == k.Digest
}

// Repository bases are independently configured HTTPS directory URLs; the
// only paths derived from a solver response are validated archive filenames.
func nativeV2RepoBase(raw string) (string, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.Hostname() == "" || (u.Port() != "" && u.Port() != "443") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || strings.ContainsAny(u.Path, "\\%\r\n\t ") {
		return "", errors.New("P4_REPOSITORY_BASE_INVALID")
	}
	base := strings.TrimSuffix(u.Path, "/")
	if base == "" || base == "/" || path.Clean(base) != base {
		return "", errors.New("P4_REPOSITORY_BASE_INVALID")
	}
	u.Path = base
	return u.String(), nil
}

func nativeV2RepositoryInputs(s nar.NativeInstallSpec, arch string, authorities []nativeV2RepositoryAuthority) (map[string]nativeV2RepositoryAuthority, map[string]string, error) {
	bad := errors.New("P4_REPOSITORY_AUTHORITY_MISMATCH")
	if s.Validate() != nil || (arch != "x86_64" && arch != "aarch64") || len(authorities) != len(s.Repositories) {
		return nil, nil, bad
	}
	repos := map[string]nativeV2RepositoryAuthority{}
	allowed := map[string]bool{}
	for _, id := range s.Repositories {
		allowed[id] = true
	}
	urls := map[string]string{}
	for _, repo := range authorities {
		if !allowed[repo.ID] || len(repo.Keys) == 0 || len(repo.Keys) > 64 {
			return nil, nil, bad
		}
		if _, ok := repos[repo.ID]; ok {
			return nil, nil, bad
		}
		base, e := nativeV2RepoBase(repo.BaseURL)
		if e != nil {
			return nil, nil, e
		}
		repo.BaseURL = base
		urls[repo.ID+":index"] = base + "/" + arch + "/APKINDEX.tar.gz"
		keys := map[string]bool{}
		for _, k := range repo.Keys {
			if !nativeV2APKKey.MatchString(k.Name) || !containerIDPattern.MatchString(k.Digest) || !nativeV2LocalKeyValid(k) || keys[k.Name] {
				return nil, nil, bad
			}
			keys[k.Name] = true
		}
		repos[repo.ID] = repo
	}
	return repos, urls, nil
}

func (s nativeV2Selection) validate(manifest nar.NativeInstallSpec, arch string, max int64) error {
	bad := errors.New("P4_RESOLUTION_SELECTION_INVALID")
	if !containerIDPattern.MatchString(s.Snapshot) || len(s.Packages) == 0 || len(s.Packages) > 4096 || max <= 0 {
		return bad
	}
	repos := map[string]bool{}
	for _, id := range manifest.Repositories {
		repos[id] = true
	}
	names := map[string]bool{}
	for _, p := range s.Packages {
		check, e := base64.StdEncoding.DecodeString(strings.TrimPrefix(p.Checksum, "Q1"))
		if !repos[p.Repository] || !nativeV2APKName.MatchString(p.Name) || !nativeV2APKVersion.MatchString(p.Version) || (p.Architecture != arch && p.Architecture != "noarch") || names[p.Name] || !strings.HasPrefix(p.Checksum, "Q1") || e != nil || len(check) != 20 || p.Size <= 0 || p.Size > max {
			return bad
		}
		names[p.Name] = true
		max -= p.Size
	}
	for _, root := range manifest.Packages {
		if !names[root] {
			return bad
		}
	}
	return nil
}

// The controller's temporary download staging is not a second shared cache.
// It retains one exact copy of the input bytes for both private transfers;
// the runtime's existing content-addressed cache remains canonical.
type nativeV2APKDownloads struct {
	dir       string
	remaining int64
	files     map[string]string
}

func (d *nativeV2APKDownloads) fetch(ctx context.Context, source func(context.Context, string) (io.ReadCloser, error), id, expected string, size int64) (string, error) {
	bad := errors.New("P4_ACQUISITION_INPUT_MISMATCH")
	if source == nil || ctx.Err() != nil || d.remaining <= 0 || size < 0 || size > d.remaining {
		return "", bad
	}
	stream, e := source(ctx, id)
	if e != nil {
		return "", e
	}
	if stream == nil {
		return "", bad
	}
	defer stream.Close()
	file, e := os.CreateTemp(d.dir, "blob-")
	if e != nil {
		return "", e
	}
	keep := false
	defer func() {
		file.Close()
		if !keep {
			_ = os.Remove(file.Name())
		}
	}()
	limit := d.remaining
	if size > 0 {
		limit = size
	}
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(file, h), io.LimitReader(stream, limit+1))
	if e != nil {
		return "", e
	}
	hash := hex.EncodeToString(h.Sum(nil))
	if n <= 0 || n > limit || (size > 0 && n != size) || (expected != "" && hash != expected) || ctx.Err() != nil {
		return "", bad
	}
	if e = file.Close(); e != nil {
		return "", e
	}
	d.remaining -= n
	if _, ok := d.files[hash]; !ok {
		d.files[hash] = file.Name()
		keep = true
	}
	return hash, nil
}
func (d *nativeV2APKDownloads) source(ctx context.Context, id string) (io.ReadCloser, error) {
	p, ok := d.files[id]
	if !ok || ctx.Err() != nil {
		return nil, errors.New("P4_ACQUISITION_BLOB_UNAVAILABLE")
	}
	return os.Open(p)
}

// Acquire approved keys and signed indexes, resolve in the isolated native
// APK worker, fetch exactly the selected packages, derive the immutable plan
// ID through the manager's canonical implementation and invoke the existing
// verified installer. Every operation stays on the same scoped gateway lease.
// Core retains the existing install dispatch and commit authority.
func (c *DockerController) installNativeV2FromRepositories(ctx context.Context, p nativeV2InstallRequest, manifest nar.NativeInstallSpec, scope networkgateway.NativeGatewayScope, authorities []nativeV2RepositoryAuthority, authorize func(context.Context) error) (out nativeV2Publication, result error) {
	phase := runtimeprovider.APKAuthority
	defer func() {
		if result != nil {
			result = runtimeprovider.NewNativeAPKFailure(phase, result)
		}
	}()
	advance := func(run context.Context, next runtimeprovider.NativeAPKPhase) error {
		phase = next
		return reportNativeAPKPhase(run, next)
	}
	if !nativeV2JobID.MatchString(p.Job) || !containerIDPattern.MatchString(p.Artifact) || !containerIDPattern.MatchString(p.Base) || p.Revision != "" || len(p.Plan) != 0 || len(p.ApprovedKeys) != 0 || p.Distribution != manifest.Distribution || p.MaxInput <= 0 || p.MaxInput > 1<<30 || p.MaxDB <= 0 || p.MaxDB > 1<<30 || p.Budget.Bytes == 0 || p.Budget.Inodes == 0 {
		return out, errors.New("P4_RESOLUTION_INPUT_INVALID")
	}
	repos, urls, e := nativeV2RepositoryInputs(manifest, p.Architecture, authorities)
	if e != nil {
		return out, e
	}
	if e = advance(ctx, runtimeprovider.APKGateway); e != nil {
		return out, e
	}
	result = c.withNativeV2InstallScope(ctx, p.Job, scope, authorize, func(run context.Context, u unixNativeV2Runtime, lease *networkgateway.NativeGatewayLease) (result error) {
		if e := advance(run, runtimeprovider.APKIndexes); e != nil {
			return e
		}
		source, e := lease.NativeAPKRepositorySource(urls)
		if e != nil {
			return e
		}
		dir, e := os.MkdirTemp(c.cfg.TempDir, "native-apk-resolution-")
		if e != nil {
			return e
		}
		defer func() { result = errors.Join(result, os.RemoveAll(dir)) }()
		downloads := nativeV2APKDownloads{dir: dir, remaining: p.MaxInput, files: map[string]string{}}
		// Use the existing opaque private Plan schema; canonicalization and hashing
		// remain solely in the runtime manager. No parallel revision implementation.
		plan := map[string]any{"App": p.App, "ArtifactDigest": p.Artifact, "RuntimeBaseDigest": p.Base, "Architecture": p.Architecture, "Distribution": p.Distribution, "RequestedPackages": manifest.Packages, "Launcher": manifest.Launcher}
		keys := map[string][]map[string]string{}
		snapshots := []map[string]any{}
		for _, id := range manifest.Repositories {
			repo := repos[id]
			for _, k := range repo.Keys {
				hash, e := downloads.fetch(run, func(ctx context.Context, _ string) (io.ReadCloser, error) {
					if err := ctx.Err(); err != nil {
						return nil, err
					}
					return io.NopCloser(strings.NewReader(k.data)), nil
				}, id+":key:"+k.Name, k.Digest, int64(len(k.data)))
				if e != nil {
					return e
				}
				keys[id] = append(keys[id], map[string]string{"Name": k.Name, "Digest": hash})
			}
			hash, e := downloads.fetch(run, source, id+":index", "", 0)
			if e != nil {
				return e
			}
			snapshots = append(snapshots, map[string]any{"ID": id, "IndexDigest": hash, "Keys": keys[id]})
		}
		plan["Repositories"] = snapshots
		p.ApprovedKeys, e = json.Marshal(keys)
		if e != nil {
			return e
		}
		p.Plan, e = json.Marshal(plan)
		if e != nil {
			return e
		}
		if e = p.matchesManifestPlan(manifest, false); e != nil {
			return e
		}
		if e = advance(run, runtimeprovider.APKResolve); e != nil {
			return e
		}
		var selected nativeV2Selection
		if e = u.transferAPK(run, p, downloads.source, false, &selected); e != nil {
			return e
		}
		if e = selected.validate(manifest, p.Architecture, downloads.remaining); e != nil {
			return e
		}
		if e = advance(run, runtimeprovider.APKDownload); e != nil {
			return e
		}
		archiveURLs := map[string]string{}
		for _, pkg := range selected.Packages {
			archiveURLs[pkg.Name] = repos[pkg.Repository].BaseURL + "/" + p.Architecture + "/" + pkg.Name + "-" + pkg.Version + ".apk"
		}
		source, e = lease.NativeAPKRepositorySource(archiveURLs)
		if e != nil {
			return e
		}
		packages := []map[string]string{}
		for _, pkg := range selected.Packages {
			hash, e := downloads.fetch(run, source, pkg.Name, "", pkg.Size)
			if e != nil {
				return e
			}
			packages = append(packages, map[string]string{"Name": pkg.Name, "Version": pkg.Version, "Repository": pkg.Repository, "Digest": hash})
		}
		plan["Packages"] = packages
		p.Plan, e = json.Marshal(plan)
		if e != nil {
			return e
		}
		if e = p.matchesManifest(manifest); e != nil {
			return e
		}
		if e = advance(run, runtimeprovider.APKRevision); e != nil {
			return e
		}
		var identity struct{ Revision, Snapshot string }
		if e = u.call(run, nativeV2InstallPath+"/revision-id", p, &identity); e != nil {
			return e
		}
		if !containerIDPattern.MatchString(identity.Revision) || identity.Snapshot != selected.Snapshot {
			return errors.New("P4_RESOLUTION_REVISION_INVALID")
		}
		p.Revision = identity.Revision
		if e = lease.Check(); e != nil {
			return e
		}
		if e = advance(run, runtimeprovider.APKInstall); e != nil {
			return e
		}
		out, e = u.install(run, p, downloads.source)
		return e
	})
	if result != nil {
		return nativeV2Publication{}, result
	}
	return out, nil
}
