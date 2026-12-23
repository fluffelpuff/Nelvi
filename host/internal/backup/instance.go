package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
	"nelvi.host/internal/update"
)

const (
	InstanceSchema = "nelvi.host-instance-backup/v1"
	manifestName   = "manifest.json"
	carrierArchive = "carrier-image.tar"
	recordArchive  = "instance.tar"
)

// The two volumes of one carrier and where the carrier mounts them.
var carrierVolumes = []struct{ part, mount string }{
	{"engine-data", "/var/lib/docker"},
	{"installation-data", "/opt/nelvi"},
}

var (
	imageID     = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	releaseName = regexp.MustCompile(`^[0-9]{2}\.[0-9]{2}\.[0-9]+\.[0-9]{7,}(-dev)?$`)
)

// plainValue accepts a label or environment value that fits one argument.
func plainValue(value string) bool {
	return len(value) <= 4096 && !strings.ContainsAny(value, "\x00\r\n")
}

type Carrier struct {
	ImageID      string            `json:"imageId"`
	Tags         []string          `json:"tags"`
	Labels       map[string]string `json:"labels"`
	Env          []string          `json:"env,omitempty"`
	Publications []string          `json:"publications"`
}

type Owner struct {
	UID int `json:"uid"`
	GID int `json:"gid"`
}

type File struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// InstanceManifest is written last: a directory without it is not a backup.
type InstanceManifest struct {
	Schema       string `json:"schema"`
	Instance     string `json:"instance"`
	CreatedAt    string `json:"createdAt"`
	Release      string `json:"release"`
	Architecture string `json:"architecture"`
	Home         string `json:"home"`
	// Owner is the operator who owned the instance directory. Its files belong
	// to whoever restores; other owners are kept.
	Owner     Owner                        `json:"owner"`
	DaemonID  string                       `json:"daemonId"`
	Carrier   Carrier                      `json:"carrier"`
	Volumes   map[string]map[string]string `json:"volumes"`
	Files     []File                       `json:"files"`
	Directory string                       `json:"directory,omitempty"`
}

type InstanceOptions struct {
	// Root is the source directory that holds docker/backup/Dockerfile.
	Root     string
	Context  string
	Progress func(string)
}

func (o InstanceOptions) report(message string) {
	if o.Progress != nil {
		o.Progress(message)
	}
}

// docker runs one outer daemon command with a generous deadline.
func docker(ctx context.Context, cli engine.Client, timeout time.Duration, args ...string) (string, error) {
	cli.Timeout = timeout
	return cli.RunHost(ctx, args...)
}

// buildTool builds the short-lived archive helper and returns its removal.
func buildTool(ctx context.Context, cli engine.Client, root string) (string, func(), error) {
	dir := filepath.Join(root, "docker", "backup")
	if !filepath.IsAbs(root) {
		return "", nil, errors.New("BACKUP_SOURCE_ROOT_MISSING")
	}
	if _, err := hostpath.SafeFile(filepath.Join(dir, "Dockerfile")); err != nil {
		return "", nil, fmt.Errorf("BACKUP_SOURCE_ROOT_MISSING: %w", err)
	}
	tag := fmt.Sprintf("nelvi-backup-tool:%d", os.Getpid())
	if _, err := docker(ctx, cli, 20*time.Minute, "build", "--quiet", "--tag", tag, "--file", filepath.Join(dir, "Dockerfile"), dir); err != nil {
		return "", nil, fmt.Errorf("BACKUP_TOOL_BUILD_FAILED: %w", err)
	}
	return tag, func() {
		_, _ = docker(context.WithoutCancel(ctx), cli, time.Minute, "image", "rm", tag)
	}, nil
}

func tarArgs(tool, volume string, write bool) []string {
	args := []string{"run", "--rm", "--network", "none", "--cap-add", "SYS_ADMIN"}
	mount := volume + ":/data"
	tar := []string{"tar", "--numeric-owner", "--xattrs", "--xattrs-include=*", "--sparse", "-C", "/data"}
	if write {
		args = append(args, "-i")
		tar = append(tar, "-xpf", "-")
	} else {
		mount += ":ro"
		tar = append(tar, "-cf", "-", ".")
	}
	args = append(args, "--volume", mount, tool)
	return append(args, tar...)
}

// writeArchive stores one stream with mode 0600 and returns its checksum.
func writeArchive(dir, name string, produce func(io.Writer) error) (File, error) {
	out := File{Name: name}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return out, err
	}
	defer f.Close()
	hash := sha256.New()
	count := &counter{}
	if err = produce(io.MultiWriter(f, hash, count)); err != nil {
		return out, fmt.Errorf("BACKUP_COPY_FAILED: %s: %w", name, err)
	}
	if err = f.Sync(); err != nil {
		return out, err
	}
	out.SHA256, out.Bytes = hex.EncodeToString(hash.Sum(nil)), count.n
	return out, f.Close()
}

