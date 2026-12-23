package update

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
)

const preparationBuildLabel = "org.nelvi.preparation.build"

var preparationImageName = regexp.MustCompile(`^image-([a-f0-9]{32})\.json$`)

type preparationImage struct {
	Instance, Scope, Daemon, Repo, Release, Nonce string
	Architecture, SourceSHA256, LauncherTag       string
	Staged                                        bool `json:"staged,omitempty"`
	Artifact                                      bool `json:"artifact,omitempty"`
}

func (p preparationImage) component() string {
	if p.Repo == "nelvi-native-runtime-system" || p.Repo == "nelvi-native-gateway-system" {
		return strings.TrimPrefix(p.Repo, "nelvi-")
	}
	return systemImageComponents[p.Repo]
}
func (p preparationImage) imageVersion() string {
	if p.Artifact {
		return nativeGatewayRuntimeVersion
	}
	return p.Release
}
func (p preparationImage) tag() string {
	if p.LauncherTag != "" {
		return p.LauncherTag
	}
	if p.SourceSHA256 != "" {
		return canonicalNativeImageTag(p.component(), p.imageVersion(), p.Architecture, p.SourceSHA256)
	}
	return p.Repo + ":" + p.Release
}
func validPreparationLauncher(tag string) bool {
	switch tag {
	case serviceRuntimeTag, serviceRuntimeTagV2, coreRuntimeTagV1, coreRuntimeTagV2, instances.FrontendRuntimeV3, ControllerRuntimeTag:
		return true
	default:
		return false
	}
}
func (p preparationImage) valid(id, name string) bool {
	if p.Instance != id || hostpath.ValidateID(id) != nil || p.Daemon == "" || !releaseRe.MatchString(p.Release) || !preparationImageName.MatchString(name) || name != "image-"+p.Nonce+".json" {
		return false
	}
	if p.Artifact && ((p.Repo != "nelvi-native-gateway-system" && p.Repo != "nelvi-native-runtime-system") || p.LauncherTag != "") {
		return false
	}
	if p.LauncherTag != "" {
		return validPreparationLauncher(p.LauncherTag) && p.Scope == "inner" && p.Repo == "" && p.Architecture == "" && p.SourceSHA256 == ""
	}
	if p.Repo == "nelvi-native-runtime-system" || p.Repo == "nelvi-native-gateway-system" {
		return p.Scope == "inner" && (p.Architecture == "amd64" || p.Architecture == "arm64") && releaseFileDigest.MatchString(p.SourceSHA256)
	}
	return p.SourceSHA256 == "" && p.Architecture == "" && systemImageComponents[p.Repo] != "" && ((p.Scope == "outer" && p.Repo == "nelvi-dind-engine") || (p.Scope == "inner" && p.Repo != "nelvi-dind-engine"))
}

