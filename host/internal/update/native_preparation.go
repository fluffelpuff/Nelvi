package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
)

// The pre-journal area belongs to the existing maintenance journal. The
// release-lifecycle lock held by canonical mutating commands serializes its
// use, including recovery. An exact alias receipt is durable before Docker
// receives the tag command; no discovery by image-name prefix is permitted.
var nativePreparationReceiptName = regexp.MustCompile(`^[a-f0-9]{24}-(native-runtime-system|native-gateway-system)\.json$`)
var nativePreparationStageName = regexp.MustCompile(`^gateway-context-[0-9]+$`)
var nativePreparationPendingName = regexp.MustCompile(`^\.pending-[0-9]+$`)

func nativePreparationDir(reg instances.Registry, id string, create bool) (string, error) {
	base, err := reg.Dir(id)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "maintenance", "native-preparation")
	if err = hostpath.NoSymlinkPath(dir); err != nil {
		return "", err
	}
	if create {
		if err = os.MkdirAll(dir, 0700); err != nil {
			return "", err
		}
		if err = syncDirectory(filepath.Dir(dir)); err != nil {
			return "", err
		}
	}
	st, err := os.Lstat(dir)
	if os.IsNotExist(err) && !create {
		return dir, nil
	}
	if err != nil {
		return "", err
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !st.IsDir() || st.Mode().Perm() != 0700 || !ok || owner.Uid != uint32(os.Geteuid()) {
		return "", errors.New("NATIVE_PREPARATION_DIRECTORY_UNSAFE")
	}
	return dir, nil
}

func nativePreparationName(p NativeV2Candidates) (string, error) {
	if p.Active || hostpath.ValidateID(p.Instance) != nil || p.DaemonID == "" || !releaseRe.MatchString(p.Release) || (p.Architecture != "amd64" && p.Architecture != "arm64") || len(p.Images) != 1 {
		return "", errors.New("NATIVE_PREPARATION_PROOF_INVALID")
	}
	im := p.Images[0]
	prefix := "nelvi-" + im.Component + ":dev-" + p.Architecture + "-"
	nonce := strings.TrimPrefix(im.Tag, prefix)
	if (im.Component != "native-runtime-system" && im.Component != "native-gateway-system") || !strings.HasPrefix(im.Tag, prefix) || !nativeV2CandidateNonce.MatchString(nonce) || !dockerImageDigest.MatchString(im.ImageID) || !releaseFileDigest.MatchString(im.SourceSHA256) {
		return "", errors.New("NATIVE_PREPARATION_IMAGE_INVALID")
	}
	return nonce + "-" + im.Component + ".json", nil
}

func recordNativePreparation(reg instances.Registry, proof NativeV2Candidates, im NativeV2Candidate) error {
	proof.Images = []NativeV2Candidate{im}
	name, err := nativePreparationName(proof)
	if err != nil {
		return err
	}
	dir, err := nativePreparationDir(reg, proof.Instance, true)
	if err != nil {
		return err
	}
	return publishPreparationProof(dir, name, proof)
}

// A first-install alias has a stable operation name. A retry may find either
// the durable receipt alone or both receipt and tag. Never adopt a different
// image even if the Docker tag happens to match the operation suffix.
func ensureInstallNativePreparation(reg instances.Registry, proof NativeV2Candidates, im NativeV2Candidate, existing bool) error {
	proof.Images = []NativeV2Candidate{im}
	name, err := nativePreparationName(proof)
	if err != nil {
		return err
	}
	dir, err := nativePreparationDir(reg, proof.Instance, true)
	if err != nil {
		return err
	}
	raw, err := hostpath.SafeFile(filepath.Join(dir, name))
	if os.IsNotExist(err) && !existing {
		return publishPreparationProof(dir, name, proof)
	}
	var stored NativeV2Candidates
	if err != nil || json.Unmarshal(raw, &stored) != nil || stored.Instance != proof.Instance || stored.DaemonID != proof.DaemonID || stored.Release != proof.Release || stored.Architecture != proof.Architecture || stored.Active || len(stored.Images) != 1 || stored.Images[0] != im {
		return errors.New("INSTALL_NATIVE_PREPARATION_PROOF_CHANGED")
	}
	return nil
}