type counter struct{ n int64 }

func (c *counter) Write(p []byte) (int, error) { c.n += int64(len(p)); return len(p), nil }

func volumeLabels(ctx context.Context, cli engine.Client, name, instance string) (map[string]string, error) {
	raw, err := docker(ctx, cli, time.Minute, "volume", "inspect", name)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		Name, Driver    string
		Labels, Options map[string]string
	}
	if json.Unmarshal([]byte(raw), &rows) != nil || len(rows) != 1 || rows[0].Name != name || rows[0].Driver != "local" || len(rows[0].Options) != 0 {
		return nil, errors.New("BACKUP_VOLUME_UNSUPPORTED: " + name)
	}
	if owner := rows[0].Labels["org.nelvi.instance"]; owner != "" && owner != instance {
		return nil, errors.New("BACKUP_VOLUME_NOT_OWNED: " + name)
	}
	labels := map[string]string{}
	for key, value := range rows[0].Labels {
		if strings.HasPrefix(key, "org.nelvi.") {
			labels[key] = value
		}
	}
	return labels, nil
}

func architecture(ctx context.Context, cli engine.Client) (string, error) {
	value, err := docker(ctx, cli, time.Minute, "version", "--format", "{{.Server.Arch}}")
	switch value {
	case "x86_64":
		value = "amd64"
	case "aarch64":
		value = "arm64"
	}
	if err == nil && value != "amd64" && value != "arm64" {
		err = errors.New("UNSUPPORTED_DOCKER_ARCHITECTURE")
	}
	return value, err
}

