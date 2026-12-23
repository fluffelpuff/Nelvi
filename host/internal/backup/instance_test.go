package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nelvi.host/internal/instances"
	"nelvi.host/internal/update"
)

// dockerStub keeps one carrier and its volumes as files. Failures are injected
// through marker files in the same directory.
const dockerStub = `#!/bin/sh
d=$NELVI_DOCKER_STUB
echo "$*" >> "$d/log"
last() { for a; do v=$a; done; printf %s "$v"; }
volume_of() { for a; do case "$a" in *:/data*) printf %s "${a%%:/data*}";; esac; done; }
case "$1 $2" in
"info --format") cat "$d/outerid" ;;
"version --format") echo arm64 ;;
"exec nelvi-dind-demo") [ "$(cat "$d/running")" = true ] && cat "$d/innerid" || exit 1 ;;
"inspect nelvi-dind-demo") sed "s/@RUNNING@/$(cat "$d/running")/;s/@ID@/$(cat "$d/carrier")/" "$d/inspect" ;;
"inspect --format") cat "$d/carrierlabels" ;;
"ps -aq") case "$*" in *volume=*) cat "$d/carrier" 2>/dev/null || true ;; *) cat "$d/carrier" 2>/dev/null || true ;; esac ;;
"volume ls") ls "$d/volumes" ;;
"volume inspect")
  name=$(last "$@")
  case "$3" in
  --format) cat "$d/labels/$name" ;;
  *) printf '[{"Name":"%s","Driver":"local","Labels":%s}]' "$name" "$(cat "$d/labels/$name")" ;;
  esac ;;
"volume create") name=$(last "$@"); : > "$d/volumes/$name"; echo '{"org.nelvi.instance":"demo"}' > "$d/labels/$name" ;;
"volume rm") rm "$d/volumes/$3" ;;
"build --quiet") echo sha256:tool ;;
"image inspect")
  case "$4" in
  "{{.Id}}") last "$@" ;;
  *) echo '["nelvi-dind-engine:26.12.0.2612181"]' ;;
  esac ;;
"image save") printf 'image-bytes' ;;
"image load") cat > /dev/null ;;
"image ls"|"image tag"|"image rm") ;;
"stop -t") echo false > "$d/running" ;;
"start "*) echo true > "$d/running" ;;
"rm -f") rm -f "$d/carrier" ;;
"run -d") [ -e "$d/fail-start" ] && exit 1; printf %064d 7 > "$d/carrier"; echo true > "$d/running" ;;
"run --rm")
  volume=$(volume_of "$@")
  case "$*" in
  *-xpf*) cat > "$d/volumes/$volume" ;;
  *) [ -e "$d/fail-copy" ] && exit 2; cat "$d/volumes/$volume" ;;
  esac ;;
*) echo "unexpected docker $*" >&2; exit 1 ;;
esac
`

const release = "26.12.0.2612181"