// Only a previously absent canonical tag can be attributed to this build.
// A durable nonce precedes the Docker request, even if the client dies before
// reporting the resulting image ID. Existing tags must be verified/reused
// by the caller; never overwrite them as part of a journaled preparation.
func recordPreparationImage(ctx context.Context, reg instances.Registry, cli engine.Client, p preparationImage) (preparationImage, error) {
	id, scope, daemon, release := p.Instance, p.Scope, p.Daemon, p.Release
	if cli.InnerContainer != "nelvi-dind-"+id {
		return p, errors.New("IMAGE_PREPARATION_INSTANCE_CHANGED")
	}
	dir, err := nativePreparationDir(reg, id, false)
	if err != nil {
		return p, err
	}
	raw, err := hostpath.SafeFile(filepath.Join(dir, updatePreparationMarkerName))
	if os.IsNotExist(err) {
		// Initial installation already has a durable launch intent. Validate it
		// instead of introducing a second install journal. Other operations (e.g.
		// Native Lab) retain their existing ownership contract.
		inst, e := reg.Read(id)
		if e != nil {
			return p, e
		}
		if inst.Status != "prepared" || inst.ActiveRelease != nil {
			return p, nil
		}
		base, e := reg.Dir(id)
		if e != nil {
			return p, e
		}
		data, e := hostpath.SafeFile(filepath.Join(base, "deployment", "launch.json"))
		if e != nil {
			return p, e
		}
		var launch struct{ Schema, Instance, Release, Phase, InstallStep, DaemonID, OuterDaemonID, InstallOperation string }
		if json.Unmarshal(data, &launch) != nil || launch.Schema != "nelvi.host-launch/v1" || launch.Instance != id || launch.Release != release || inst.SelectedRelease != release || launch.Phase != "installing" || !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(launch.InstallOperation) {
			return p, errors.New("IMAGE_PREPARATION_INSTALL_INTENT_INVALID")
		}
		if scope == "outer" {
			if launch.InstallStep != "carrier" || launch.OuterDaemonID != daemon {
				return p, errors.New("IMAGE_PREPARATION_INSTALL_OUTER_CHANGED")
			}
		} else if (launch.InstallStep != "prepare" && launch.InstallStep != "native" && !(launch.InstallStep == "project" && p.SourceSHA256 != "")) || launch.DaemonID != daemon {
			return p, errors.New("IMAGE_PREPARATION_INSTALL_INNER_CHANGED")
		}
		dir, err = nativePreparationDir(reg, id, true)
		if err != nil {
			return p, err
		}
	} else {
		if err != nil {
			return p, err
		}
		var m updatePreparationMarker
		if json.Unmarshal(raw, &m) != nil || m.Instance != id || m.Release != release {
			return p, errors.New("IMAGE_PREPARATION_MARKER_INVALID")
		}
		inner, e := dinDReleaseAuthority(ctx, cli)
		if e != nil || inner != m.DaemonID {
			return p, errors.New("IMAGE_PREPARATION_INNER_CHANGED")
		}
	}
	run := cli.Run
	if scope == "outer" {
		run = cli.RunHost
		actual, e := cli.DaemonHost(ctx)
		if e != nil || actual != daemon {
			return p, errors.New("IMAGE_PREPARATION_OUTER_CHANGED")
		}
	} else {
		actual, e := dinDReleaseAuthority(ctx, cli)
		if e != nil || actual != daemon {
			return p, errors.New("IMAGE_PREPARATION_INNER_CHANGED")
		}
	}
	inventory, err := run(ctx, "image", "ls", "--all", "--no-trunc", "--format", "{{.Repository}}:{{.Tag}}|{{.ID}}")
	if err != nil {
		return p, err
	}
	for _, line := range strings.Split(inventory, "\n") {
		if strings.HasPrefix(line, p.tag()+"|") {
			return p, errors.New("IMAGE_PREPARATION_EXISTING_TAG_UNVERIFIED")
		}
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return p, err
	}
	p.Nonce = hex.EncodeToString(nonce[:])
	p.Staged = true
	name := "image-" + p.Nonce + ".json"
	if !p.valid(id, name) {
		return p, errors.New("IMAGE_PREPARATION_PROOF_INVALID")
	}
	if err = publishPreparationProof(dir, name, p); err != nil {
		return p, err
	}
	return p, nil
}