// A durable first-install launch may still own aliases even before the native
// topology is published. After commit, the exact topology takes ownership.
func installNativePreparationOwner(reg instances.Registry, proof NativeV2Candidates) (pending, committed bool, err error) {
	inst, err := reg.Read(proof.Instance)
	if err != nil {
		return false, false, err
	}
	base, err := reg.Dir(proof.Instance)
	if err != nil {
		return false, false, err
	}
	raw, err := hostpath.SafeFile(filepath.Join(base, "deployment", "launch.json"))
	if err != nil {
		return false, false, err
	}
	var launch struct {
		Schema, Instance, Release, DaemonID, Phase, InstallStep, InstallOperation string
		NativeV2Topology                                                          *NativeV2Topology
	}
	if json.Unmarshal(raw, &launch) != nil || launch.Schema != "nelvi.host-launch/v1" || launch.Instance != proof.Instance {
		return false, false, errors.New("INSTALL_NATIVE_PREPARATION_LAUNCH_INVALID")
	}
	if !nativeV2InstallOperation.MatchString(launch.InstallOperation) || launch.Release != proof.Release || launch.DaemonID != proof.DaemonID || !strings.HasSuffix(proof.Images[0].Tag, "-"+launch.InstallOperation[:24]) {
		return false, false, nil
	}
	prepared := inst.Status == "prepared" && inst.ActiveRelease == nil && inst.SelectedRelease == proof.Release
	if prepared && launch.Phase == "installing" && launch.InstallStep == "project" && launch.NativeV2Topology == nil {
		return true, false, nil
	}
	t := launch.NativeV2Topology
	if t == nil || t.Candidates.validate(proof.Instance, proof.DaemonID, proof.Release, proof.Architecture) != nil {
		return false, false, errors.New("INSTALL_NATIVE_PREPARATION_TOPOLOGY_INVALID")
	}
	for _, im := range t.Candidates.Images {
		if im == proof.Images[0] {
			if prepared {
				return true, false, nil
			}
			if inst.Status == "running" && inst.ActiveRelease != nil && *inst.ActiveRelease == proof.Release && launch.Phase == "running" {
				return false, true, nil
			}
		}
	}
	if prepared {
		return false, false, errors.New("INSTALL_NATIVE_PREPARATION_TOPOLOGY_CHANGED")
	}
	return false, false, nil
}

func publishPreparationProof(dir, name string, proof any) error {
	raw, err := json.Marshal(proof)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	// An exclusive publication cannot replace an existing proof. The tag is
	// only created after the containing directory is synchronized.
	if err = os.Link(f.Name(), filepath.Join(dir, name)); err != nil {
		return err
	}
	return syncDirectory(dir)
}

const updatePreparationMarkerName = "prepared-update.json"

type updatePreparationMarker struct {
	Instance string `json:"instance"`
	DaemonID string `json:"daemonId"`
	Release  string `json:"release"`
}

func beginUpdatePreparation(reg instances.Registry, id, daemon, release string) error {
	if daemon == "" || !releaseRe.MatchString(release) {
		return errors.New("UPDATE_PREPARATION_IDENTITY_INVALID")
	}
	dir, err := nativePreparationDir(reg, id, true)
	if err != nil {
		return err
	}
	return publishPreparationProof(dir, updatePreparationMarkerName, updatePreparationMarker{id, daemon, release})
}

