package backup

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
	"nelvi.host/internal/update"
)

// RestoreInstance recreates an instance from a verified backup. An existing
// instance of that name is replaced only with replace; an unfinished restore is
// always repeated from the start.
func RestoreInstance(ctx context.Context, reg instances.Registry, directory string, replace bool, options InstanceOptions) (InstanceManifest, error) {
	options.report("Verifying the backup")
	m, err := VerifyInstanceBackup(directory)
	if err != nil {
		return m, err
	}
	id := m.Instance
	outer := "nelvi-dind-" + id
	cli := engine.Client{Context: options.Context, InnerContainer: outer}
	arch, err := architecture(ctx, cli)
	if err != nil {
		return m, err
	}
	if arch != m.Architecture {
		return m, fmt.Errorf("RESTORE_ARCHITECTURE_MISMATCH: the backup is for %s, this engine is %s", m.Architecture, arch)
	}
	outerDaemon, err := cli.DaemonHost(ctx)
	if err != nil {
		return m, err
	}
	existing, err := reg.Read(id)
	exists := err == nil
	if err != nil && !os.IsNotExist(err) {
		return m, fmt.Errorf("RESTORE_REGISTRY_UNREADABLE: %w", err)
	}
	if exists && existing.Status != instances.StatusRestoring && !replace {
		return m, errors.New("RESTORE_INSTANCE_EXISTS: " + id + " is registered; repeat with --replace to delete it and its data")
	}
	if err = checkPorts(reg, id, m.Carrier.Publications); err != nil {
		return m, err
	}
	owned, err := ownedResources(ctx, cli, id)
	if err != nil {
		return m, err
	}
	// Resources without a registry entry belong to no operation that this
	// restore may end.
	if !exists && (owned.carrier != "" || len(owned.volumes) != 0) {
		return m, errors.New("RESTORE_DOCKER_RESOURCES_EXIST: " + outer + " exists without a registered instance")
	}
	options.report("Preparing the backup tool")
	tool, removeTool, err := buildTool(ctx, cli, options.Root)
	if err != nil {
		return m, err
	}
	defer removeTool()
	// Everything that can fail without touching the old instance happens first.
	options.report("Loading the engine image")
	if err = loadCarrierImage(ctx, cli, m); err != nil {
		return m, err
	}
	options.report("Preparing release " + m.Release)
	if err = restoreRelease(reg, m); err != nil {
		return m, err
	}
	record, err := readRecord(directory)
	if err != nil {
		return m, err
	}

	if exists {
		options.report("Removing the existing instance " + id)
		if owned.carrier != "" {
			if _, err = docker(ctx, cli, 3*time.Minute, "rm", "-f", "-v", owned.carrier); err != nil {
				return m, err
			}
		}
		for _, name := range owned.volumes {
			if _, err = docker(ctx, cli, 3*time.Minute, "volume", "rm", name); err != nil {
				return m, err
			}
		}
	}
	if exists {
		if err = reg.Remove(id); err != nil {
			return m, err
		}
	}
	if err = reg.BeginRestore(id, record); err != nil {
		return m, err
	}
	base, err := reg.Dir(id)
	if err != nil {
		return m, err
	}
	options.report("Restoring configuration and credentials")
	if err = withArchive(directory, recordArchive, func(r io.Reader) error {
		var ignored []byte
		return extractDirectory(r, base, m.Owner, map[string]*[]byte{"config/instance.json": &ignored})
	}); err != nil {
		return m, err
	}
	for _, volume := range carrierVolumes {
		name := outer + "-" + volume.part
		args := []string{"volume", "create", "--driver", "local"}
		for _, key := range sortedKeys(m.Volumes[volume.part]) {
			args = append(args, "--label", key+"="+m.Volumes[volume.part][key])
		}
		// The owner label is what allows a later restore to remove this volume.
		if m.Volumes[volume.part]["org.nelvi.instance"] == "" {
			args = append(args, "--label", "org.nelvi.instance="+id)
		}
		if _, err = docker(ctx, cli, time.Minute, append(args, name)...); err != nil {
			return m, err
		}
		options.report("Restoring " + volume.part)
		if err = withArchive(directory, volume.part+".tar", func(r io.Reader) error {
			return cli.ArchiveHost(ctx, r, io.Discard, tarArgs(tool, name, true)...)
		}); err != nil {
			return m, fmt.Errorf("RESTORE_COPY_FAILED: %s: %w", volume.part, err)
		}
	}
	if err = rewriteHostPaths(base, m.Home, reg.Home); err != nil {
		return m, err
	}

	options.report("Starting instance " + id)
	args := []string{"run", "-d", "--privileged", "--cgroupns=private", "--restart", "unless-stopped", "--name", outer}
	for _, key := range sortedKeys(m.Carrier.Labels) {
		args = append(args, "--label", key+"="+m.Carrier.Labels[key])
	}
	for _, item := range m.Carrier.Env {
		args = append(args, "--env", item)
	}
	for _, volume := range carrierVolumes {
		args = append(args, "--volume", outer+"-"+volume.part+":"+volume.mount)
	}
	args = append(args, "--mount", "type=bind,src="+filepath.Join(base, "config")+",dst=/opt/nelvi/host/instances/"+id+"/config,readonly")
	for _, publication := range m.Carrier.Publications {
		args = append(args, "--publish", publication)
	}
	if _, err = docker(ctx, cli, 3*time.Minute, append(args, m.Carrier.ImageID)...); err != nil {
		return m, fmt.Errorf("RESTORE_START_FAILED: %w", err)
	}
	daemon, err := waitInner(ctx, cli)
	if err != nil {
		return m, err
	}
	if daemon != m.DaemonID {
		return m, errors.New("RESTORE_DAEMON_IDENTITY_MISMATCH")
	}
	carrier, err := update.InspectInstanceCarrier(ctx, cli, id)
	if err != nil {
		return m, err
	}
	if err = rebindLaunch(base, outerDaemon, carrier.ID); err != nil {
		return m, err
	}
	return m, reg.FinishRestore(id, record)
}

