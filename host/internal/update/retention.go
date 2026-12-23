package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

// Serialize shared release preparation and retirement across the canonical
// mutating host CLI entrypoints, in addition to the per-instance journal lock.
func lockReleaseLifecycleFile(home string) (*os.File, error) {
	dir := filepath.Join(home, "management", "locks")
	if err := hostpath.NoSymlinkPath(dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	fd, err := syscall.Open(filepath.Join(dir, "release-lifecycle.flock"), syscall.O_CREAT|syscall.O_RDWR|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "release-lifecycle.flock")
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
		f.Close()
		return nil, errors.New("UNSAFE_RELEASE_LIFECYCLE_LOCK")
	}
	if err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("CONCURRENT_RELEASE_LIFECYCLE: %w", err)
	}
	// Do not explicitly unlock: a surviving Docker client can inherit this
	// descriptor and must finish before another lifecycle command enters.
	return f, nil
}

func LockReleaseLifecycle(home string) (func(), error) {
	f, err := lockReleaseLifecycleFile(home)
	if err != nil {
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

func LockReleaseLifecycleContext(ctx context.Context, home string) (context.Context, func(), error) {
	f, err := lockReleaseLifecycleFile(home)
	if err != nil {
		return ctx, nil, err
	}
	return engine.WithLifecycleLock(ctx, f), func() { _ = f.Close() }, nil
}

// Keep the small committed journals as audit and image provenance. They are
// the existing authority for release retention, not another registry.
func committedHistory(reg instances.Registry, id string) ([]DurableJournal, error) {
	base, err := reg.Dir(id)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(base, "maintenance", "history")
	if err = hostpath.NoSymlinkPath(dir); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []DurableJournal
	for _, e := range entries {
		if !operationRe.MatchString(e.Name()) {
			continue
		}
		if !e.IsDir() {
			return nil, errors.New("RELEASE_HISTORY_UNSAFE")
		}
		path := filepath.Join(dir, e.Name())
		if err = hostpath.NoSymlinkPath(path); err != nil {
			return nil, err
		}
		raw, err := hostpath.SafeFile(filepath.Join(path, "journal.json"))
		if err != nil {
			return nil, err
		}
		var j DurableJournal
		if json.Unmarshal(raw, &j) != nil || j.validate() != nil || j.Phase != Committed || j.InstanceID != id || j.OperationID != e.Name() {
			return nil, errors.New("RELEASE_HISTORY_INVALID")
		}
		out = append(out, j)
	}
	return out, nil
}

// A variant can become active more than once. Select the most recent
// committed receipt; identical timestamps are ambiguous and stop retirement.
func latestCommittedTarget(history []DurableJournal, target string) (*DurableJournal, error) {
	var latest *DurableJournal
	var at time.Time
	for _, h := range history {
		if h.TargetRelease != target {
			continue
		}
		t, e := time.Parse(time.RFC3339Nano, h.UpdatedAt)
		if e != nil {
			return nil, e
		}
		if latest == nil || t.After(at) {
			copy := h
			latest = &copy
			at = t
		} else if t.Equal(at) {
			return nil, errors.New("RETENTION_ACTIVE_HISTORY_AMBIGUOUS")
		}
	}
	return latest, nil
}

type retainedImage struct{ Repo, Component, Release, ID, ExactTag, SourceSHA256, CanonicalTag, ImageVersion string }

func (im retainedImage) labelVersion() string {
	if im.ImageVersion != "" {
		return im.ImageVersion
	}
	return im.Release
}

func journalImages(j DurableJournal) []retainedImage {
	images := []retainedImage{{Repo: "nelvi-native-runtime", Component: "native-runtime-base", Release: j.TargetRelease, ID: j.NativeRuntimeImageID}, {Repo: "nelvi-service-controller", Component: "service-controller", Release: j.TargetRelease, ID: j.ControllerImageID}, {Repo: "nelvi-terminal-runtime", Component: "terminal-runtime", Release: j.TargetRelease, ID: j.TerminalImageID}, {Repo: "nelvi-dind-engine", Component: "dind-engine", Release: j.TargetRelease, ID: j.DinDImageID}}
	if j.ControllerArtifact {
		images[1].ExactTag = ControllerRuntimeTag
	}
	return images
}
func (im retainedImage) tag() string {
	if im.ExactTag != "" {
		return im.ExactTag
	}
	return im.Repo + ":" + im.Release
}

// Candidate tags are nonce-bound, not release tags. Only the exact immutable
// proof in the existing journal authorizes considering them for retirement.
func journalNativeV2Images(j DurableJournal) []retainedImage {
	p := j.NativeV2Candidates
	if p == nil || p.validate(j.InstanceID, j.EngineID, j.TargetRelease, p.Architecture) != nil {
		return nil
	}
	return nativeV2RetainedImages(*p)
}

func nativeV2RetainedImages(p NativeV2Candidates) []retainedImage {
	out := make([]retainedImage, 0, len(p.Images))
	for _, im := range p.Images {
		item := retainedImage{Repo: "nelvi-" + im.Component, Component: im.Component, Release: p.Release, ID: im.ImageID, ExactTag: im.Tag, SourceSHA256: im.SourceSHA256, CanonicalTag: im.canonicalTag(p.Release, p.Architecture)}
		if im.ArtifactSHA256 != "" {
			item.ImageVersion = im.imageVersion(p.Release)
		}
		out = append(out, item)
	}
	return out
}

func protectStagedNativeV2(j DurableJournal, keep map[string]bool) {
	if j.NativeV2Mounts == nil || j.NativeV2Mounts.Staged == nil || j.NativeV2Mounts.validate(j.InstanceID, j.EngineID) != nil {
		return
	}
	for _, im := range j.NativeV2Mounts.Staged.Candidates.Images {
		keep[im.ImageID] = true
	}
}

// Protection is derived from the canonical journals, never from a second
// registry. Open cohort plans can pin a member even before its journal exists.
type retentionPins struct {
	releases, images, instances map[string]bool
}

func newRetentionPins() retentionPins {
	return retentionPins{map[string]bool{}, map[string]bool{}, map[string]bool{}}
}

func (p retentionPins) pinJournal(j DurableJournal) {
	if j.FrontendRuntimeImageID != "" {
		p.images[j.FrontendRuntimeImageID] = true
	}
	if j.ServiceRuntimeImageID != "" {
		p.images[j.ServiceRuntimeImageID] = true
	}
	if j.CoreRuntimeImageID != "" {
		p.images[j.CoreRuntimeImageID] = true
	}
	for _, m := range j.ServiceRuntimeMigrations {
		p.images[m.OriginalImageID] = true
	}
	p.instances[j.InstanceID] = true
	p.releases[j.SourceRelease], p.releases[j.TargetRelease] = true, true
	for _, im := range journalImages(j) {
		if im.ID != "" {
			p.images[im.ID] = true
		}
	}
	for _, proof := range j.ReleaseImageProofs {
		p.images[proof.ID] = true
		p.releases[proof.Release] = true
	}
	if j.NativeV2Candidates != nil {
		p.pinCandidates(*j.NativeV2Candidates)
	}
	if j.NativeV2Mounts != nil && j.NativeV2Mounts.Staged != nil {
		p.pinCandidates(j.NativeV2Mounts.Staged.Candidates)
	}
	if j.NativeV2Target != nil {
		p.pinCandidates(j.NativeV2Target.Candidates)
	}
}

func (p retentionPins) pinCandidates(c NativeV2Candidates) {
	p.releases[c.Release] = true
	for _, im := range c.Images {
		p.images[im.ImageID] = true
	}
}

func openRetentionPins(reg instances.Registry) (retentionPins, error) {
	p := newRetentionPins()
	all, err := reg.List()
	if err != nil {
		return p, err
	}
	for _, inst := range all {
		base, err := reg.Dir(inst.ID)
		if err != nil {
			return p, err
		}
		serviceLock := filepath.Join(base, "maintenance", "go-services.lock")
		if err = hostpath.NoSymlinkPath(filepath.Dir(serviceLock)); err != nil {
			return p, err
		}
		if _, err = os.Lstat(serviceLock); err == nil {
			// An interrupted service transition may still use the deployment.
			p.instances[inst.ID] = true
		} else if !os.IsNotExist(err) {
			return p, err
		}
		locked, err := reg.Locked(inst.ID)
		if err != nil {
			return p, err
		}
		if !locked {
			continue
		}
		j, err := (JournalStore{Registry: reg, InstanceID: inst.ID}).Read()
		if err != nil {
			return p, err
		}
		p.pinJournal(j)
	}
	return p, nil
}

// Pin the actual deployed and selected releases, including any staged native
// topology recorded by the existing launch contract.
func pinRetentionLaunch(reg instances.Registry, inst instances.Instance, p retentionPins) (string, error) {
	if inst.ActiveRelease == nil || !releaseRe.MatchString(*inst.ActiveRelease) || !releaseRe.MatchString(inst.SelectedRelease) {
		return "", errors.New("RETENTION_RELEASE_SELECTION_UNVERIFIED")
	}
	p.releases[*inst.ActiveRelease], p.releases[inst.SelectedRelease] = true, true
	base, err := reg.Dir(inst.ID)
	if err != nil {
		return "", err
	}
	raw, err := hostpath.SafeFile(filepath.Join(base, "deployment", "launch.json"))
	if err != nil {
		return "", err
	}
	var launch struct {
		Schema, Instance, Release, PreviousRelease, DaemonID, NativeImageID, FrontendRuntimeImageID, CoreRuntimeImageID, ServiceRuntimeImageID, ControllerImageID, TerminalImageID, OuterImageID string
		NativeV2Topology                                                                                                                                                                         *NativeV2Topology
	}
	if json.Unmarshal(raw, &launch) != nil || launch.Schema != "nelvi.host-launch/v1" || launch.Instance != inst.ID || launch.Release != *inst.ActiveRelease || launch.DaemonID == "" {
		return "", errors.New("RETENTION_SHARED_LAUNCH_UNVERIFIED")
	}
	if launch.PreviousRelease != "" {
		if !releaseRe.MatchString(launch.PreviousRelease) {
			return "", errors.New("RETENTION_SHARED_PREVIOUS_UNVERIFIED")
		}
		p.releases[launch.PreviousRelease] = true
	}
	for _, id := range []string{launch.FrontendRuntimeImageID, launch.CoreRuntimeImageID, launch.ServiceRuntimeImageID, launch.ControllerImageID, launch.TerminalImageID, launch.OuterImageID, launch.NativeImageID} {
		if id == "" {
			continue
		}
		if !dockerImageDigest.MatchString(id) {
			return "", errors.New("RETENTION_LAUNCH_IMAGE_UNVERIFIED")
		}
		p.images[id] = true
	}
	if t := launch.NativeV2Topology; t != nil {
		if t.validateCandidates(inst.ID, launch.DaemonID, t.Candidates.Release, t.Candidates.Architecture) != nil {
			return "", errors.New("RETENTION_LAUNCH_TOPOLOGY_UNVERIFIED")
		}
		p.pinCandidates(t.Candidates)
	}
	return launch.PreviousRelease, nil
}

func protectReleaseImageIDs(history []DurableJournal, p retentionPins) {
	for _, h := range history {
		if p.releases[h.TargetRelease] {
			for _, id := range []string{h.CoreRuntimeImageID, h.FrontendRuntimeImageID, h.ServiceRuntimeImageID} {
				if id != "" {
					p.images[id] = true
				}
			}
		}
		for _, im := range append(journalImages(h), journalNativeV2Images(h)...) {
			if p.releases[im.Release] && im.ID != "" {
				p.images[im.ID] = true
			}
		}
		for _, proof := range h.ReleaseImageProofs {
			if p.releases[proof.Release] {
				p.images[proof.ID] = true
			}
		}
		if h.NativeV2Mounts != nil && h.NativeV2Mounts.Staged != nil && p.releases[h.NativeV2Mounts.Staged.Candidates.Release] {
			p.pinCandidates(h.NativeV2Mounts.Staged.Candidates)
		}
		if h.NativeV2Target != nil && p.releases[h.NativeV2Target.Candidates.Release] {
			p.pinCandidates(h.NativeV2Target.Candidates)
		}
	}
}
func olderThan(release, boundary string) bool {
	newer, err := IsNewerRelease(boundary, release)
	return err == nil && newer
}

// Release ordering is product ordering, not variant ordering. Only actual
// committed history may nominate a release for cleanup; keep both exact
// active/previous artifacts even when they share the same product version.
func retiredArtifact(release, active, previous string) bool {
	if previous == "" || release == active || release == previous || !releaseRe.MatchString(release) || !releaseRe.MatchString(previous) || !releaseRe.MatchString(active) {
		return false
	}
	return olderThan(release, previous) || hostpath.ProductVersion(release) == hostpath.ProductVersion(previous)
}

// Persist independently observed source and outer image identities in the
// existing journal. The historical target fields remain canonical for the
// inner target. Capture is optional for pre-existing DEV states lacking proof;
// an unproven image is never a deletion candidate.
type releaseImageProof struct {
	Scope    string `json:"scope"`
	DaemonID string `json:"daemonId"`
	Repo     string `json:"repo"`
	Release  string `json:"release"`
	ID       string `json:"id"`
}

var systemImageComponents = map[string]string{
	"nelvi-native-runtime":     "native-runtime-base",
	"nelvi-service-controller": "service-controller",
	"nelvi-terminal-runtime":   "terminal-runtime",
	"nelvi-dind-engine":        "dind-engine",
}

func (p releaseImageProof) image() retainedImage {
	return retainedImage{Repo: p.Repo, Component: systemImageComponents[p.Repo], Release: p.Release, ID: p.ID}
}
func (p releaseImageProof) valid(j DurableJournal) bool {
	if systemImageComponents[p.Repo] == "" || !dockerImageDigest.MatchString(p.ID) || (p.Release != j.SourceRelease && p.Release != j.TargetRelease) {
		return false
	}
	if p.Scope == "inner" {
		return p.DaemonID == j.EngineID && p.Release == j.SourceRelease && p.Repo != "nelvi-dind-engine"
	}
	return p.Scope == "outer" && p.DaemonID != "" && p.DaemonID != j.EngineID
}

func captureReleaseImageProofs(ctx context.Context, cli engine.Client, j DurableJournal, snapshot engine.Snapshot) []releaseImageProof {
	if cli.InnerContainer != "nelvi-dind-"+j.InstanceID || snapshot.DaemonID != j.EngineID {
		return nil
	}
	daemon, err := cli.Daemon(ctx)
	if err != nil || daemon != j.EngineID {
		return nil
	}
	var proofs []releaseImageProof
	capture := func(scope, daemon, repo, release string, run func(context.Context, ...string) (string, error)) {
		raw, e := run(ctx, "image", "inspect", "--format", `{{.Id}}|{{index .Config.Labels "org.nelvi.component"}}|{{index .Config.Labels "org.nelvi.version"}}|{{.Os}}|{{.Architecture}}`, repo+":"+release)
		if e != nil {
			return
		}
		fields := strings.Split(raw, "|")
		if len(fields) != 5 || fields[1] != systemImageComponents[repo] || fields[2] != release || fields[3] != "linux" || (fields[4] != "amd64" && fields[4] != "arm64") {
			return
		}
		p := releaseImageProof{scope, daemon, repo, release, fields[0]}
		if !p.valid(j) {
			return
		}
		if scope == "inner" && repo == "nelvi-service-controller" {
			c, e := service(snapshot, "nelvi-service-controller")
			if e != nil || c.ImageID != p.ID {
				return
			}
		}
		if scope == "inner" && repo == "nelvi-native-runtime" {
			c, e := service(snapshot, "nelvi-service-controller")
			if e != nil {
				return
			}
			active, e := cli.Inspect(ctx, c.ID)
			if e != nil {
				return
			}
			matched := false
			for _, env := range active.Config.Env {
				if env == "NELVI_NATIVE_RUNTIME_IMAGE_ID="+p.ID {
					matched = true
				}
			}
			if !matched {
				return
			}
		}
		proofs = append(proofs, p)
	}
	for _, repo := range []string{"nelvi-native-runtime", "nelvi-service-controller", "nelvi-terminal-runtime"} {
		capture("inner", daemon, repo, j.SourceRelease, cli.Run)
	}
	actual, e := cli.Daemon(ctx)
	if e != nil || actual != daemon {
		return nil
	}
	outerID, e := cli.DaemonHost(ctx)
	if e != nil || outerID == "" {
		return proofs
	}
	releases := []string{j.SourceRelease}
	if j.TargetRelease != j.SourceRelease {
		releases = append(releases, j.TargetRelease)
	}
	for _, repo := range []string{"nelvi-native-runtime", "nelvi-service-controller", "nelvi-terminal-runtime", "nelvi-dind-engine"} {
		for _, release := range releases {
			capture("outer", outerID, repo, release, cli.RunHost)
		}
	}
	actual, e = cli.DaemonHost(ctx)
	if e != nil || actual != outerID {
		return nil
	}
	return proofs
}

// N-1 is the previous distinct successfully applied artifact, not the
// preceding build number or an unchanged artifact from reconfiguration.
func retentionPlan(j DurableJournal, history []DurableJournal, retainedPrevious ...string) (old []DurableJournal, keep map[string]bool) {
	previous := j.SourceRelease
	if len(retainedPrevious) != 0 {
		previous = retainedPrevious[0]
	}
	keep = map[string]bool{}
	for _, h := range append(append([]DurableJournal(nil), history...), j) {
		if h.EngineID != j.EngineID || h.Project != j.Project || h.Phase != Committed {
			continue
		}
		for _, p := range h.ReleaseImageProofs {
			if p.Scope == "inner" && !retiredArtifact(p.Release, j.TargetRelease, previous) {
				keep[p.ID] = true
			}
		}
		if retiredArtifact(h.TargetRelease, j.TargetRelease, previous) {
			old = append(old, h)
			continue
		}
		protectStagedNativeV2(h, keep)
		for _, im := range append(journalImages(h), journalNativeV2Images(h)...) {
			if im.ID != "" {
				keep[im.ID] = true
			}
		}
	}
	return
}

// The existing native image coordination flock protects build/reference and
// recovery operations against retirement. No force-delete or volume prune.
const retireInnerImageScript = `
set -eu
p=/opt/nelvi/native-image-coordination
r="$p/recovery"
test ! -L "$p" && test -d "$p" && test "$(stat -c %u:%a "$p")" = 0:750
exec 9<"$p"
flock -w 120 9
test ! -L "$p" && test "$(stat -Lc %d:%i "$p")" = "$(stat -Lc %d:%i /proc/self/fd/9)"
test "$(docker info --format '{{.ID}}')" = "$1"
tag="$2"; id="$3"; component="$4"; release="$5"; source="${6-}"; canonical="${7-}"
inventory=$(docker image ls --all --no-trunc --format '{{.Repository}}:{{.Tag}}|{{.ID}}')
# Native candidates built locally may share their exact canonical cache tag.
# Retire only the journal-owned candidate tag, and the canonical alias only
# when it is the final alias of the verified obsolete image. Other aliases
# (including lab and external consumers) are never deleted by this operation.
if test -n "$canonical" && test -n "$source"; then
 if printf '%s\n' "$inventory" | grep -Fxq "$tag|$id" || printf '%s\n' "$inventory" | grep -Fxq "$canonical|$id"; then
  refs=$(docker ps -aq --filter "ancestor=$id"); test -z "$refs" || exit 0
  actual=$(docker image inspect --format '{{.Id}}|{{index .Config.Labels "org.nelvi.component"}}|{{index .Config.Labels "org.nelvi.version"}}|{{index .Config.Labels "org.nelvi.native.runtime-contract"}}|{{index .Config.Labels "org.nelvi.native.v2-source"}}|{{json .RepoDigests}}' "$id")
  expected="$id|$component|$release|nelvi.native-runtime/v2|$source"
  if test "$actual" != "$expected|[]" && test "$actual" != "$expected|null"; then exit 0; fi
  test "$(docker info --format '{{.ID}}')" = "$1"
  if printf '%s\n' "$inventory" | grep -Fxq "$tag|$id"; then
   test "$(docker image inspect --format '{{.Id}}' "$tag")" = "$id"
   docker image rm --no-prune "$tag" >/dev/null
  fi
  inventory=$(docker image ls --all --no-trunc --format '{{.Repository}}:{{.Tag}}|{{.ID}}')
  if printf '%s\n' "$inventory" | grep -Fxq "$canonical|$id"; then
   aliases=$(docker image inspect --format '{{json .RepoTags}}' "$id")
   refs=$(docker ps -aq --filter "ancestor=$id")
   if test "$aliases" = "[\"$canonical\"]" && test -z "$refs"; then
    test "$(docker info --format '{{.ID}}')" = "$1"
    test "$(docker image inspect --format '{{.Id}}' "$canonical")" = "$id"
    docker image rm --no-prune "$canonical" >/dev/null
   fi
  fi
 fi
 exit 0
fi
if printf '%s\n' "$inventory" | grep -Fxq "$tag|$id"; then
 refs=$(docker ps -aq --filter "ancestor=$id")
 test -z "$refs" || exit 0
 actual=$(docker image inspect --format '{{.Id}}|{{index .Config.Labels "org.nelvi.component"}}|{{index .Config.Labels "org.nelvi.version"}}|{{json .RepoTags}}|{{json .RepoDigests}}' "$tag")
 expected="$id|$component|$release|[\"$tag\"]"
 if test "$actual" != "$expected|[]" && test "$actual" != "$expected|null"; then exit 0; fi
 if test -n "$source"; then
  proof=$(docker image inspect --format '{{index .Config.Labels "org.nelvi.native.runtime-contract"}}|{{index .Config.Labels "org.nelvi.native.v2-source"}}' "$id")
  test "$proof" = "nelvi.native-runtime/v2|$source" || exit 0
 fi
 test "$(docker info --format '{{.ID}}')" = "$1"
 docker image rm --no-prune "$id" >/dev/null
fi
if test "$component" = native-runtime-base; then
 inventory=$(docker image ls --all --no-trunc --format '{{.ID}}')
 if printf '%s\n' "$inventory" | grep -Fxq "$id"; then exit 0; fi
 test ! -L "$r" && test -d "$r" && test "$(stat -c %u:%a "$r")" = 0:700
 d="$r/${id#sha256:}"
 if test -e "$d" || test -L "$d"; then
  test ! -L "$d" && test -d "$d" && test "$(stat -c %u:%a "$d")" = 0:700
  for f in "$d/image.tar" "$d/image.sha256"; do
   test ! -L "$f" && test -f "$f" && test "$(stat -c %u:%a "$f")" = 0:600
  done
  entries=$(find "$d" -mindepth 1 -maxdepth 1)
  test "$(printf '%s\n' "$entries" | wc -l)" -eq 2
  rm -- "$d/image.tar" "$d/image.sha256"
  rmdir -- "$d"
 fi
fi
`

// A failed, unpublished preparation may retire only its exact temporary tag.
// Keep the verified canonical image even when no containers use it: another
// retained release, installation or Native Lab may share it.
const retireUnsealedNativeAliasScript = `
set -eu
p=/opt/nelvi/native-image-coordination
test ! -L "$p" && test -d "$p" && test "$(stat -c %u:%a "$p")" = 0:750
exec 9<"$p"
flock -w 120 9
test ! -L "$p" && test "$(stat -Lc %d:%i "$p")" = "$(stat -Lc %d:%i /proc/self/fd/9)"
test "$(docker info --format '{{.ID}}')" = "$1"
tag="$2"; id="$3"; canonical="$4"; component="$5"; release="$6"; source="$7"
inventory=$(docker image ls --all --no-trunc --format '{{.Repository}}:{{.Tag}}|{{.ID}}')
printf '%s\n' "$inventory" | grep -Fxq "$tag|$id" || exit 0
printf '%s\n' "$inventory" | grep -Fxq "$canonical|$id" || exit 0
actual=$(docker image inspect --format '{{.Id}}|{{index .Config.Labels "org.nelvi.component"}}|{{index .Config.Labels "org.nelvi.version"}}|{{index .Config.Labels "org.nelvi.native.runtime-contract"}}|{{index .Config.Labels "org.nelvi.native.v2-source"}}' "$tag")
test "$actual" = "$id|$component|$release|nelvi.native-runtime/v2|$source" || exit 0
refs=$(docker ps -aq --filter "ancestor=$id")
for ref in $refs; do
 test "$(docker inspect --format '{{.Config.Image}}' "$ref")" != "$tag" || exit 0
done
test "$(docker info --format '{{.ID}}')" = "$1"
test "$(docker image inspect --format '{{.Id}}' "$tag")" = "$id"
test "$(docker image inspect --format '{{.Id}}' "$canonical")" = "$id"
docker image rm --no-prune "$tag" >/dev/null
`

func retireUnsealedNativeCandidates(parent context.Context, reg instances.Registry, cli engine.Client, proof NativeV2Candidates) error {
	// A journal may have been published even if its final fsync returned an
	// error. Never remove any of its inputs.
	locked, err := reg.Locked(proof.Instance)
	if err != nil || locked {
		return err
	}
	if proof.DaemonID == "" || cli.InnerContainer != "nelvi-dind-"+proof.Instance || !releaseRe.MatchString(proof.Release) || (proof.Architecture != "amd64" && proof.Architecture != "arm64") {
		return errors.New("NATIVE_ALIAS_CLEANUP_PROOF_INVALID")
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 3*time.Minute)
	defer cancel()
	actual, err := dinDReleaseAuthority(ctx, cli)
	if err != nil || actual != proof.DaemonID {
		return errors.New("NATIVE_ALIAS_CLEANUP_DAEMON_CHANGED")
	}
	cli.Timeout = 3 * time.Minute
	var errs []error
	for _, im := range proof.Images {
		prefix := "nelvi-" + im.Component + ":dev-" + proof.Architecture + "-"
		if (im.Component != "native-runtime-system" && im.Component != "native-gateway-system") || !strings.HasPrefix(im.Tag, prefix) || !nativeV2CandidateNonce.MatchString(strings.TrimPrefix(im.Tag, prefix)) || !dockerImageDigest.MatchString(im.ImageID) || !releaseFileDigest.MatchString(im.SourceSHA256) {
			errs = append(errs, errors.New("NATIVE_ALIAS_CLEANUP_IMAGE_INVALID"))
			continue
		}
		canonical := canonicalNativeImageTag(im.Component, proof.Release, proof.Architecture, im.SourceSHA256)
		if _, e := cli.RunHost(ctx, "exec", cli.InnerContainer, "sh", "-ec", retireUnsealedNativeAliasScript, "nelvi-native-alias-retirement", proof.DaemonID, im.Tag, im.ImageID, canonical, im.Component, proof.Release, im.SourceSHA256); e != nil {
			errs = append(errs, e)
		}
	}
	return errors.Join(errs...)
}

// Legacy launchers are not release-versioned images. Retire only the exact
// original image identities observed in a committed launcher migration. The
// existing image coordination lock serializes this with native image work.
const retireLegacyLauncherScript = `
set -eu
p=/opt/nelvi/native-image-coordination
test ! -L "$p" && test -d "$p" && test "$(stat -c %u:%a "$p")" = 0:750
exec 9<"$p"
flock -w 120 9
test ! -L "$p" && test "$(stat -Lc %d:%i "$p")" = "$(stat -Lc %d:%i /proc/self/fd/9)"
test "$(docker info --format '{{.ID}}')" = "$1"
tag="$2"; id="$3"; nonce="${4-}"
case "$tag" in
 nelvi-core-host-runtime:bookworm-v1|nelvi-managed-service-runtime:bookworm-v1|nelvi-frontend-host-runtime:nginx-1.27-v1|nelvi-frontend-host-runtime:nginx-1.27-v2) ;;
 nelvi-core-host-runtime:bookworm-v2|nelvi-managed-service-runtime:bookworm-v2|nelvi-frontend-host-runtime:nginx-1.27-v3|nelvi-service-controller-runtime:docker28-v1) test -n "$nonce" ;;
 *) exit 1 ;;
esac
inventory=$(docker image ls --all --no-trunc --format '{{.Repository}}:{{.Tag}}|{{.ID}}')
printf '%s\n' "$inventory" | grep -Fxq "$tag|$id" || exit 0
refs=$(docker ps -aq --filter "ancestor=$id")
test -z "$refs" || exit 0
actual=$(docker image inspect --format '{{.Id}}|{{json .RepoTags}}|{{json .RepoDigests}}' "$tag")
expected="$id|[\"$tag\"]"
if test "$actual" != "$expected|[]" && test "$actual" != "$expected|null"; then exit 0; fi
if test "$tag" = nelvi-managed-service-runtime:bookworm-v1; then
 test "$(docker image inspect --format '{{index .Config.Labels "org.nelvi.runtime-contract"}}' "$id")" = nelvi.managed-services/v1 || exit 0
fi
if test -n "$nonce"; then
 test "$(docker image inspect --format '{{index .Config.Labels "org.nelvi.preparation.build"}}' "$id")" = "$nonce" || exit 0
fi
test "$(docker info --format '{{.ID}}')" = "$1"
docker image rm --no-prune "$id" >/dev/null
`

func retainLegacyLaunchers(ctx context.Context, cli engine.Client, j DurableJournal, history []DurableJournal, pins retentionPins, retainedLaunchers map[string]string, previous string) error {
	// Both retained deployment generations must support artifact references.
	// The first migration therefore preserves the original launcher for N-1.
	for _, release := range []string{previous, j.TargetRelease} {
		if retainedLaunchers[release] != runtimeLauncherV2 {
			return nil
		}
	}
	candidates := map[string]string{}
	for _, h := range history {
		if h.EngineID != j.EngineID || h.Project != j.Project || h.RuntimeLauncher != runtimeLauncherV2 {
			continue
		}
		for name, migration := range h.ServiceRuntimeMigrations {
			id := migration.OriginalImageID
			if migration.ContainerID == "" || !dockerImageDigest.MatchString(id) || pins.images[id] {
				continue
			}
			tag := serviceRuntimeTag
			if name == "nelvi-core" {
				tag = coreRuntimeTagV1
			}
			if name == "nelvi-frontend" {
				if h.FrontendOriginalTag == instances.FrontendRuntimeV3 || !validFrontendTag(h.FrontendOriginalTag) || pins.releases[h.SourceRelease] || !retiredArtifact(h.SourceRelease, j.TargetRelease, previous) {
					continue
				}
				tag = h.FrontendOriginalTag
			}
			// Multiple histories may contain the same tag with different IDs.
			// Inspect the exact observed pair independently; never guess ownership.
			candidates[tag+"|"+id] = tag
		}
	}
	var failures []error
	for pair, tag := range candidates {
		id := strings.TrimPrefix(pair, tag+"|")
		if _, err := cli.RunHost(ctx, "exec", cli.InnerContainer, "sh", "-ec", retireLegacyLauncherScript, "nelvi-retention-launcher", j.EngineID, tag, id); err != nil {
			failures = append(failures, fmt.Errorf("RETENTION_LEGACY_LAUNCHER: %w", err))
		}
	}
	return errors.Join(failures...)
}

// Only exact directories with a matching verified host manifest are retired.
// Direct bind references, including stopped containers, override retention.
const retireInnerReleaseScript = `
set -eu
test "$(docker info --format '{{.ID}}')" = "$1"
base=/opt/nelvi/host/shared/releases
d="$base/$2"
test ! -L /opt/nelvi && test ! -L /opt/nelvi/host && test ! -L /opt/nelvi/host/shared && test ! -L "$base"
if test ! -e "$d" && test ! -L "$d"; then exit 0; fi
test ! -L "$d" && test -d "$d"
test ! -L "$d/release.json" && test -f "$d/release.json"
proof=$(sha256sum "$d/release.json"); test "${proof%% *}" = "$3"
ids=$(docker ps -aq --no-trunc)
for id in $ids; do
 sources=$(docker inspect --format '{{range .Mounts}}{{println .Source}}{{end}}' "$id")
 if printf '%s\n' "$sources" | grep -Fxq "$d"; then exit 0; fi
 if printf '%s\n' "$sources" | grep -Fq "$d/"; then exit 0; fi
done
mounts=$(awk -v d="$d" '$5==d || index($5,d"/")==1 {print $5}' /proc/self/mountinfo)
test -z "$mounts"
unknown=$(find "$d" ! -type d ! -type f -print)
test -z "$unknown"
files=$(find "$d" -type f -print)
shift 3
test "$(printf '%s\n' "$files" | wc -l)" -eq "$(( $# / 2 + 1 ))"
while test "$#" -gt 0; do
 f="$d/$1"; digest="$2"; shift 2
 test -f "$f" && test ! -L "$f"
 actual=$(sha256sum "$f"); test "${actual%% *}" = "$digest"
done
find "$d" -type d -exec chmod u+w {} \;
rm -rf -- "$d"
`

const retireInnerCacheScript = `
set -eu
p=/opt/nelvi/native-image-coordination
test ! -L "$p" && test -d "$p" && test "$(stat -c %u:%a "$p")" = 0:750
exec 9<"$p"
flock -w 120 9
test ! -L "$p" && test "$(stat -Lc %d:%i "$p")" = "$(stat -Lc %d:%i /proc/self/fd/9)"
test "$(docker info --format '{{.ID}}')" = "$1"
# Only dangling build cache on this owned inner daemon, never images/volumes.
docker builder prune --force >/dev/null
`

func removeVerifiedRelease(home, release string) error {
	if _, err := VerifyRelease(home, release); err != nil {
		return err
	}
	dir := filepath.Join(home, "shared", "releases", release)
	mounts, err := retentionHostMountpoints()
	if err != nil {
		return err
	}
	if pathReferenced(dir, mounts) {
		return errors.New("RETENTION_RELEASE_MOUNTED")
	}
	if err := filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			return os.Chmod(p, 0755)
		}
		return nil
	}); err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(dir))
}