// Only private, unpublished context trees are disposable. Do not follow a
// symlink, a hardlink, a nested mount or a foreign-owned entry.
func retirePreparationTree(path string) error {
	mounts, err := retentionHostMountpoints()
	if err != nil {
		return err
	}
	if pathReferenced(path, mounts) {
		return errors.New("PREPARATION_TREE_MOUNTED")
	}
	root, err := os.Lstat(path)
	if err != nil {
		return err
	}
	owner, ok := root.Sys().(*syscall.Stat_t)
	if !ok || !root.IsDir() || root.Mode().Perm() != 0700 || owner.Uid != uint32(os.Geteuid()) {
		return errors.New("PREPARATION_TREE_UNSAFE")
	}
	if err = filepath.WalkDir(path, func(p string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		st, e := d.Info()
		if e != nil {
			return e
		}
		stat, ok := st.Sys().(*syscall.Stat_t)
		if !ok || stat.Uid != owner.Uid || stat.Dev != owner.Dev || st.Mode().Perm()&0022 != 0 || (!d.IsDir() && (!st.Mode().IsRegular() || stat.Nlink != 1)) {
			return errors.New("PREPARATION_TREE_UNSAFE")
		}
		return nil
	}); err != nil {
		return err
	}
	return os.RemoveAll(path)
}

func clearNativePreparationStages(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if nativePreparationStageName.MatchString(entry.Name()) {
			if err = retirePreparationTree(filepath.Join(dir, entry.Name())); err != nil {
				return err
			}
		}
	}
	return syncDirectory(dir)
}

func journalOwnsNativePreparation(j DurableJournal, proof NativeV2Candidates) bool {
	if j.InstanceID != proof.Instance || j.EngineID != proof.DaemonID {
		return false
	}
	im := proof.Images[0]
	for _, owned := range journalNativeV2Images(j) {
		if owned.ExactTag == im.Tag && owned.ID == im.ImageID && owned.Release == proof.Release && owned.SourceSHA256 == im.SourceSHA256 {
			return true
		}
	}
	return false
}

// RecoverInstallPreparation reuses the pre-journal recovery directory after
// the existing installation path has verified its carrier and daemon. A
// prepared instance has no committed release, so its canonical images remain
// protected; only disposable preparation resources can be retired.
func RecoverInstallPreparation(ctx context.Context, reg instances.Registry, cli engine.Client, inst instances.Instance, expected string) error {
	if inst.Status != "prepared" || inst.ActiveRelease != nil || cli.InnerContainer != "nelvi-dind-"+inst.ID || expected == "" {
		return errors.New("INSTALL_PREPARATION_AUTHORITY_REQUIRED")
	}
	actual, err := dinDReleaseAuthority(ctx, cli)
	if err != nil || actual != expected {
		return errors.New("INSTALL_PREPARATION_DAEMON_CHANGED")
	}
	return recoverNativePreparation(ctx, reg, cli, inst.ID)
}

func recoverNativePreparation(ctx context.Context, reg instances.Registry, cli engine.Client, id string) error {
	return recoverNativePreparationState(ctx, reg, cli, id, false)
}