type resources struct {
	carrier string
	volumes []string
}

// ownedResources lists the carrier and volumes of id and refuses foreign ones.
func ownedResources(ctx context.Context, cli engine.Client, id string) (resources, error) {
	var out resources
	outer := "nelvi-dind-" + id
	owner := func(labelsJSON string) bool {
		var labels map[string]string
		return json.Unmarshal([]byte(labelsJSON), &labels) == nil && labels["org.nelvi.instance"] == id
	}
	carrier, err := docker(ctx, cli, time.Minute, "ps", "-aq", "--no-trunc", "--filter", "name=^/"+outer+"$", "--format", "{{.ID}}")
	if err != nil {
		return out, err
	}
	if carrier != "" {
		labels, err := docker(ctx, cli, time.Minute, "inspect", "--format", "{{json .Config.Labels}}", carrier)
		if err != nil {
			return out, err
		}
		if !owner(labels) {
			return out, errors.New("RESTORE_CARRIER_NOT_OWNED")
		}
		out.carrier = carrier
	}
	for _, volume := range carrierVolumes {
		name := outer + "-" + volume.part
		rows, err := docker(ctx, cli, time.Minute, "volume", "ls", "--filter", "name="+name, "--format", "{{.Name}}")
		if err != nil {
			return out, err
		}
		if !slices.Contains(strings.Fields(rows), name) {
			continue
		}
		labels, err := docker(ctx, cli, time.Minute, "volume", "inspect", "--format", "{{json .Labels}}", name)
		if err != nil {
			return out, err
		}
		if !owner(labels) {
			return out, errors.New("RESTORE_VOLUME_NOT_OWNED: " + name)
		}
		users, err := docker(ctx, cli, time.Minute, "ps", "-aq", "--no-trunc", "--filter", "volume="+name, "--format", "{{.ID}}")
		if err != nil {
			return out, err
		}
		if users != "" && users != out.carrier {
			return out, errors.New("RESTORE_VOLUME_IN_USE: " + name)
		}
		out.volumes = append(out.volumes, name)
	}
	return out, nil
}

func checkPorts(reg instances.Registry, id string, publications []string) error {
	reserved, err := reg.ReservedHostPorts(id)
	if err != nil {
		return err
	}
	for _, publication := range publications {
		parts := strings.Split(publication, ":")
		if len(parts) != 3 {
			return errors.New("BACKUP_MANIFEST_INVALID")
		}
		port, err := strconv.Atoi(parts[1])
		if err != nil {
			return err
		}
		if other := reserved[port]; other != "" {
			return fmt.Errorf("HOST_PORT_RESERVED_BY_INSTANCE: %d is used by %s", port, other)
		}
	}
	return nil
}