func (x LiveUpdate) retainCommitted(ctx context.Context, j DurableJournal) error {
	if j.Phase != Committed || j.PendingStep != "" || j.validate() != nil {
		return errors.New("RETENTION_REQUIRES_COMMITTED_JOURNAL")
	}
	return CleanupAppliedRuntime(ctx, x.Registry, x.Docker, j.InstanceID, j.EngineID, j.TargetRelease)
}

// CleanupAppliedRuntime is the shared post-commit resource lifecycle for
// installation, update, reconfiguration and an already-current invocation.
// First-install authority comes from the existing launch record, subsequent
// authority from the latest committed journal. No new cleanup journal is
// needed: failed cleanup retains the same ownership evidence for a retry.
func CleanupAppliedRuntime(ctx context.Context, reg instances.Registry, cli engine.Client, id, daemon, target string) error {
	if cli.InnerContainer != "nelvi-dind-"+id || daemon == "" {
		return errors.New("RETENTION_INSTANCE_AUTHORITY_REQUIRED")
	}
	inst, err := reg.Read(id)
	if err != nil {
		return err
	}
	if inst.Status != "running" || inst.ActiveRelease == nil || *inst.ActiveRelease != target || inst.SelectedRelease != target || inst.Legacy != nil {
		return errors.New("RETENTION_ACTIVE_RELEASE_CHANGED")
	}
	outer := engine.Client{Context: cli.Context, Timeout: cli.Timeout}
	var failures []error
	if err = retainAppliedInstance(ctx, reg, outer, inst, daemon); err != nil {
		failures = append(failures, fmt.Errorf("RETENTION_%s: %w", id, err))
	}
	pins, err := openRetentionPins(reg)
	if err != nil {
		return errors.Join(append(failures, err)...)
	}
	// Never retire shared resources or another member's deferred preparation
	// while a journal or cohort still pins them. The final successful member
	// retries all committed instances, including those never updated.
	if len(pins.instances) != 0 {
		return errors.Join(failures...)
	}
	all, err := reg.List()
	if err != nil {
		return errors.Join(append(failures, err)...)
	}
	for _, sibling := range all {
		if sibling.ID == id || sibling.Status != "running" || sibling.ActiveRelease == nil || sibling.SelectedRelease != *sibling.ActiveRelease || sibling.Legacy != nil {
			continue
		}
		if err = retainAppliedInstance(ctx, reg, outer, sibling, ""); err != nil {
			failures = append(failures, fmt.Errorf("RETENTION_%s: %w", sibling.ID, err))
		}
	}
	// The shared collector has its own all-instance ownership checks, but
	// leave shared files and images available if any local cleanup failed.
	if len(failures) == 0 {
		failures = append(failures, (LiveUpdate{Registry: reg}).retainShared(ctx, outer))
	}
	return errors.Join(failures...)
}