func waitInner(ctx context.Context, cli engine.Client) (string, error) {
	deadline := time.Now().Add(3 * time.Minute)
	for {
		daemon, err := cli.Daemon(ctx)
		if err == nil && daemon != "" {
			return daemon, nil
		}
		if time.Now().After(deadline) {
			return "", errors.Join(errors.New("DIND_DAEMON_NOT_READY"), err)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// BackupInstance copies everything that makes up one instance into the new
// directory target. The carrier is stopped while its data is copied and is
// returned to its previous state afterwards, also after a failure.
func BackupInstance(ctx context.Context, reg instances.Registry, id, target string, options InstanceOptions) (out InstanceManifest, retErr error) {
	inst, err := reg.Read(id)
	if err != nil {
		return out, err
	}
	if inst.Status != "running" || inst.ActiveRelease == nil || !releaseName.MatchString(*inst.ActiveRelease) {
		return out, errors.New("BACKUP_REQUIRES_COMPLETED_INSTANCE")
	}
	if locked, e := reg.Locked(id); e != nil || locked {
		return out, errors.Join(errors.New("BACKUP_BLOCKED_BY_OPEN_UPDATE"), e)
	}
	release := *inst.ActiveRelease
	if _, err = update.VerifyRelease(reg.Home, release); err != nil {
		return out, fmt.Errorf("BACKUP_RELEASE_NOT_VERIFIED: %w", err)
	}
	base, err := reg.Dir(id)
	if err != nil {
		return out, err
	}
	if err = newDirectory(reg, target); err != nil {
		return out, err
	}
	outer := "nelvi-dind-" + id
	cli := engine.Client{Context: options.Context, InnerContainer: outer}
	carrier, err := update.InspectInstanceCarrier(ctx, cli, id)
	if err != nil {
		return out, err
	}
	if !carrier.Running {
		return out, errors.New("BACKUP_REQUIRES_RUNNING_INSTANCE")
	}
	daemon, err := cli.Daemon(ctx)
	if err != nil {
		return out, err
	}
	arch, err := architecture(ctx, cli)
	if err != nil {
		return out, err
	}
	owner, err := ownerOf(base)
	if err != nil {
		return out, err
	}
	out = InstanceManifest{Owner: owner, Schema: InstanceSchema, Instance: id, Release: release, Architecture: arch, Home: reg.Home, DaemonID: daemon,
		Carrier: Carrier{ImageID: carrier.ImageID, Labels: carrier.Labels, Env: carrier.Env, Publications: carrier.Publications},
		Volumes: map[string]map[string]string{}}
	for _, volume := range carrierVolumes {
		if out.Volumes[volume.part], err = volumeLabels(ctx, cli, outer+"-"+volume.part, id); err != nil {
			return out, err
		}
	}
	tags, err := docker(ctx, cli, time.Minute, "image", "inspect", "--format", "{{json .RepoTags}}", carrier.ImageID)
	if err != nil {
		return out, err
	}
	var repoTags []string
	if json.Unmarshal([]byte(tags), &repoTags) != nil {
		return out, errors.New("BACKUP_CARRIER_IMAGE_INVALID")
	}
	for _, tag := range repoTags {
		if strings.HasPrefix(tag, "nelvi-dind-engine:") {
			out.Carrier.Tags = append(out.Carrier.Tags, tag)
		}
	}
	options.report("Preparing the backup tool")
	tool, removeTool, err := buildTool(ctx, cli, options.Root)
	if err != nil {
		return out, err
	}
	defer removeTool()

	partial := target + ".partial"
	if err = os.Mkdir(partial, 0700); err != nil {
		return out, err
	}
	defer func() {
		if retErr != nil {
			_ = os.RemoveAll(partial)
		}
	}()

	options.report("Stopping instance " + id + " for a consistent copy")
	// Also restart after a cancellation or a failed stop.
	defer func() {
		options.report("Starting instance " + id)
		restart := context.WithoutCancel(ctx)
		_, e := docker(restart, cli, 3*time.Minute, "start", carrier.ID)
		if e == nil {
			var after string
			if after, e = waitInner(restart, cli); e == nil && after != daemon {
				e = errors.New("BACKUP_DAEMON_CHANGED")
			}
		}
		if e != nil {
			retErr = errors.Join(retErr, fmt.Errorf("BACKUP_INSTANCE_NOT_RESTARTED: start it with 'docker start %s': %w", outer, e))
		}
	}()
	if _, err = docker(ctx, cli, 5*time.Minute, "stop", "-t", "180", carrier.ID); err != nil {
		return out, err
	}
	add := func(name, message string, produce func(io.Writer) error) error {
		options.report(message)
		file, e := writeArchive(partial, name, produce)
		if e == nil {
			out.Files = append(out.Files, file)
		}
		return e
	}
	for _, volume := range carrierVolumes {
		args := tarArgs(tool, outer+"-"+volume.part, false)
		if err = add(volume.part+".tar", "Copying "+volume.part, func(w io.Writer) error { return cli.ArchiveHost(ctx, nil, w, args...) }); err != nil {
			return out, err
		}
	}
	if err = add(carrierArchive, "Copying the engine image", func(w io.Writer) error {
		return cli.ArchiveHost(ctx, nil, w, "image", "save", carrier.ImageID)
	}); err != nil {
		return out, err
	}
	if err = add(recordArchive, "Copying configuration and credentials", func(w io.Writer) error {
		return archiveDirectory(w, base, []string{"maintenance/backups"})
	}); err != nil {
		return out, err
	}
	if err = add("release-"+release+".tar", "Copying release "+release, func(w io.Writer) error {
		return archiveDirectory(w, filepath.Join(reg.Home, "shared", "releases", release), nil)
	}); err != nil {
		return out, err
	}
	out.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	content, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return out, err
	}
	if _, err = writeArchive(partial, manifestName, func(w io.Writer) error {
		_, e := w.Write(append(content, '\n'))
		return e
	}); err != nil {
		return out, err
	}
	if err = syncDirectory(partial); err != nil {
		return out, err
	}
	if err = os.Rename(partial, target); err != nil {
		return out, err
	}
	out.Directory = target
	return out, syncDirectory(filepath.Dir(target))
}

// newDirectory accepts an absolute, not yet existing path outside the manager's
// own home, so that a backup never becomes part of what it backs up.
func newDirectory(reg instances.Registry, target string) error {
	if !filepath.IsAbs(target) || filepath.Clean(target) != target {
		return errors.New("BACKUP_DIRECTORY_MUST_BE_ABSOLUTE")
	}
	if within(reg.Home, target) {
		return errors.New("BACKUP_DIRECTORY_INSIDE_NELVI_HOME")
	}
	if err := hostpath.NoSymlinkPath(filepath.Dir(target)); err != nil {
		return err
	}
	if st, err := os.Stat(filepath.Dir(target)); err != nil || !st.IsDir() {
		return errors.Join(errors.New("BACKUP_PARENT_DIRECTORY_MISSING"), err)
	}
	for _, path := range []string{target, target + ".partial"} {
		if _, err := os.Lstat(path); err == nil {
			return errors.New("BACKUP_DIRECTORY_EXISTS: " + path)
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// VerifyInstanceBackup checks a backup without Docker: the manifest and the
// size and checksum of every listed file.
func VerifyInstanceBackup(directory string) (InstanceManifest, error) {
	var m InstanceManifest
	if !filepath.IsAbs(directory) || filepath.Clean(directory) != directory {
		return m, errors.New("BACKUP_DIRECTORY_MUST_BE_ABSOLUTE")
	}
	if err := hostpath.NoSymlinkPath(directory); err != nil {
		return m, err
	}
	raw, err := hostpath.SafeFile(filepath.Join(directory, manifestName))
	if err != nil {
		return m, fmt.Errorf("BACKUP_INCOMPLETE: %w", err)
	}
	invalid := errors.New("BACKUP_MANIFEST_INVALID")
	if json.Unmarshal(raw, &m) != nil || m.Schema != InstanceSchema || hostpath.ValidateID(m.Instance) != nil ||
		!releaseName.MatchString(m.Release) || (m.Architecture != "amd64" && m.Architecture != "arm64") ||
		!filepath.IsAbs(m.Home) || m.DaemonID == "" || !imageID.MatchString(m.Carrier.ImageID) || len(m.Carrier.Publications) == 0 ||
		m.Carrier.Labels["org.nelvi.instance"] != m.Instance || m.Carrier.Labels["org.nelvi.dind"] != "true" || m.Carrier.Labels["org.nelvi.managed"] != "true" {
		return m, invalid
	}
	for key, value := range m.Carrier.Labels {
		if !strings.HasPrefix(key, "org.nelvi.") || !plainValue(value) {
			return m, invalid
		}
	}
	for _, item := range m.Carrier.Env {
		if !plainValue(item) || !(strings.HasPrefix(item, "NELVI_DIND_") || strings.HasPrefix(item, "DOCKER_TLS_CERTDIR=") || strings.HasPrefix(item, "DOCKER_HOST=")) {
			return m, invalid
		}
	}
	publication := regexp.MustCompile(`^(127\.0\.0\.1|0\.0\.0\.0):[1-9][0-9]{0,4}:(8080|4300|8081)(/tcp)?$`)
	for _, item := range m.Carrier.Publications {
		if !publication.MatchString(item) {
			return m, invalid
		}
	}
	for _, tag := range m.Carrier.Tags {
		if !regexp.MustCompile(`^nelvi-dind-engine:[A-Za-z0-9_.-]{1,100}$`).MatchString(tag) {
			return m, invalid
		}
	}
	if len(m.Volumes) != len(carrierVolumes) {
		return m, invalid
	}
	want := []string{carrierArchive, recordArchive, "release-" + m.Release + ".tar"}
	for _, volume := range carrierVolumes {
		labels, ok := m.Volumes[volume.part]
		if !ok || labels["org.nelvi.instance"] != "" && labels["org.nelvi.instance"] != m.Instance {
			return m, invalid
		}
		for key, value := range labels {
			if !strings.HasPrefix(key, "org.nelvi.") || !plainValue(value) {
				return m, invalid
			}
		}
		want = append(want, volume.part+".tar")
	}
	names := []string{}
	for _, file := range m.Files {
		names = append(names, file.Name)
	}
	slices.Sort(names)
	slices.Sort(want)
	if !slices.Equal(names, want) {
		return m, invalid
	}
	for _, file := range m.Files {
		path := filepath.Join(directory, file.Name)
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() || st.Size() != file.Bytes {
			return m, errors.Join(errors.New("BACKUP_SIZE_MISMATCH: "+file.Name), err)
		}
		f, err := os.Open(path)
		if err != nil {
			return m, err
		}
		hash := sha256.New()
		_, err = io.Copy(hash, f)
		f.Close()
		if err != nil {
			return m, err
		}
		if hex.EncodeToString(hash.Sum(nil)) != file.SHA256 {
			return m, errors.New("BACKUP_HASH_MISMATCH: " + file.Name)
		}
	}
	m.Directory = directory
	return m, nil
}

// DescribeInstanceBackup reads the manifest for a confirmation page. It does
// not verify the files; a restore does that before it changes anything.
func DescribeInstanceBackup(directory string) (InstanceManifest, error) {
	var m InstanceManifest
	raw, err := hostpath.SafeFile(filepath.Join(directory, manifestName))
	if err != nil {
		return m, fmt.Errorf("BACKUP_INCOMPLETE: %w", err)
	}
	if json.Unmarshal(raw, &m) != nil || m.Schema != InstanceSchema || hostpath.ValidateID(m.Instance) != nil {
		return m, errors.New("BACKUP_MANIFEST_INVALID")
	}
	m.Directory = directory
	return m, nil
}