// loadCarrierImage loads the image and restores only missing tags: an existing
// tag may belong to another instance of this engine.
func loadCarrierImage(ctx context.Context, cli engine.Client, m InstanceManifest) error {
	if err := withArchive(m.Directory, carrierArchive, func(r io.Reader) error {
		return cli.ArchiveHost(ctx, r, io.Discard, "image", "load")
	}); err != nil {
		return fmt.Errorf("RESTORE_IMAGE_LOAD_FAILED: %w", err)
	}
	actual, err := docker(ctx, cli, time.Minute, "image", "inspect", "--format", "{{.Id}}", m.Carrier.ImageID)
	if err != nil || actual != m.Carrier.ImageID {
		return errors.Join(errors.New("RESTORE_IMAGE_IDENTITY_MISMATCH"), err)
	}
	for _, tag := range m.Carrier.Tags {
		rows, err := docker(ctx, cli, time.Minute, "image", "ls", "--filter", "reference="+tag, "--format", "{{.Repository}}:{{.Tag}}")
		if err != nil {
			return err
		}
		if !slices.Contains(strings.Fields(rows), tag) {
			if _, err = docker(ctx, cli, time.Minute, "image", "tag", m.Carrier.ImageID, tag); err != nil {
				return err
			}
		}
	}
	return nil
}

// restoreRelease publishes the release of the backup unless the same verified
// release is already present. Releases are immutable.
func restoreRelease(reg instances.Registry, m InstanceManifest) error {
	releases := filepath.Join(reg.Home, "shared", "releases")
	if err := hostpath.NoSymlinkPath(releases); err != nil {
		return err
	}
	final := filepath.Join(releases, m.Release)
	if _, err := os.Lstat(final); err == nil {
		_, err = update.VerifyRelease(reg.Home, m.Release)
		return err
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(releases, 0700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(releases, ".restore-")
	if err != nil {
		return err
	}
	defer func() {
		_ = filepath.WalkDir(stage, func(path string, entry os.DirEntry, err error) error {
			if err == nil && entry.IsDir() {
				return os.Chmod(path, 0700)
			}
			return nil
		})
		_ = os.RemoveAll(stage)
	}()
	if err = withArchive(m.Directory, "release-"+m.Release+".tar", func(r io.Reader) error {
		return extractDirectory(r, stage, m.Owner, nil)
	}); err != nil {
		return err
	}
	if err = os.Rename(stage, final); err != nil {
		return err
	}
	if _, err = update.VerifyRelease(reg.Home, m.Release); err != nil {
		return errors.Join(fmt.Errorf("RESTORE_RELEASE_NOT_VERIFIED: %w", err), os.Rename(final, stage))
	}
	return nil
}

func withArchive(directory, name string, use func(io.Reader) error) error {
	f, err := os.Open(filepath.Join(directory, name))
	if err != nil {
		return err
	}
	defer f.Close()
	return use(f)
}

// readRecord returns the registry record held by the instance archive.
func readRecord(directory string) ([]byte, error) {
	var record []byte
	err := withArchive(directory, recordArchive, func(r io.Reader) error {
		reader := tar.NewReader(r)
		for {
			header, err := reader.Next()
			if err == io.EOF {
				return errors.New("BACKUP_INSTANCE_RECORD_MISSING")
			}
			if err != nil {
				return err
			}
			if header.Name == "config/instance.json" && header.Typeflag == tar.TypeReg {
				record, err = io.ReadAll(io.LimitReader(reader, 1<<20))
				return err
			}
		}
	})
	return record, err
}

// The host runtime file names absolute paths below the manager's home.
func rewriteHostPaths(base, from, to string) error {
	if from == to {
		return nil
	}
	path := filepath.Join(base, "runtime", "runtime-host.env")
	raw, err := hostpath.SafeFile(path)
	if err != nil {
		return err
	}
	text := strings.ReplaceAll(string(raw), "=\""+from+string(filepath.Separator), "=\""+to+string(filepath.Separator))
	return replaceFile(path, []byte(text), 0444)
}

// rebindLaunch records the engine and carrier that now hold the instance.
func rebindLaunch(base, outerDaemon, carrier string) error {
	path := filepath.Join(base, "deployment", "launch.json")
	raw, err := hostpath.SafeFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var doc map[string]any
	if err = json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	for key, value := range map[string]string{"outerDaemonId": outerDaemon, "outerContainerId": carrier} {
		if _, ok := doc[key]; ok {
			doc[key] = value
		}
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return replaceFile(path, append(out, '\n'), 0600)
}

func replaceFile(path string, content []byte, mode os.FileMode) error {
	tmp := path + ".restore"
	_ = os.Remove(tmp)
	if err := os.WriteFile(tmp, content, mode); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func sortedKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