// Tracked builds only export to a unique tag. A remote build that finishes
// after its client disconnects cannot overwrite the canonical image of a retry.
func (p preparationImage) buildTag() string {
	if !p.Staged {
		return p.tag()
	}
	return strings.SplitN(p.tag(), ":", 2)[0] + ":preparation-" + p.Nonce
}
func (p preparationImage) labels() []string {
	if p.Nonce == "" {
		return nil
	}
	return []string{"--label", preparationBuildLabel + "=" + p.Nonce}
}
func preparationTagID(inventory, tag string) (string, error) {
	id := ""
	for _, line := range strings.Split(inventory, "\n") {
		if strings.HasPrefix(line, tag+"|") {
			got := strings.TrimPrefix(line, tag+"|")
			if id != "" || !dockerImageDigest.MatchString(got) {
				return "", errors.New("IMAGE_PREPARATION_INVENTORY_INVALID")
			}
			id = got
		}
	}
	return id, nil
}
func (p preparationImage) engine(cli engine.Client) (func(context.Context, ...string) (string, error), func(context.Context) (string, error)) {
	if p.Scope == "outer" {
		return cli.RunHost, cli.DaemonHost
	}
	return cli.Run, func(ctx context.Context) (string, error) { return dinDReleaseAuthority(ctx, cli) }
}
func (p preparationImage) publish(ctx context.Context, cli engine.Client) error {
	if !p.Staged {
		return nil
	}
	run, authority := p.engine(cli)
	if actual, e := authority(ctx); e != nil || actual != p.Daemon {
		return errors.New("IMAGE_PREPARATION_DAEMON_CHANGED")
	}
	stage := p.buildTag()
	tag := p.tag()
	info, e := run(ctx, "image", "inspect", "--format", `{{.Id}}|{{index .Config.Labels "org.nelvi.preparation.build"}}`, stage)
	fields := strings.Split(info, "|")
	if e != nil || len(fields) != 2 || !dockerImageDigest.MatchString(fields[0]) || fields[1] != p.Nonce {
		return errors.New("IMAGE_PREPARATION_STAGE_CHANGED")
	}
	inventory, e := run(ctx, "image", "ls", "--all", "--no-trunc", "--format", "{{.Repository}}:{{.Tag}}|{{.ID}}")
	if e != nil {
		return e
	}
	existing, e := preparationTagID(inventory, tag)
	if e != nil {
		return e
	}
	if existing != "" && existing != fields[0] {
		return errors.New("IMAGE_PREPARATION_EXISTING_TAG_UNVERIFIED")
	}
	if existing == "" {
		if _, e = run(ctx, "tag", fields[0], tag); e != nil {
			return e
		}
	}
	if got, e := run(ctx, "image", "inspect", "--format", "{{.Id}}", tag); e != nil || got != fields[0] {
		return errors.New("IMAGE_PREPARATION_TAG_CHANGED")
	}
	if actual, e := authority(ctx); e != nil || actual != p.Daemon {
		return errors.New("IMAGE_PREPARATION_DAEMON_CHANGED")
	}
	// Only the operation's own extra alias is removed; the canonical image stays.
	if got, e := run(ctx, "image", "inspect", "--format", "{{.Id}}", stage); e != nil || got != fields[0] {
		return errors.New("IMAGE_PREPARATION_STAGE_CHANGED")
	}
	_, e = run(ctx, "image", "rm", "--no-prune", stage)
	return e
}