func retainAppliedInstance(ctx context.Context, reg instances.Registry, outer engine.Client, inst instances.Instance, expectedDaemon string) error {
	cli, err := outer.ForInstance(ctx, reg.Home, inst)
	if err != nil {
		return err
	}
	daemon, err := dinDReleaseAuthority(ctx, cli)
	if err != nil || (expectedDaemon != "" && daemon != expectedDaemon) {
		return errors.Join(errors.New("RETENTION_DAEMON_CHANGED"), err)
	}
	pins, err := openRetentionPins(reg)
	if err != nil {
		return err
	}
	if pins.instances[inst.ID] {
		return nil
	}
	history, err := committedHistory(reg, inst.ID)
	if err != nil {
		return err
	}
	latest, err := latestCommittedTarget(history, *inst.ActiveRelease)
	if err != nil {
		return err
	}
	if latest == nil {
		if len(history) != 0 {
			return errors.New("RETENTION_ACTIVE_RELEASE_HISTORY_MISMATCH")
		}
		if _, err = pinRetentionLaunch(reg, inst, pins); err != nil {
			return err
		}
		return cleanupAppliedPreparation(ctx, reg, cli, inst.ID, daemon)
	}
	if latest.EngineID != daemon {
		return errors.New("RETENTION_DAEMON_CHANGED")
	}
	return (LiveUpdate{Registry: reg, Docker: cli}).retainInstanceCommitted(ctx, *latest)
}