type fixture struct {
	docker, home, root string
	reg                instances.Registry
}

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func realDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Staged releases are sealed read-only.
	t.Cleanup(func() {
		_ = filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
			if err == nil && entry.IsDir() {
				return os.Chmod(path, 0700)
			}
			return nil
		})
	})
	return dir
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	f := fixture{docker: realDir(t), home: realDir(t), root: realDir(t)}
	f.reg = instances.Registry{Home: f.home}
	put(t, filepath.Join(f.docker, "docker"), dockerStub)
	if err := os.Chmod(filepath.Join(f.docker, "docker"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", f.docker+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("NELVI_DOCKER_STUB", f.docker)
	put(t, filepath.Join(f.root, "docker", "backup", "Dockerfile"), "FROM alpine\n")

	source := realDir(t)
	elf := make([]byte, 64)
	copy(elf, "\x7fELF")
	elf[4], elf[5], elf[18] = 2, 1, 62
	put(t, filepath.Join(source, "nelvi-core"), string(elf))
	front := filepath.Join(source, "frontend")
	put(t, filepath.Join(front, "index.html"), "<!DOCTYPE html>")
	put(t, filepath.Join(front, "main-abcdefgh.js"), "main")
	put(t, filepath.Join(front, "nelvi-frontend-version.json"), `{"version":"`+release+`"}`)
	if _, err := update.StageRelease(context.Background(), f.home, release, filepath.Join(source, "nelvi-core"), front); err != nil {
		t.Fatal(err)
	}

	base := filepath.Join(f.home, "instances", "demo")
	put(t, filepath.Join(base, "config", "instance.json"), `{"schema":"nelvi.host-instance/v1","id":"demo","engine":"dind","status":"running","activeRelease":"`+release+`","selectedRelease":"`+release+`","dockerProject":"nelvi-demo"}`)
	put(t, filepath.Join(base, "config", "deployment.env"), "SECRET=original\n")
	put(t, filepath.Join(base, "deployment", "launch.json"), `{"outerDaemonId":"outer-one","outerContainerId":"old","daemonId":"inner-daemon"}`)
	put(t, filepath.Join(base, "runtime", "runtime-host.env"), "NELVI_ENGINE_INSTANCE_DIR=\""+base+"\"\n")
	if err := os.Symlink("/nelvi/releases/"+release+"/frontend", filepath.Join(base, "runtime", "live-frontend")); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(base, "maintenance", "backups", "old.dump"), "not part of the backup")

	put(t, filepath.Join(f.docker, "outerid"), "outer-one")
	put(t, filepath.Join(f.docker, "innerid"), "inner-daemon")
	put(t, filepath.Join(f.docker, "running"), "true")
	put(t, filepath.Join(f.docker, "carrier"), strings.Repeat("c", 64))
	labels := `{"org.nelvi.dind":"true","org.nelvi.instance":"demo","org.nelvi.managed":"true"}`
	put(t, filepath.Join(f.docker, "carrierlabels"), labels)
	for _, part := range []string{"engine-data", "installation-data"} {
		put(t, filepath.Join(f.docker, "volumes", "nelvi-dind-demo-"+part), "data of "+part)
		put(t, filepath.Join(f.docker, "labels", "nelvi-dind-demo-"+part), `{"org.nelvi.instance":"demo"}`)
	}
	inspect := []map[string]any{{
		"Id": "@ID@", "Name": "/nelvi-dind-demo", "Image": "sha256:" + strings.Repeat("a", 64),
		"Config":     map[string]any{"Labels": json.RawMessage(labels), "Env": []string{"PATH=/bin", "DOCKER_TLS_CERTDIR=/certs"}},
		"HostConfig": map[string]any{"Privileged": true, "CgroupnsMode": "private", "NetworkMode": "bridge", "RestartPolicy": map[string]any{"Name": "unless-stopped"}, "PortBindings": map[string]any{"8080/tcp": []map[string]string{{"HostIp": "127.0.0.1", "HostPort": "18080"}}}},
		"State":      map[string]any{"Running": "@RUNNING@"},
		"Mounts": []map[string]any{
			{"Type": "volume", "Name": "nelvi-dind-demo-engine-data", "Destination": "/var/lib/docker", "RW": true},
			{"Type": "volume", "Name": "nelvi-dind-demo-installation-data", "Destination": "/opt/nelvi", "RW": true},
		},
	}}
	raw, err := json.Marshal(inspect)
	if err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(f.docker, "inspect"), strings.Replace(string(raw), `"@RUNNING@"`, "@RUNNING@", 1))
	return f
}

func (f fixture) backup(t *testing.T) string {
	t.Helper()
	target := filepath.Join(realDir(t), "copy")
	if _, err := BackupInstance(context.Background(), f.reg, "demo", target, InstanceOptions{Root: f.root}); err != nil {
		t.Fatal(err)
	}
	return target
}

func TestBackupCopiesStoppedInstanceAndRestartsIt(t *testing.T) {
	f := newFixture(t)
	target := f.backup(t)
	if get(t, filepath.Join(f.docker, "running")) != "true\n" {
		t.Fatal("instance not restarted")
	}
	log := get(t, filepath.Join(f.docker, "log"))
	if stop, copied, start := strings.Index(log, "stop -t"), strings.Index(log, "run --rm"), strings.Index(log, "\nstart "); stop < 0 || copied < stop || start < copied {
		t.Fatalf("data not copied while stopped:\n%s", log)
	}
	m, err := VerifyInstanceBackup(target)
	if err != nil {
		t.Fatal(err)
	}
	if m.Instance != "demo" || m.Release != release || m.DaemonID != "inner-daemon" || len(m.Files) != 5 || m.Carrier.Publications[0] != "127.0.0.1:18080:8080/tcp" {
		t.Fatalf("manifest: %+v", m)
	}
	info, err := os.Stat(target)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("backup directory mode: %v %v", info.Mode(), err)
	}
	// Any change is refused before a restore touches anything.
	put(t, filepath.Join(target, "engine-data.tar"), "data of engine-datX")
	if _, err = VerifyInstanceBackup(target); err == nil || !strings.Contains(err.Error(), "BACKUP_HASH_MISMATCH") {
		t.Fatalf("damaged backup accepted: %v", err)
	}
}