// Match the exact build marker and canonical tag. Retained or externally
// referenced resources keep their receipt; no force removal is permitted.
func recoverPreparationImage(ctx context.Context, reg instances.Registry, cli engine.Client, id, path string, history []DurableJournal) error {
	raw, err := hostpath.SafeFile(path)
	if err != nil {
		return err
	}
	var p preparationImage
	if json.Unmarshal(raw, &p) != nil || !p.valid(id, filepath.Base(path)) {
		return errors.New("IMAGE_PREPARATION_PROOF_INVALID")
	}
	run := cli.Run
	authority := func() (string, error) { return dinDReleaseAuthority(ctx, cli) }
	if p.Scope == "outer" {
		run = cli.RunHost
		authority = func() (string, error) { return cli.DaemonHost(ctx) }
	}
	actual, err := authority()
	if err != nil || actual != p.Daemon {
		return errors.New("IMAGE_PREPARATION_DAEMON_CHANGED")
	}
	tag := p.tag()
	inventory, err := run(ctx, "image", "ls", "--all", "--no-trunc", "--format", "{{.Repository}}:{{.Tag}}|{{.ID}}")
	if err != nil {
		return err
	}
	imageID, err := preparationTagID(inventory, tag)
	if err != nil {
		return err
	}
	if p.Staged {
		stage := p.buildTag()
		stageID, e := preparationTagID(inventory, stage)
		if e != nil {
			return e
		}
		if stageID != "" {
			info, e := run(ctx, "image", "inspect", "--format", `{{.Id}}|{{index .Config.Labels "org.nelvi.preparation.build"}}`, stage)
			if e != nil {
				return e
			}
			if info != stageID+"|"+p.Nonce {
				return nil
			}
			// A staged image is never a deployment input. Defer if any container
			// nevertheless refers to it and no published alias protects the image.
			if stageID != imageID {
				refs, e := run(ctx, "ps", "-aq", "--filter", "ancestor="+stageID)
				if e != nil {
					return e
				}
				if refs != "" {
					return nil
				}
			}
			if actual, e := authority(); e != nil || actual != p.Daemon {
				return errors.New("IMAGE_PREPARATION_DAEMON_CHANGED")
			}
			if got, e := run(ctx, "image", "inspect", "--format", "{{.Id}}", stage); e != nil || got != stageID {
				return errors.New("IMAGE_PREPARATION_STAGE_CHANGED")
			}
			if _, e = run(ctx, "image", "rm", "--no-prune", stage); e != nil {
				return e
			}
			if stageID != imageID {
				return os.Remove(path)
			}
		}
	}
	if imageID == "" {
		return nil
	} // An in-flight remote export may still arrive.
	// Do not hand off another build's image and lose a late-export receipt.
	owner, e := run(ctx, "image", "inspect", "--format", `{{index .Config.Labels "org.nelvi.preparation.build"}}`, imageID)
	if e != nil {
		return e
	}
	if owner != p.Nonce {
		return nil
	}
	// An exact committed image transfers authority to the existing journal.
	for _, j := range history {
		if p.Scope == "inner" && j.EngineID == p.Daemon {
			if p.LauncherTag != "" {
				for _, name := range []string{"nelvi-core", "nelvi-frontend", "services"} {
					t, id := j.runtimeImage(name)
					if t == tag && id == imageID {
						return os.Remove(path)
					}
				}
			}
			for _, im := range append(journalImages(j), journalNativeV2Images(j)...) {
				if (im.tag() == tag || im.CanonicalTag == tag) && im.ID == imageID {
					return os.Remove(path)
				}
			}
		}
		for _, proof := range j.ReleaseImageProofs {
			if proof.Scope == p.Scope && proof.DaemonID == p.Daemon && proof.image().tag() == tag && proof.ID == imageID {
				return os.Remove(path)
			}
		}
	}
	format := `{{.Id}}|{{index .Config.Labels "org.nelvi.component"}}|{{index .Config.Labels "org.nelvi.version"}}|{{index .Config.Labels "org.nelvi.preparation.build"}}|{{json .RepoTags}}|{{json .RepoDigests}}`
	prefix := imageID + "|" + p.component() + "|" + p.imageVersion() + "|" + p.Nonce
	if p.LauncherTag != "" {
		format = `{{.Id}}|{{index .Config.Labels "org.nelvi.preparation.build"}}|{{json .RepoTags}}|{{json .RepoDigests}}`
		prefix = imageID + "|" + p.Nonce
	}
	info, err := run(ctx, "image", "inspect", "--format", format, tag)
	if err != nil {
		return err
	}
	// A changed tag is not ours. Keep evidence, and never delete another image.
	expected := prefix + `|["` + tag + `"]`
	if info != expected+"|[]" && info != expected+"|null" {
		return nil
	}
	pins, err := openRetentionPins(reg)
	if err != nil {
		return err
	}
	if len(pins.instances) != 0 {
		return nil
	}
	all, err := reg.List()
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, inst := range all {
		if p.Scope == "inner" && inst.ID != id {
			continue
		}
		if inst.ActiveRelease == nil {
			return nil
		}
		outer := cli
		outer.InnerContainer = ""
		if _, err = outer.ForInstance(ctx, reg.Home, inst); err != nil {
			// An offline sibling is a reason to defer shared GC, not to
			// block an independent instance's next update.
			if p.Scope == "outer" {
				return nil
			}
			return err
		}
		if _, err = pinRetentionLaunch(reg, inst, pins); err != nil {
			if p.Scope == "outer" {
				return nil
			}
			return err
		}
		known["nelvi-dind-"+inst.ID] = true
		h, e := committedHistory(reg, inst.ID)
		if e != nil {
			return e
		}
		protectReleaseImageIDs(h, pins)
		superseded, e := supersededHistory(reg, inst.ID)
		if e != nil {
			return e
		}
		for _, j := range append(append([]DurableJournal(nil), h...), superseded...) {
			if j.DinDOriginalID != "" {
				known[outerBackupName(j)] = true
			}
		}
	}
	if pins.releases[p.Release] || pins.images[imageID] {
		return nil
	}
	if p.Scope == "outer" {
		names, e := cli.RunHost(ctx, "ps", "-a", "--filter", "label=org.nelvi.dind=true", "--format", "{{.Names}}")
		if e != nil {
			return e
		}
		for _, name := range strings.Fields(names) {
			if !known[name] {
				return nil
			}
		}
	}
	if p.LauncherTag != "" {
		_, err = cli.RunHost(ctx, "exec", cli.InnerContainer, "sh", "-ec", retireLegacyLauncherScript, "nelvi-preparation-launcher", p.Daemon, tag, imageID, p.Nonce)
	} else if p.Scope == "inner" {
		// Reuse the native coordination lock and exact ID/reference checks.
		_, err = cli.RunHost(ctx, "exec", cli.InnerContainer, "sh", "-ec", retireInnerImageScript, "nelvi-preparation-retention", p.Daemon, tag, imageID, p.component(), p.imageVersion(), p.SourceSHA256, "")
	} else {
		refs, e := run(ctx, "ps", "-aq", "--filter", "ancestor="+imageID)
		if e != nil {
			return e
		}
		if refs != "" {
			return nil
		}
		actual, e = authority()
		if e != nil || actual != p.Daemon {
			return errors.New("IMAGE_PREPARATION_DAEMON_CHANGED")
		}
		// Recheck identity immediately before non-forced removal.
		current, e := run(ctx, "image", "inspect", "--format", "{{.Id}}", tag)
		if e != nil || current != imageID {
			return errors.New("IMAGE_PREPARATION_TAG_CHANGED")
		}
		_, err = run(ctx, "image", "rm", "--no-prune", imageID)
	}
	if err != nil {
		return err
	}
	inventory, err = run(ctx, "image", "ls", "--all", "--no-trunc", "--format", "{{.Repository}}:{{.Tag}}|{{.ID}}")
	if err != nil {
		return err
	}
	for _, line := range strings.Split(inventory, "\n") {
		if strings.HasPrefix(line, tag+"|") {
			return nil
		}
	}
	return os.Remove(path)
}

// Retry deferred image receipts during the existing shared retention pass,
// but never touch an instance that is currently preparing a new update.
func recoverDeferredPreparationImages(ctx context.Context, reg instances.Registry, cli engine.Client, id string, history []DurableJournal) error {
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
	for _, entry := range entries {
		if entry.Name() == updatePreparationMarkerName {
			return nil
		}
	}
	for _, entry := range entries {
		if !preparationImageName.MatchString(entry.Name()) {
			continue
		}
		if !entry.Type().IsRegular() {
			return errors.New("IMAGE_PREPARATION_ENTRY_UNSAFE")
		}
		if err = recoverPreparationImage(ctx, reg, cli, id, filepath.Join(dir, entry.Name()), history); err != nil {
			return err
		}
	}
	return syncDirectory(dir)
}