// Both initial installation and committed updates retire their private staging
// contexts, recover preparation receipts and prune only their own inner cache.
// A pending journal protects inputs; deferred receipts remain on disk.
func cleanupAppliedPreparation(ctx context.Context, reg instances.Registry, cli engine.Client, id, daemon string) error {
	cleanup := cli
	cleanup.Timeout = 3 * time.Minute
	preparationErr := recoverNativePreparationState(ctx, reg, cleanup, id, true)
	_, stageErr := cleanup.RunHost(ctx, "exec", cli.InnerContainer, "sh", "-ec", retireInnerStagesScript, "nelvi-retention-stages", daemon)
	cacheErr := retireSourceCompilerCache(ctx, reg.Home, cli, daemon)
	return errors.Join(preparationErr, stageErr, cacheErr)
}

func (x LiveUpdate) retainInstanceCommitted(ctx context.Context, j DurableJournal) error {
	if j.Phase != Committed || j.PendingStep != "" || j.validate() != nil {
		return errors.New("RETENTION_REQUIRES_COMMITTED_JOURNAL")
	}
	inst, err := x.Registry.Read(j.InstanceID)
	if err != nil {
		return err
	}
	if inst.ActiveRelease == nil || *inst.ActiveRelease != j.TargetRelease || inst.SelectedRelease != j.TargetRelease {
		return errors.New("RETENTION_ACTIVE_RELEASE_CHANGED")
	}
	pins, err := openRetentionPins(x.Registry)
	if err != nil {
		return fmt.Errorf("RETENTION_OPEN_JOURNAL_UNVERIFIED: %w", err)
	}
	if pins.instances[j.InstanceID] {
		return nil
	}
	previous, err := pinRetentionLaunch(x.Registry, inst, pins)
	if err != nil {
		return err
	}
	if j.SourceRelease != j.TargetRelease && previous != "" && previous != j.SourceRelease {
		return errors.New("RETENTION_PREVIOUS_RELEASE_CHANGED")
	}
	pins.pinJournal(j)
	outer := x.Docker
	outer.InnerContainer = ""
	cli, err := outer.ForInstance(ctx, x.Registry.Home, inst)
	if err != nil {
		return err
	}
	daemon, err := cli.Daemon(ctx)
	if err != nil || daemon != j.EngineID {
		return errors.New("RETENTION_DAEMON_CHANGED")
	}
	if err = verifyDinDRuntime(ctx, cli, j); err != nil {
		return err
	}
	if _, err = x.pinnedSnapshot(ctx, j); err != nil {
		return err
	}
	retainedLaunchers := map[string]string{}
	for _, release := range []string{previous, j.TargetRelease} {
		if release == "" {
			continue
		}
		m, e := VerifyRelease(x.Registry.Home, release)
		if e != nil {
			return fmt.Errorf("RETENTION_PROTECTED_RELEASE_NOT_VERIFIED: %w", e)
		}
		retainedLaunchers[release] = m.RuntimeLauncher
	}
	if j.NativeRuntimeImageID != "" {
		if actual, e := inspectNativeRuntimeImage(ctx, cli, j.TargetRelease); e != nil || actual != j.NativeRuntimeImageID {
			return errors.New("RETENTION_CURRENT_BASE_UNVERIFIED")
		}
	}
	if j.TerminalImageID != "" {
		if actual, e := inspectTerminalImage(ctx, cli, j.TargetRelease); e != nil || actual != j.TerminalImageID {
			return errors.New("RETENTION_CURRENT_TERMINAL_UNVERIFIED")
		}
	}
	history, err := committedHistory(x.Registry, j.InstanceID)
	if err != nil {
		return err
	}
	old, keep := retentionPlan(j, history, previous)
	protectReleaseImageIDs(history, pins)
	for id := range pins.images {
		keep[id] = true
	}
	releases := map[string]bool{}
	cli.Timeout = 3 * time.Minute
	innerCandidates := map[string]retainedImage{}
	var cleanupErrors []error
	cleanupErrors = append(cleanupErrors, cleanupAppliedPreparation(ctx, x.Registry, cli, j.InstanceID, daemon))
	if err := retainLegacyLaunchers(ctx, cli, j, history, pins, retainedLaunchers, previous); err != nil {
		cleanupErrors = append(cleanupErrors, err)
	}
	for _, h := range history {
		if h.EngineID == j.EngineID && h.Project == j.Project {
			if h.NativeV2Mounts != nil && h.NativeV2Mounts.Staged != nil && h.NativeV2Mounts.validate(h.InstanceID, h.EngineID) == nil && retiredArtifact(h.NativeV2Mounts.Staged.Candidates.Release, j.TargetRelease, previous) {
				for _, im := range nativeV2RetainedImages(h.NativeV2Mounts.Staged.Candidates) {
					innerCandidates[im.tag()+"|"+im.ID] = im
				}
			}
			for _, p := range h.ReleaseImageProofs {
				if p.Scope == "inner" && retiredArtifact(p.Release, j.TargetRelease, previous) {
					im := p.image()
					innerCandidates[im.tag()+"|"+im.ID] = im
				}
			}
		}
	}
	for _, h := range old {
		for _, im := range append(journalImages(h), journalNativeV2Images(h)...) {
			innerCandidates[im.tag()+"|"+im.ID] = im
		}
		releases[h.TargetRelease] = true
	}
	for _, im := range innerCandidates {
		if im.Repo == "nelvi-dind-engine" || !dockerImageDigest.MatchString(im.ID) || keep[im.ID] || pins.releases[im.Release] {
			continue
		}
		if _, err = cli.RunHost(ctx, "exec", cli.InnerContainer, "sh", "-ec", retireInnerImageScript, "nelvi-retention", daemon, im.tag(), im.ID, im.Component, im.labelVersion(), im.SourceSHA256, im.CanonicalTag); err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("RETENTION_INNER_IMAGE: %w", err))
		}
	}
	// Interrupted updates that a newer release took over left a release tree and
	// possibly a carrier backup behind. They never count as applied releases.
	superseded, err := supersededHistory(x.Registry, j.InstanceID)
	if err != nil {
		return err
	}
	for _, h := range superseded {
		if retiredArtifact(h.TargetRelease, j.TargetRelease, previous) {
			releases[h.TargetRelease] = true
		}
	}
	for _, h := range append(append([]DurableJournal(nil), history...), superseded...) {
		if h.EngineID != j.EngineID || h.Project != j.Project {
			continue
		}
		if h.Phase == Committed && retiredArtifact(h.SourceRelease, j.TargetRelease, previous) {
			releases[h.SourceRelease] = true
		}
		// An old migration backup corresponds to that update's source state.
		// Keep the current transaction's backup, never remove volumes with it.
		if h.DinDOriginalID == "" || !retiredArtifact(h.TargetRelease, j.TargetRelease, previous) || pins.releases[h.SourceRelease] {
			continue
		}
		name := outerBackupName(h)
		found, e := outer.RunHost(ctx, "ps", "-aq", "--no-trunc", "--filter", "name=^/"+name+"$")
		if e != nil {
			return e
		}
		if found == "" {
			continue
		}
		backup, e := getDinDOuter(ctx, outer, name)
		if e != nil {
			return e
		}
		if backup.ID != h.DinDOriginalID || found != backup.ID || backup.Name != "/"+name || backup.State.Running || backup.Config.Labels["org.nelvi.instance"] != j.InstanceID || backup.Config.Labels["org.nelvi.managed"] != "true" || backup.Config.Labels["org.nelvi.dind"] != "true" {
			continue
		}
		if _, e = outer.RunHost(ctx, "container", "rm", backup.ID); e != nil {
			return e
		}
	}
	for release := range releases {
		if pins.releases[release] {
			continue
		}
		manifest, e := VerifyRelease(x.Registry.Home, release)
		if e != nil {
			continue
		}
		raw, e := hostpath.SafeFile(filepath.Join(x.Registry.Home, "shared", "releases", release, "release.json"))
		if e != nil {
			return e
		}
		args := []string{"exec", cli.InnerContainer, "sh", "-ec", retireInnerReleaseScript, "nelvi-retention", daemon, release, hashBytes(raw)}
		paths := make([]string, 0, len(manifest.Files))
		for path := range manifest.Files {
			paths = append(paths, path)
		}
		sort.Strings(paths)
		for _, path := range paths {
			args = append(args, path, manifest.Files[path])
		}
		if _, e = cli.RunHost(ctx, args...); e != nil {
			return e
		}
	}
	// Existing backups are not managed by the updater.
	return errors.Join(cleanupErrors...)
}