func TestFailedBackupLeavesNoCopyAndRestartsInstance(t *testing.T) {
	f := newFixture(t)
	put(t, filepath.Join(f.docker, "fail-copy"), "")
	parent := realDir(t)
	_, err := BackupInstance(context.Background(), f.reg, "demo", filepath.Join(parent, "copy"), InstanceOptions{Root: f.root})
	if err == nil || !strings.Contains(err.Error(), "BACKUP_COPY_FAILED") {
		t.Fatalf("copy failure not reported: %v", err)
	}
	if entries, _ := os.ReadDir(parent); len(entries) != 0 {
		t.Fatalf("partial backup kept: %v", entries)
	}
	if get(t, filepath.Join(f.docker, "running")) != "true\n" {
		t.Fatal("instance not restarted")
	}
	if _, err = BackupInstance(context.Background(), f.reg, "demo", filepath.Join(f.home, "inside"), InstanceOptions{Root: f.root}); err == nil || !strings.Contains(err.Error(), "INSIDE_NELVI_HOME") {
		t.Fatalf("backup inside the home accepted: %v", err)
	}
}

func TestRestoreReplacesOnlyWithConsentAndRecoversData(t *testing.T) {
	f := newFixture(t)
	target := f.backup(t)
	base := filepath.Join(f.home, "instances", "demo")
	put(t, filepath.Join(base, "config", "deployment.env"), "SECRET=changed\n")
	put(t, filepath.Join(f.docker, "volumes", "nelvi-dind-demo-engine-data"), "broken")
	options := InstanceOptions{Root: f.root}

	if _, err := RestoreInstance(context.Background(), f.reg, target, false, options); err == nil || !strings.Contains(err.Error(), "RESTORE_INSTANCE_EXISTS") {
		t.Fatalf("replaced without consent: %v", err)
	}
	put(t, filepath.Join(f.docker, "carrierlabels"), `{"org.nelvi.instance":"other"}`)
	if _, err := RestoreInstance(context.Background(), f.reg, target, true, options); err == nil || !strings.Contains(err.Error(), "NOT_OWNED") {
		t.Fatalf("foreign carrier removed: %v", err)
	}
	put(t, filepath.Join(f.docker, "carrierlabels"), `{"org.nelvi.instance":"demo"}`)
	if get(t, filepath.Join(f.docker, "volumes", "nelvi-dind-demo-engine-data")) != "broken" {
		t.Fatal("refused restore changed data")
	}

	// A start failure leaves an unusable entry that the next run completes.
	put(t, filepath.Join(f.docker, "fail-start"), "")
	put(t, filepath.Join(f.docker, "outerid"), "outer-two")
	if _, err := RestoreInstance(context.Background(), f.reg, target, true, options); err == nil {
		t.Fatal("start failure not reported")
	}
	inst, err := f.reg.Read("demo")
	if err != nil || inst.Status != instances.StatusRestoring || inst.ActiveRelease != nil {
		t.Fatalf("unfinished restore is usable: %+v %v", inst, err)
	}
	if err = os.Remove(filepath.Join(f.docker, "fail-start")); err != nil {
		t.Fatal(err)
	}
	if _, err = RestoreInstance(context.Background(), f.reg, target, false, options); err != nil {
		t.Fatal(err)
	}

	if inst, err = f.reg.Read("demo"); err != nil || inst.Status != "running" || inst.ActiveRelease == nil || *inst.ActiveRelease != release {
		t.Fatalf("record: %+v %v", inst, err)
	}
	if got := get(t, filepath.Join(base, "config", "deployment.env")); got != "SECRET=original\n" {
		t.Fatalf("credentials: %q", got)
	}
	if got := get(t, filepath.Join(f.docker, "volumes", "nelvi-dind-demo-engine-data")); got != "data of engine-data" {
		t.Fatalf("data: %q", got)
	}
	if link, err := os.Readlink(filepath.Join(base, "runtime", "live-frontend")); err != nil || link != "/nelvi/releases/"+release+"/frontend" {
		t.Fatalf("link: %q %v", link, err)
	}
	if launch := get(t, filepath.Join(base, "deployment", "launch.json")); !strings.Contains(launch, "outer-two") || strings.Contains(launch, `"old"`) {
		t.Fatalf("launch record not rebound: %s", launch)
	}
	if _, err = os.Stat(filepath.Join(base, "maintenance", "backups", "old.dump")); !os.IsNotExist(err) {
		t.Fatal("database exports belong to no instance backup")
	}
}