func recoverNativePreparationState(ctx context.Context, reg instances.Registry, cli engine.Client, id string, committedUpdate bool) error {
	locked, err := reg.Locked(id)
	if err != nil || locked {
		return err
	} // A published journal owns its inputs.
	dir, err := nativePreparationDir(reg, id, false)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var marker *updatePreparationMarker
	markerPath := filepath.Join(dir, updatePreparationMarkerName)
	if raw, e := hostpath.SafeFile(markerPath); e == nil {
		var m updatePreparationMarker
		if json.Unmarshal(raw, &m) != nil || m.Instance != id || m.DaemonID == "" || !releaseRe.MatchString(m.Release) || cli.InnerContainer != "nelvi-dind-"+id {
			return errors.New("UPDATE_PREPARATION_MARKER_INVALID")
		}
		marker = &m
	} else if !os.IsNotExist(e) {
		return e
	}
	history, err := committedHistory(reg, id)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err = ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		path := filepath.Join(dir, name)
		if name == updatePreparationMarkerName {
			continue
		}
		if nativePreparationStageName.MatchString(name) {
			if err = retirePreparationTree(path); err != nil {
				return err
			}
			continue
		}
		if nativePreparationPendingName.MatchString(name) && entry.Type().IsRegular() {
			if err = os.Remove(path); err != nil {
				return err
			}
			continue
		}
		if preparationImageName.MatchString(name) && entry.Type().IsRegular() {
			if err = recoverPreparationImage(ctx, reg, cli, id, path, history); err != nil {
				return err
			}
			continue
		}
		if !nativePreparationReceiptName.MatchString(name) || !entry.Type().IsRegular() {
			return errors.New("NATIVE_PREPARATION_ENTRY_UNSAFE")
		}
		raw, e := hostpath.SafeFile(path)
		var proof NativeV2Candidates
		if e != nil || json.Unmarshal(raw, &proof) != nil {
			return errors.New("NATIVE_PREPARATION_RECEIPT_INVALID")
		}
		expected, e := nativePreparationName(proof)
		if e != nil || expected != name || proof.Instance != id {
			return errors.New("NATIVE_PREPARATION_RECEIPT_MISMATCH")
		}
		pending, committed, e := installNativePreparationOwner(reg, proof)
		if e != nil {
			return e
		}
		if pending {
			continue
		}
		for _, j := range history {
			if journalOwnsNativePreparation(j, proof) {
				committed = true
				break
			}
		}
		if !committed {
			if e = retireUnsealedNativeCandidates(ctx, reg, cli, proof); e != nil {
				return e
			}
			// A cleanup script can safely decline removal (e.g. a live reference).
			// Keep the receipt in that case, rather than losing ownership evidence.
			actual, e := dinDReleaseAuthority(ctx, cli)
			if e != nil || actual != proof.DaemonID {
				return errors.New("NATIVE_PREPARATION_DAEMON_CHANGED")
			}
			inventory, e := cli.Run(ctx, "image", "ls", "--all", "--no-trunc", "--format", "{{.Repository}}:{{.Tag}}|{{.ID}}")
			if e != nil {
				return e
			}
			im := proof.Images[0]
			for _, line := range strings.Split(inventory, "\n") {
				if strings.HasPrefix(line, im.Tag+"|") {
					return fmt.Errorf("NATIVE_PREPARATION_ALIAS_RETAINED: %s", im.Tag)
				}
			}
		}
		if err = os.Remove(path); err != nil {
			return err
		}
	}
	if marker != nil {
		if !committedUpdate {
			actual, e := dinDReleaseAuthority(ctx, cli)
			if e != nil || actual != marker.DaemonID {
				return errors.New("UPDATE_PREPARATION_DAEMON_CHANGED")
			}
			cleanup := cli
			cleanup.Timeout = 3 * time.Minute
			if _, e = cleanup.RunHost(ctx, "exec", cli.InnerContainer, "sh", "-ec", retireInnerStagesScript, "nelvi-retention-stages", actual); e != nil {
				return e
			}
			if e = retireSourceCompilerCache(ctx, reg.Home, cli, actual); e != nil {
				return e
			}
		}
		if err = os.Remove(markerPath); err != nil {
			return err
		}
	}
	return syncDirectory(dir)
}

func cleanupNativePreparation(parent context.Context, reg instances.Registry, cli engine.Client, id string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 3*time.Minute)
	defer cancel()
	return recoverNativePreparation(ctx, reg, cli, id)
}

// CleanupFailedInstallPreparation runs the existing preparation and compiler
// cleanup after a failed first install, with the verified carrier still locked.
// A prepared launch remains the recovery authority; never erase its release,
// volumes, canonical images or pinned candidates.
func CleanupFailedInstallPreparation(parent context.Context, reg instances.Registry, cli engine.Client, id, daemon string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 3*time.Minute)
	defer cancel()
	inst, err := reg.Read(id)
	if err != nil {
		return err
	}
	// A final registry publication can have succeeded despite a later I/O
	// error. The committed retention path, not preparation cleanup, owns it.
	if inst.Status == "running" && inst.ActiveRelease != nil {
		return nil
	}
	if err = RecoverInstallPreparation(ctx, reg, cli, inst, daemon); err != nil {
		return err
	}
	compilerErr := RecoverSourceCompiler(ctx, reg.Home, cli)
	cacheErr := retireSourceCompilerCache(ctx, reg.Home, cli, daemon)
	return errors.Join(compilerErr, cacheErr)
}