var releaseStageName = regexp.MustCompile(`^\.stage-(\d{2}\.(0[1-9]|1[0-2])\.\d{1,3}\.\d{6}[1-9]\d*(-dev)?)-[a-f0-9]{24}$`)

func pathReferenced(dir string, sources []string) bool {
	for _, source := range sources {
		for _, prefix := range []string{"", "/host_mnt", "/run/desktop/mnt/host"} {
			p := prefix + dir
			if source == p || strings.HasPrefix(source, p+"/") {
				return true
			}
		}
	}
	return false
}

// Only private, unpublished staging trees are disposable without a complete
// manifest. Refuse symlinks, special files, hardlinks, foreign ownership and
// nested mounts, even if a name looks like one of our temporary directories.
func safeOrphanStage(dir string, mountpoints []string) (bool, error) {
	if !releaseStageName.MatchString(filepath.Base(dir)) || pathReferenced(dir, mountpoints) {
		return false, nil
	}
	root, err := os.Lstat(dir)
	if err != nil {
		return false, err
	}
	if !root.IsDir() || root.Mode().Perm()&0022 != 0 {
		return false, nil
	}
	stat, ok := root.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Geteuid()) {
		return false, nil
	}
	unsafe := errors.New("RETENTION_UNSAFE_STAGE")
	err = filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		s, ok := info.Sys().(*syscall.Stat_t)
		if !ok || s.Uid != stat.Uid || s.Dev != stat.Dev || info.Mode().Perm()&0022 != 0 || (!entry.IsDir() && (!info.Mode().IsRegular() || s.Nlink != 1)) {
			return unsafe
		}
		if path == dir {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if !safeReleaseRelativePath(filepath.ToSlash(rel)) {
			return unsafe
		}
		top := strings.Split(filepath.ToSlash(rel), "/")[0]
		switch top {
		case "bin", "frontend", "distribution", deploymentDir:
		case "release.json":
			if rel != top || !info.Mode().IsRegular() {
				return unsafe
			}
		default:
			return unsafe
		}
		return nil
	})
	if errors.Is(err, unsafe) {
		return false, nil
	}
	return err == nil, err
}