func TestRestoreOnAnotherHost(t *testing.T) {
	f := newFixture(t)
	target := f.backup(t)
	f.home = realDir(t)
	f.reg = instances.Registry{Home: f.home}
	// The stub still knows the old carrier and volumes: without a registered
	// instance they must not be touched.
	if _, err := RestoreInstance(context.Background(), f.reg, target, true, InstanceOptions{Root: f.root}); err == nil || !strings.Contains(err.Error(), "RESTORE_DOCKER_RESOURCES_EXIST") {
		t.Fatalf("unregistered resources adopted: %v", err)
	}
	for _, path := range []string{"carrier", "volumes/nelvi-dind-demo-engine-data", "volumes/nelvi-dind-demo-installation-data"} {
		if err := os.Remove(filepath.Join(f.docker, path)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := RestoreInstance(context.Background(), f.reg, target, false, InstanceOptions{Root: f.root}); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(f.home, "instances", "demo")
	if got := get(t, filepath.Join(base, "runtime", "runtime-host.env")); got != "NELVI_ENGINE_INSTANCE_DIR=\""+base+"\"\n" {
		t.Fatalf("host path not rewritten: %q", got)
	}
	if _, err := update.VerifyRelease(f.home, release); err != nil {
		t.Fatal(err)
	}
}

func TestRestoredFilesBelongToTheRestoringOperator(t *testing.T) {
	// The backing up operator had other IDs than the current user.
	source := realDir(t)
	put(t, filepath.Join(source, "config", "deployment.env"), "x")
	var archive bytes.Buffer
	if err := archiveDirectory(&archive, source, nil); err != nil {
		t.Fatal(err)
	}
	operator, err := ownerOf(source)
	if err != nil {
		t.Fatal(err)
	}
	var renamed bytes.Buffer
	reader, writer := tar.NewReader(&archive), tar.NewWriter(&renamed)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		header.Uid, header.Gid = operator.UID+4000, operator.GID+4000
		if err = writer.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err = io.Copy(writer, reader); err != nil {
			t.Fatal(err)
		}
	}
	writer.Close()
	target := realDir(t)
	if err = extractDirectory(&renamed, target, Owner{UID: operator.UID + 4000, GID: operator.GID + 4000}, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := ownerOf(filepath.Join(target, "config", "deployment.env")); err != nil || got.UID != os.Getuid() {
		t.Fatalf("owner: %+v %v", got, err)
	}
}

func TestExtractionStaysInsideTheTarget(t *testing.T) {
	for _, name := range []string{"../escape", "/absolute", "link/inside"} {
		outside, target := realDir(t), realDir(t)
		var archive bytes.Buffer
		writer := tar.NewWriter(&archive)
		if strings.HasPrefix(name, "link/") {
			if err := writer.WriteHeader(&tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: outside}); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0600, Uid: os.Getuid(), Gid: os.Getgid()}); err != nil {
			t.Fatal(err)
		}
		writer.Close()
		if err := extractDirectory(&archive, target, Owner{UID: os.Getuid(), GID: os.Getgid()}, nil); err == nil {
			t.Fatalf("%s accepted", name)
		}
		if entries, _ := os.ReadDir(outside); len(entries) != 0 {
			t.Fatalf("%s wrote outside", name)
		}
	}
}