// DinD staging uses the same private namespace. The outer CLI lifecycle lock
// serializes stage/publish/retire; no canonical journal ever names .stage-*.
const retireInnerStagesScript = dinDReleasePathChecks + `
ids=$(docker ps -aq --no-trunc)
sources=''
for id in $ids; do
 sources="$sources
$(docker inspect --format '{{range .Mounts}}{{println .Source}}{{end}}' "$id")"
done
for d in "$base"/.stage-*; do
 name=${d##*/}
 printf '%s\n' "$name" | grep -Eq '^\.stage-[0-9]{2}\.(0[1-9]|1[0-2])\.[0-9]{1,3}\.[0-9]{6}[1-9][0-9]*(-dev)?-[a-f0-9]{24}$' || continue
 test ! -L "$d" && test -d "$d" || continue
 test "$(stat -c %u "$d")" = 0 || continue
 if printf '%s\n' "$sources" | grep -Fxq "$d" || printf '%s\n' "$sources" | grep -Fq "$d/"; then continue; fi
 mounts=$(awk -v d="$d" '$5==d || index($5,d"/")==1 {print $5}' /proc/self/mountinfo)
 test -z "$mounts" || continue
 bad=$(find "$d" -xdev \( ! -user root -o -perm /022 -o \( ! -type d ! -type f \) -o \( -type f -links +1 \) \) -print)
 test -z "$bad" || continue
 bad=$(find "$d" -mindepth 1 -maxdepth 1 ! -name bin ! -name frontend ! -name distribution ! -name deployment ! -name release.json -print)
 test -z "$bad" || continue
 test "$(docker info --format '{{.ID}}')" = "$1"
 find "$d" -xdev -type d -exec chmod u+w {} \;
 rm -rf -- "$d"
done
`

func retireHostReleaseStages(ctx context.Context, home string, mounts []string) error {
	base := filepath.Join(home, "shared", "releases")
	var err error
	if err = hostpath.NoSymlinkPath(base); err != nil {
		return err
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		return err
	}
	hostMounts, err := retentionHostMountpoints()
	if err != nil {
		return err
	}
	allMounts := append(append([]string(nil), mounts...), hostMounts...)
	for _, entry := range entries {
		if err = ctx.Err(); err != nil {
			return err
		}
		if !entry.IsDir() || !releaseStageName.MatchString(entry.Name()) {
			continue
		}
		dir := filepath.Join(base, entry.Name())
		ok, err := safeOrphanStage(dir, allMounts)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if err = filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if e.IsDir() {
				return os.Chmod(p, 0700)
			}
			return nil
		}); err != nil {
			return err
		}
		if err = os.RemoveAll(dir); err != nil {
			return err
		}
	}
	return syncDirectory(base)
}

// Shared outer images and host release files may only be removed when no
// instance needs them as its current or immediately previous release.
func (x LiveUpdate) retainShared(ctx context.Context, outer engine.Client) error {
	pins, err := openRetentionPins(x.Registry)
	if err != nil {
		return fmt.Errorf("RETENTION_OPEN_JOURNAL_UNVERIFIED: %w", err)
	}
	if len(pins.instances) != 0 {
		return nil
	}
	outerID, err := outer.DaemonHost(ctx)
	if err != nil {
		return err
	}
	all, err := x.Registry.List()
	if err != nil {
		return err
	}
	protected := pins.releases
	keepIDs := pins.images
	known := map[string]bool{}
	candidates := map[string]retainedImage{}
	releases := map[string]bool{}
	var allHistory []DurableJournal
	for _, inst := range all {
		locked, e := x.Registry.Locked(inst.ID)
		if e != nil {
			return e
		}
		if locked {
			return nil
		}
		known["nelvi-dind-"+inst.ID] = true
		if inst.ActiveRelease == nil || !releaseRe.MatchString(*inst.ActiveRelease) || !releaseRe.MatchString(inst.SelectedRelease) {
			return nil
		}
		cli, e := outer.ForInstance(ctx, x.Registry.Home, inst)
		if e != nil {
			return e
		}
		active := *inst.ActiveRelease
		launchPrevious, e := pinRetentionLaunch(x.Registry, inst, pins)
		if e != nil {
			return e
		}
		history, e := committedHistory(x.Registry, inst.ID)
		if e != nil {
			return e
		}
		if e = recoverDeferredPreparationImages(ctx, x.Registry, cli, inst.ID, history); e != nil {
			return e
		}
		allHistory = append(allHistory, history...)
		previous := ""
		latest, e := latestCommittedTarget(history, active)
		if e != nil {
			return e
		}
		if latest != nil && latest.SourceRelease != latest.TargetRelease {
			previous = latest.SourceRelease
		} else if latest != nil {
			// Same-artifact applies do not replace the last successful release transition.
			distinct := make([]DurableJournal, 0, len(history))
			for _, h := range history {
				if h.SourceRelease != h.TargetRelease {
					distinct = append(distinct, h)
				}
			}
			transition, e := latestCommittedTarget(distinct, active)
			if e != nil {
				return e
			}
			if transition != nil {
				previous = transition.SourceRelease
			}
		}

		if previous != "" {
			protected[previous] = true
		}
		if launchPrevious != "" && previous != "" && launchPrevious != previous {
			return errors.New("RETENTION_PREVIOUS_RELEASE_CHANGED")
		}
		if previous == "" {
			previous = launchPrevious
		}
		superseded, e := supersededHistory(x.Registry, inst.ID)
		if e != nil {
			return e
		}
		for _, h := range superseded {
			if h.DinDOriginalID != "" {
				known[outerBackupName(h)] = true
			}
		}
		for _, h := range history {
			if h.DinDOriginalID != "" {
				known[outerBackupName(h)] = true
			}
			for _, p := range h.ReleaseImageProofs {
				if p.Scope != "outer" || p.DaemonID != outerID {
					continue
				}
				if previous == "" || !retiredArtifact(p.Release, active, previous) {
					keepIDs[p.ID] = true
				} else {
					im := p.image()
					candidates[im.tag()+"|"+im.ID] = im
				}
			}
			if previous != "" && retiredArtifact(h.SourceRelease, active, previous) {
				releases[h.SourceRelease] = true
			}
			if previous == "" || !retiredArtifact(h.TargetRelease, active, previous) {
				for _, im := range journalImages(h) {
					keepIDs[im.ID] = true
				}
				continue
			}
			releases[h.TargetRelease] = true
			// An inner ID is not a proof of outer ownership. Only scoped
			// releaseImageProofs above can authorize outer deletion.
		}
	}
	protectReleaseImageIDs(allHistory, pins)
	// Another registered home may have its own rollback state: veto shared GC
	// if a managed outer container cannot be associated with this registry.
	raw, err := outer.RunHost(ctx, "ps", "-a", "--filter", "label=org.nelvi.dind=true", "--format", "{{.Names}}")
	if err != nil {
		return err
	}
	for _, name := range strings.Fields(raw) {
		if !known[name] {
			return nil
		}
	}
	for _, im := range candidates {
		if protected[im.Release] || keepIDs[im.ID] {
			continue
		}
		// Outer and inner IDs are not assumed equal. Only exact attestation can
		// retire a shared outer image; unknown or foreign images remain untouched.
		raw, e := outer.RunHost(ctx, "image", "ls", "--all", "--no-trunc", "--format", "{{.Repository}}:{{.Tag}}|{{.ID}}")
		if e != nil {
			return e
		}
		found := false
		for _, line := range strings.Split(raw, "\n") {
			if line == im.tag()+"|"+im.ID {
				found = true
			}
		}
		if !found {
			continue
		}
		info, e := outer.RunHost(ctx, "image", "inspect", "--format", `{{.Id}}|{{index .Config.Labels "org.nelvi.component"}}|{{index .Config.Labels "org.nelvi.version"}}|{{json .RepoTags}}|{{json .RepoDigests}}`, im.tag())
		if e != nil {
			return e
		}
		expected := fmt.Sprintf(`%s|%s|%s|["%s"]`, im.ID, im.Component, im.Release, im.tag())
		if info != expected+"|[]" && info != expected+"|null" {
			continue
		}
		refs, e := outer.RunHost(ctx, "ps", "-aq", "--filter", "ancestor="+im.ID)
		if e != nil {
			return e
		}
		if refs != "" {
			continue
		}
		actual, e := outer.DaemonHost(ctx)
		if e != nil || actual != outerID {
			return errors.New("RETENTION_OUTER_DAEMON_CHANGED")
		}
		if _, e = outer.RunHost(ctx, "image", "rm", "--no-prune", im.ID); e != nil {
			return e
		}
	}
	// Respect explicit host-side bind references too, including Docker Desktop
	// aliases; parent release-store mounts do not pin every historical version.
	ids, e := outer.RunHost(ctx, "ps", "-aq", "--no-trunc")
	if e != nil {
		return e
	}
	mounts := []string{}
	for _, id := range strings.Fields(ids) {
		c, e := outer.InspectHost(ctx, id)
		if e != nil {
			return e
		}
		for _, m := range c.Mounts {
			mounts = append(mounts, m.Source)
		}
	}
	hostMounts, e := retentionHostMountpoints()
	if e != nil {
		return e
	}
	mounts = append(mounts, hostMounts...)
	for release := range releases {
		if protected[release] {
			continue
		}
		dir := filepath.Join(x.Registry.Home, "shared", "releases", release)
		referenced := pathReferenced(dir, mounts)
		if referenced {
			continue
		}
		// The host manifest remains available for deferred inner cleanup.
		for _, inst := range all {
			cli, e := outer.ForInstance(ctx, x.Registry.Home, inst)
			if e != nil {
				referenced = true
				break
			}
			remote := "/opt/nelvi/host/shared/releases/" + release
			present, e := cli.RunHost(ctx, "exec", cli.InnerContainer, "sh", "-ec", `if test -e "$1" || test -L "$1"; then echo present; else echo absent; fi`, "nelvi-retention", remote)
			if e != nil || present != "absent" {
				referenced = true
				break
			}
		}
		if referenced {
			continue
		}
		if _, e := VerifyRelease(x.Registry.Home, release); e != nil {
			continue
		}
		if e := removeVerifiedRelease(x.Registry.Home, release); e != nil {
			return e
		}
	}
	actual, err := outer.DaemonHost(ctx)
	if err != nil || actual != outerID {
		return errors.Join(errors.New("RETENTION_OUTER_DAEMON_CHANGED"), err)
	}
	return retireHostReleaseStages(ctx, x.Registry.Home, mounts)
}
