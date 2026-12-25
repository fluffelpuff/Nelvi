package update

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/instances"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"
)

var nativeV2ContextID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,511}$`)
var nativeV2ProfileName = regexp.MustCompile(`^nelvi-native-profile-[a-f0-9]{64}$`)
var nativeV2FullID = regexp.MustCompile(`^[a-f0-9]{64}$`)

type NativeV2ProfileEvidence struct {
	Name         string   `json:"name"`
	Organization string   `json:"organization"`
	User         string   `json:"user"`
	App          string   `json:"app"`
	Reservations []string `json:"reservations"`
}
type NativeV2SessionEvidence struct {
	ContainerID string `json:"containerId"`
	SessionID   string `json:"sessionId"`
	App         string `json:"app"`
	Running     bool   `json:"running"`
}
type NativeV2MigrationAssessment struct {
	Instance        string                    `json:"instance"`
	DaemonID        string                    `json:"daemonId"`
	Project         engine.Snapshot           `json:"project"`
	Profiles        []NativeV2ProfileEvidence `json:"profiles"`
	Sessions        []NativeV2SessionEvidence `json:"sessions"`
	Blockers        []string                  `json:"blockers"`
	ReadOnly        bool                      `json:"readOnly"`
	ReadyForCutover bool                      `json:"readyForCutover"`
}

func nativeV2Profile(raw, name, owner string) (NativeV2ProfileEvidence, error) {
	var v []struct {
		Name, Driver, Scope string
		Labels, Options     map[string]string
	}
	bad := errors.New("NATIVE_V2_LEGACY_PROFILE_OWNERSHIP_INVALID")
	if !nativeV2ProfileName.MatchString(name) || !nativeV2ContextID.MatchString(owner) || json.Unmarshal([]byte(raw), &v) != nil || len(v) != 1 {
		return NativeV2ProfileEvidence{}, bad
	}
	x := v[0]
	l := x.Labels
	p := NativeV2ProfileEvidence{Name: name, Organization: l["org.nelvi.organization-id"], User: l["org.nelvi.user-id"], App: l["org.nelvi.service-id"], Reservations: []string{}}
	if x.Name != name || x.Driver != "local" || x.Scope != "local" || len(x.Options) != 0 || l["org.nelvi.managed"] != "true" || l["org.nelvi.component"] != "native-user-profile" || l["org.nelvi.instance"] != owner || !nativeV2ContextID.MatchString(p.Organization) || !nativeV2ContextID.MatchString(p.User) || !nativeV2ContextID.MatchString(p.App) {
		return NativeV2ProfileEvidence{}, bad
	}
	b, _ := json.Marshal([]string{owner, p.Organization, p.User, p.App})
	if name != fmt.Sprintf("nelvi-native-profile-%x", sha256.Sum256(b)) {
		return NativeV2ProfileEvidence{}, bad
	}
	return p, nil
}

// Read the same Core identity the existing controller uses, from the exact
// owned controller container. Do not return or log its environment.
func nativeV2ControllerOwner(ctx context.Context, cli engine.Client, snapshot engine.Snapshot) (string, error) {
	for _, c := range snapshot.Containers {
		if c.Service != "nelvi-service-controller" {
			continue
		}
		v, e := cli.Inspect(ctx, c.ID)
		if e != nil {
			return "", e
		}
		if v.ID != c.ID || v.Config.Labels["org.nelvi.instance"] != snapshot.Instance || v.Config.Labels["org.nelvi.managed"] != "true" || v.Config.Labels["org.nelvi.component"] != "service-controller" {
			return "", errors.New("NATIVE_V2_CONTROLLER_OWNER_INVALID")
		}
		owner := ""
		found := false
		for _, line := range v.Config.Env {
			if strings.HasPrefix(line, "NELVI_SERVICE_CONTROLLER_CORE_INSTANCE=") {
				if found {
					return "", errors.New("NATIVE_V2_CONTROLLER_OWNER_AMBIGUOUS")
				}
				found = true
				owner = strings.TrimSpace(strings.TrimPrefix(line, "NELVI_SERVICE_CONTROLLER_CORE_INSTANCE="))
			}
		}
		if owner == "" {
			owner = "nelvi"
		}
		if !nativeV2ContextID.MatchString(owner) {
			return "", errors.New("NATIVE_V2_CONTROLLER_OWNER_INVALID")
		}
		return owner, nil
	}
	return "", errors.New("NATIVE_V2_CONTROLLER_MISSING")
}

func nativeV2LegacyInventory(ctx context.Context, cli engine.Client, owner string) ([]NativeV2ProfileEvidence, []NativeV2SessionEvidence, error) {
	profiles := []NativeV2ProfileEvidence{}
	sessions := []NativeV2SessionEvidence{}
	raw, e := cli.Run(ctx, "volume", "ls", "--filter", "name=nelvi-native-profile-", "--format", "{{.Name}}")
	if e != nil {
		return nil, nil, e
	}
	names := strings.Fields(raw)
	sort.Strings(names)
	for i, name := range names {
		if !nativeV2ProfileName.MatchString(name) || (i > 0 && name == names[i-1]) {
			return nil, nil, errors.New("NATIVE_V2_LEGACY_PROFILE_INVENTORY_INVALID")
		}
		raw, e = cli.Run(ctx, "volume", "inspect", name)
		if e != nil {
			return nil, nil, e
		}
		p, e := nativeV2Profile(raw, name, owner)
		if e != nil {
			return nil, nil, e
		}
		raw, e = cli.Run(ctx, "ps", "-aq", "--no-trunc", "--filter", "volume="+name)
		if e != nil {
			return nil, nil, e
		}
		ids := strings.Fields(raw)
		sort.Strings(ids)
		for j, id := range ids {
			if !nativeV2FullID.MatchString(id) || (j > 0 && id == ids[j-1]) {
				return nil, nil, errors.New("NATIVE_V2_LEGACY_RESERVATION_INVALID")
			}
		}
		p.Reservations = append(p.Reservations, ids...)
		profiles = append(profiles, p)
	}
	seen := map[string]bool{}
	for _, component := range []string{"native-session-installed", "native-session-fixture"} {
		raw, e = cli.Run(ctx, "ps", "-aq", "--no-trunc", "--filter", "label=org.nelvi.component="+component)
		if e != nil {
			return nil, nil, e
		}
		for _, id := range strings.Fields(raw) {
			if !nativeV2FullID.MatchString(id) || seen[id] {
				return nil, nil, errors.New("NATIVE_V2_LEGACY_SESSION_INVENTORY_INVALID")
			}
			seen[id] = true
			v, e := cli.Inspect(ctx, id)
			if e != nil {
				return nil, nil, e
			}
			l := v.Config.Labels
			if v.ID != id || l["org.nelvi.instance"] != owner || l["org.nelvi.managed"] != "true" || l["org.nelvi.component"] != component || !nativeV2ContextID.MatchString(l["org.nelvi.service-instance-id"]) || !nativeV2ContextID.MatchString(l["org.nelvi.service-id"]) {
				return nil, nil, errors.New("NATIVE_V2_LEGACY_SESSION_OWNERSHIP_INVALID")
			}
			sessions = append(sessions, NativeV2SessionEvidence{id, l["org.nelvi.service-instance-id"], l["org.nelvi.service-id"], v.State.Running})
		}
	}
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].ContainerID < sessions[j].ContainerID })
	return profiles, sessions, nil
}

// This is evidence for the existing host upgrade journal, not a second
// migration state machine. Labels alone never certify profile data, Core
// grants or signed replacements. No write operation is performed.
func AssessNativeV2Migration(ctx context.Context, reg instances.Registry, cli engine.Client, inst instances.Instance) (NativeV2MigrationAssessment, error) {
	// P13 verification is not an activation prerequisite after the owner's
	// decision. Actual migration and signed replacement prerequisites remain.
	out := NativeV2MigrationAssessment{Instance: inst.ID, ReadOnly: true, Blockers: []string{"CANONICAL_PROFILE_TRANSFER_NOT_IMPLEMENTED", "SIGNED_V2_REPLACEMENTS_NOT_VERIFIED"}}
	checkLock := func() error {
		locked, e := reg.Locked(inst.ID)
		if e != nil {
			return e
		}
		if locked {
			return errors.New("NATIVE_V2_INSTANCE_UPGRADE_LOCKED")
		}
		return nil
	}
	if e := checkLock(); e != nil {
		return out, e
	}
	s, e := cli.SnapshotProject(ctx, reg.Home, inst)
	if e != nil {
		return out, e
	}
	out.Project = s
	out.DaemonID = s.DaemonID
	owner, e := nativeV2ControllerOwner(ctx, cli, s)
	if e != nil {
		return out, e
	}
	out.Profiles, out.Sessions, e = nativeV2LegacyInventory(ctx, cli, owner)
	if e != nil {
		return out, e
	}
	again, e := cli.SnapshotProject(ctx, reg.Home, inst)
	if e != nil {
		return out, e
	}
	if e = s.SameIdentities(again); e != nil {
		return out, e
	}
	owner2, e := nativeV2ControllerOwner(ctx, cli, again)
	if e != nil || owner != owner2 {
		return out, errors.New("NATIVE_V2_CONTROLLER_OWNER_CHANGED")
	}
	p, ss, e := nativeV2LegacyInventory(ctx, cli, owner2)
	if e != nil {
		return out, e
	}
	if !reflect.DeepEqual(p, out.Profiles) || !reflect.DeepEqual(ss, out.Sessions) {
		return out, errors.New("NATIVE_V2_LEGACY_INVENTORY_CHANGED")
	}
	if e = checkLock(); e != nil {
		return out, e
	}
	if len(out.Sessions) > 0 {
		out.Blockers = append(out.Blockers, "LEGACY_SESSION_RESERVATIONS_PRESENT")
	}
	for _, p := range out.Profiles {
		if len(p.Reservations) > 0 {
			out.Blockers = append(out.Blockers, "LEGACY_PROFILE_RESERVATIONS_PRESENT")
			break
		}
	}
	return out, nil
}

// NativeV2ProfileProof protects actual current profile records across image
// replacement. This does not migrate a historical data format, read file
// contents, or claim that a legacy application can interpret the profile.
type NativeV2ProfileProof struct {
	Volume string `json:"volume"`
	Digest string `json:"digest"`
	Count  int    `json:"count"`
}

func (j DurableJournal) validateNativeV2Profiles() error {
	if !j.NativeV2ProfileFence {
		if j.NativeV2Profiles != nil {
			return errors.New("NATIVE_PROFILE_FENCE_UNPLANNED")
		}
		return nil
	}
	if !j.NativeV2Reconcile || j.NativeV2Candidates == nil || j.NativeV2Mounts == nil {
		return errors.New("NATIVE_PROFILE_FENCE_WITHOUT_TOPOLOGY")
	}
	phase := j.Phase
	after := false
	switch phase {
	case FilesActivated, ControllerActivated, CoreStarting, FrontendStarting, HandoverReady, CoreCompleted, Committed:
		after = true
	}
	p := j.NativeV2Profiles
	if p == nil {
		if after {
			return errors.New("NATIVE_PROFILE_FENCE_MISSING")
		}
		return nil
	}
	if (!after && j.PendingStep != FilesActivated) || !operationRe.MatchString(j.OperationID) || p.Volume != "nelvi-native-runtime-v2-"+j.InstanceID || !nativeV2FullID.MatchString(p.Digest) || p.Count < 0 || p.Count > 4096 {
		return errors.New("NATIVE_PROFILE_FENCE_INVALID")
	}
	return nil
}

func (s JournalStore) bindNativeV2Profiles(expected DurableJournal, proof NativeV2ProfileProof) (DurableJournal, error) {
	j, err := s.Read()
	if err != nil {
		return j, err
	}
	if j.OperationID != expected.OperationID || j.EngineID != expected.EngineID || j.Checksum != expected.Checksum || !j.NativeV2ProfileFence || j.NativeV2Profiles != nil || j.PendingStep != FilesActivated {
		return j, errors.New("NATIVE_PROFILE_FENCE_NOT_AUTHORIZED")
	}
	j.NativeV2Profiles = &proof
	if err = j.validateNativeV2Profiles(); err != nil {
		return j, err
	}
	lock, err := s.lockDir()
	if err != nil {
		return j, err
	}
	if err = writeJournal(filepath.Join(lock, "journal.json"), j, false); err != nil {
		return j, err
	}
	j.Checksum, _ = j.digest()
	return j, nil
}

// The volume-nocopy root exists before the manager's first start. Narrow its
// default mode only on the owned, stopped volume before binding the proof.
// The pinned manager image also supports recovery of an interrupted cutover.
const nativeV2ProfileRootInit = `
root=$1
test -d "$root" && test ! -L "$root" || exit 1
case "$(stat -c '%u:%g:%a' "$root")" in
  0:0:700) ;;
  0:0:755) chmod 0700 "$root" ;;
  *) exit 1 ;;
esac
test "$(stat -c '%u:%g:%a' "$root")" = 0:0:700
`

func nativeV2ProfileRootArgs(volume, image string) []string {
	return []string{"run", "--rm", "--pull", "never", "--network", "none", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges=true", "--no-healthcheck", "--pids-limit", "32", "--memory", "128m", "--cpus", "0.5", "--user", "0:0", "--mount", "type=volume,source=" + volume + ",target=/var/lib/nelvi/native,volume-nocopy", "--entrypoint", "/bin/sh", image, "-ec", "mountpoint -q \"$1\"; " + nativeV2ProfileRootInit, "nelvi-profile-root", "/var/lib/nelvi/native"}
}

// Moby can force slave propagation on a volume beneath the daemon root.
// Privatize only the exact disposable reader's mount, from the already
// verified DinD carrier. Never mount an alias in the carrier namespace:
// that depends on its parent mount propagation and can fail on Docker Desktop.
// The pinned manager still runs with zero capabilities and independently
// verifies its read-only private mount. For a disabled target, the same
// bounded inventory command uses the pinned controller launcher and the
// manifest-bound manager executable instead of building unused Native images.
const nativeV2PrivateInventory = `
set -eu
umask 077
src=$1
image=$2
daemon=$3
operation=$4
manager=${5:-}
manager_digest=${6:-}
volume=${src%/_data}; volume=${volume##*/}
base=/run/nelvi-native-profile-inventory
alias=$base/$operation
name=nelvi-native-profile-inventory-$operation
reader=
stage=NATIVE_PROFILE_READER_AUTHORITY_INVALID
check_daemon() { test "$(docker info --format '{{.ID}}')" = "$daemon" && test "$(docker info --format '{{.DockerRootDir}}')" = /var/lib/docker; }
identity() { stat -c '%d:%i' "$1"; }
check_manager() {
  if test -z "$manager"; then test -z "$manager_digest"; return; fi
  test -n "$manager_digest" && test -f "$manager" && test -x "$manager" &&
  test "$(readlink -f "$manager")" = "$manager" &&
  test "$(sha256sum "$manager" | cut -d ' ' -f 1)" = "$manager_digest"
}
check_source() {
  check_daemon && test "$src" = "/var/lib/docker/volumes/$volume/_data" &&
  test "$(readlink -f "$src")" = "$src" && test -d "$src" && test ! -L "$src" &&
  test "$(stat -c '%u:%g:%a' "$src")" = 0:0:700 &&
  awk -v p="$src/" 'index($5,p)==1 {bad=1} END {exit bad}' /proc/self/mountinfo
}
check_reader() {
  reader_failure=NATIVE_PROFILE_READER_INSPECT_FAILED
  # CapAdd is nullable in Docker inspect JSON. Avoid len on null. Bind mounts
  # carry no Name key in newer Docker, so read it with index.
  details=$(docker inspect --type container --format '{{.Id}}|{{.Name}}|{{.Image}}|{{index .Config.Labels "org.nelvi.profile-inventory.operation"}}|{{index .Config.Labels "org.nelvi.profile-inventory.daemon"}}
{{.HostConfig.Privileged}}|{{.HostConfig.ReadonlyRootfs}}|{{.HostConfig.NetworkMode}}|{{.Config.User}}|{{json .HostConfig.CapDrop}}|{{if .HostConfig.CapAdd}}present{{else}}none{{end}}|{{json .HostConfig.SecurityOpt}}|{{.HostConfig.AutoRemove}}|{{json .Config.Entrypoint}}|{{json .Config.Cmd}}
{{len .Mounts}}|{{range .Mounts}}{{if eq .Destination "/var/lib/nelvi/native"}}{{.Type}}|{{.Name}}|{{.Source}}|{{.Destination}}|{{.RW}}{{end}}{{end}}{{range .Mounts}}{{if ne .Destination "/var/lib/nelvi/native"}}|{{.Type}}|{{with index . "Name"}}{{.}}{{end}}|{{.Source}}|{{.Destination}}|{{.RW}}{{end}}{{end}}' "$1") || return 1
  reader_failure=NATIVE_PROFILE_READER_IDENTITY_INVALID
  {
    IFS= read -r reader_identity || return 1
    test "$reader_identity" = "$1|/$name|$image|$operation|$daemon" || return 1
    reader_failure=NATIVE_PROFILE_READER_ISOLATION_INVALID
    IFS= read -r reader_isolation || return 1
    test "$reader_isolation" = 'false|true|none|0:0|["ALL"]|none|["no-new-privileges=true"]|true|["/bin/sleep"]|["120"]' || return 1
    reader_failure=NATIVE_PROFILE_READER_VOLUME_INVALID
    IFS= read -r reader_volume || return 1
    if test -z "$manager"; then
      test "$reader_volume" = "1|volume|$volume|$src|/var/lib/nelvi/native|false" || return 1
    else
      test "$reader_volume" = "2|volume|$volume|$src|/var/lib/nelvi/native|false|bind||$manager|/usr/local/bin/nelvi-native-manager|false" || return 1
    fi
    if IFS= read -r reader_extra; then return 1; fi
  } <<NELVI_READER_INSPECT
$details
NELVI_READER_INSPECT
  reader_failure=
}
valid_id() { test "${#1}" = 64 && case "$1" in *[!0-9a-f]*) return 1;; *) return 0;; esac; }
remove_reader() {
  test -n "$reader" || return 0
  check_daemon || return 1
  # --rm can win the race with explicit removal after the bounded sleep.
  current=$(docker ps -a --no-trunc --filter "id=$reader" --format '{{.ID}}') || return 1
  test -n "$current" || return 0
  test "$current" = "$reader" && check_reader "$reader" || return 1
  if docker rm -f "$reader" >/dev/null; then return 0; fi
  current=$(docker ps -a --no-trunc --filter "id=$reader" --format '{{.ID}}') || return 1
  test -z "$current"
}
finish() {
  status=$?; trap - EXIT
  exec 5<&- 6<&- 7<&- 8<&-
  if test "$status" != 0; then echo "$stage" >&2; fi
  if ! remove_reader; then echo NATIVE_PROFILE_READER_CLEANUP_FAILED >&2; exit 1; fi
  exit "$status"
}
trap finish EXIT
trap 'exit 1' HUP INT TERM
check_source
check_manager
original=$(identity "$src")
stage=NATIVE_PROFILE_READER_LOCK_FAILED
test "$(readlink -f /run)" = /run
if test ! -e "$base" && test ! -L "$base"; then mkdir -m 0700 "$base"; fi
test -d "$base" && test ! -L "$base" && test "$(readlink -f "$base")" = "$base" && test "$(stat -c '%u:%g:%a' "$base")" = 0:0:700 || exit 1
exec 9<"$base"
flock -w 10 9
stage=NATIVE_PROFILE_READER_RECOVERY_FAILED
old=$(docker ps -a --no-trunc --filter "name=^/$name$" --format '{{.ID}}')
if test -n "$old"; then
  valid_id "$old" && check_reader "$old" || exit 1
  reader=$old; remove_reader || exit 1; reader=
fi
# Recover only an exact leftover alias of the previous failed transaction.
# No new alias or host mount is created by this implementation.
if test -e "$alias" || test -L "$alias"; then
  test -d "$alias" && test ! -L "$alias" && test "$(readlink -f "$alias")" = "$alias" || exit 1
  awk -v p="$alias/" 'index($5,p)==1 {bad=1} END {exit bad}' /proc/self/mountinfo
  if mountpoint -q "$alias"; then
    test "$(identity "$alias")" = "$original" || exit 1
    awk -v p="$alias" '$5==p {n++} END {exit n!=1}' /proc/self/mountinfo
    mount --make-private "$alias"; umount "$alias"
  fi
  test "$(stat -c '%u:%g:%a' "$alias")" = 0:0:700 && rmdir "$alias" || exit 1
fi
stage=NATIVE_PROFILE_READER_SOURCE_CHANGED
check_source && test "$(identity "$src")" = "$original" || exit 1
stage=NATIVE_PROFILE_READER_CREATE_FAILED
# The reader has no capability to change its own mounts. Its bounded idle
# process only keeps the namespace alive for the trusted carrier setup.
set --
if test -n "$manager"; then
  check_manager
  set -- --mount "type=bind,source=$manager,target=/usr/local/bin/nelvi-native-manager,readonly"
fi
new=$(docker run --detach --rm --name "$name" --label "org.nelvi.profile-inventory.operation=$operation" --label "org.nelvi.profile-inventory.daemon=$daemon" --pull never --network none --read-only --cap-drop ALL --security-opt no-new-privileges=true --no-healthcheck --pids-limit 32 --memory 128m --cpus 0.5 --user 0:0 --mount "type=volume,source=$volume,target=/var/lib/nelvi/native,readonly,volume-nocopy" "$@" --entrypoint /bin/sleep "$image" 120)
stage=NATIVE_PROFILE_READER_IDENTITY_INVALID
valid_id "$new" || exit 1
reader=$new
check_reader "$reader" || { stage=$reader_failure; exit 1; }
stage=NATIVE_PROFILE_READER_NAMESPACE_INVALID
reader_pid() { docker inspect --type container --format '{{if .State.Running}}{{.State.Pid}}{{end}}' "$reader"; }
pid=$(reader_pid)
case "$pid" in ''|*[!0-9]*) exit 1;; esac
test "$pid" -gt 1
# Pin namespace and root handles before entering, not a recycled PID.
exec 8<"/proc/$pid/ns/mnt"
exec 7<"/proc/$pid/root"
exec 6<"/proc/$pid/ns/pid"
exec 5<"/proc/$pid/ns/net"
check_handle() {
  held=$(stat -Lc '%d:%i' "$1") || return 1
  observed=$(stat -Lc '%d:%i' "$2") || return 1
  test -n "$held" && test "$held" = "$observed" || return 1
  if test -n "${3:-}"; then
    carrier=$(stat -Lc '%d:%i' "$3") || return 1
    test -n "$carrier" && test "$held" != "$carrier" || return 1
  fi
}
check_handles() {
  test "$(reader_pid)" = "$pid" && check_reader "$reader" &&
  check_handle /proc/self/fd/8 "/proc/$pid/ns/mnt" /proc/self/ns/mnt &&
  check_handle /proc/self/fd/7 "/proc/$pid/root" &&
  check_handle /proc/self/fd/6 "/proc/$pid/ns/pid" /proc/self/ns/pid &&
  check_handle /proc/self/fd/5 "/proc/$pid/ns/net" /proc/self/ns/net
}
check_handles
stage=NATIVE_PROFILE_READER_PRIVATE_MOUNT_FAILED
# Enter only the pinned disposable namespace. The carrier, not the reader,
# performs this one fixed mount operation. It changes no volume contents or
# source mount flags. Check read-only, exact inode and no nested mounts both
# before and after the operation. The reader receives no additional privilege.
nsenter --mount=/proc/self/fd/8 --pid=/proc/self/fd/6 --net=/proc/self/fd/5 --root=/proc/self/fd/7 --wd=/proc/self/fd/7 -- /bin/sh -ec '
  root=/var/lib/nelvi/native
  test "$(stat -c "%d:%i" "$root")" = "$1"
  verify() {
    awk -v p="$root" -v private="$1" '\''
      $5==p {n++; if ((","$6",") !~ /,ro,/) bad=1; if(private=="yes") for(i=7;i<=NF && $i!="-";i++) if($i ~ /^(shared:|master:|propagate_from:)/) bad=1}
      index($5,p"/")==1 {bad=1}
      END {exit (n!=1 || bad)}'\'' /proc/self/mountinfo
  }
  verify no
  mount --make-private "$root"
  verify yes
  test "$(stat -c "%d:%i" "$root")" = "$1"
' nelvi-private-reader "$original"
check_handles
stage=NATIVE_PROFILE_READER_INVENTORY_FAILED
check_manager
if test -n "$manager"; then
  test "$(docker exec "$reader" sha256sum /usr/local/bin/nelvi-native-manager | cut -d ' ' -f 1)" = "$manager_digest"
fi
proof=$(docker exec "$reader" /usr/local/bin/nelvi-native-manager profile-inventory)
check_manager
check_handles
check_source && test "$(identity "$src")" = "$original" || exit 1
stage=NATIVE_PROFILE_READER_CLEANUP_FAILED
exec 5<&- 6<&- 7<&- 8<&-
remove_reader; reader=
printf '%s\n' "$proof"
`

func nativeV2ProfileInventoryArgs(outerID string, v nativeV2StageVolume, image, daemon, operation string, manager ...string) []string {
	return append([]string{"exec", outerID, "sh", "-ec", nativeV2PrivateInventory, "nelvi-profile-inventory", v.Mountpoint, image, daemon, operation}, manager...)
}

// Only the canonical release executable is eligible for the disabled-target
// offline reader. The executable is already built with the release inventory.
func nativeProfileManagerArtifact(meta Manifest) (string, error) {
	const executable = "bin/nelvi-native-manager"
	if meta.Services["nelvi-native-manager"].Executable != executable || !releaseFileDigest.MatchString(meta.Files[executable]) {
		return "", errors.New("NATIVE_PROFILE_MANAGER_ARTIFACT_INVALID")
	}
	return meta.Files[executable], nil
}

// The candidate image is already pinned in the update journal. The only
// mutation allowed is narrowing the root mode before the first proof. The
// inventory itself always has a read-only volume, no capabilities, no network,
// no daemon socket and bounded resources. Pre/post checks pin volume consumers
// and both stopped writers. Inspect always calls with prepareRoot=false.
func (x LiveUpdate) observeNativeV2Profiles(ctx context.Context, j DurableJournal, prepareRoot bool) (NativeV2ProfileProof, error) {
	var zero NativeV2ProfileProof
	if !j.NativeV2ProfileFence || j.PendingStep != FilesActivated || j.NativeV2Candidates == nil || (j.NativeV2Target == nil && (j.NativeV2Mounts == nil || j.NativeV2Mounts.Staged == nil)) {
		return zero, errors.New("NATIVE_PROFILE_FENCE_NOT_AUTHORIZED")
	}
	if prepareRoot && j.NativeV2Profiles != nil {
		return zero, errors.New("NATIVE_PROFILE_ROOT_ALREADY_ATTESTED")
	}
	check := func() error {
		snap, err := x.pinnedSnapshot(ctx, j)
		if err != nil {
			return err
		}
		if !stopped(snap) {
			return errors.New("NATIVE_PROFILE_WRITERS_ACTIVE")
		}
		if j.NativeV2Target != nil {
			ok, e := nativeV2WritersRunning(ctx, x.Docker, j.NativeV2Target, false)
			if e != nil {
				return e
			}
			if !ok {
				return errors.New("NATIVE_PROFILE_WRITERS_ACTIVE")
			}
		}
		return ctx.Err()
	}
	if err := check(); err != nil {
		return zero, err
	}
	p := *j.NativeV2Candidates
	if err := verifyNativeV2CandidateImages(ctx, x.Docker.Run, p, j.InstanceID, j.EngineID, j.TargetRelease, p.Architecture, j.nativeRuntimeDisabled()); err != nil {
		return zero, err
	}
	var image string
	var manager []string
	if len(p.Images) == 0 {
		// Selection validation above permits this only for a disabled target.
		// Verify the existing controller launcher and bind only the exact
		// release executable, not the release tree or any controller socket.
		actual, err := inspectControllerImage(ctx, x.Docker, j.TargetRelease)
		if err != nil || actual != j.ControllerImageID {
			return zero, errors.New("NATIVE_PROFILE_CONTROLLER_IMAGE_CHANGED")
		}
		_, meta, manifestSHA, err := DeploymentRelease(x.Registry.Home, j.TargetRelease)
		if err != nil || manifestSHA != j.ReleaseManifestSHA256 {
			return zero, errors.New("NATIVE_PROFILE_RELEASE_CHANGED")
		}
		digest, err := nativeProfileManagerArtifact(meta)
		if err != nil {
			return zero, err
		}
		image = j.ControllerImageID
		manager = []string{dinDReleaseBase + "/" + j.TargetRelease + "/bin/nelvi-native-manager", digest}
	} else {
		image = p.Images[0].ImageID
	}
	volume := "nelvi-native-runtime-v2-" + j.InstanceID
	raw, err := x.Docker.Run(ctx, "volume", "inspect", volume)
	if err != nil {
		return zero, err
	}
	v, err := nativeV2StageVolumeProof(raw, j.InstanceID, volume, "native-runtime-system")
	if err != nil {
		return zero, err
	}
	if err = check(); err != nil {
		return zero, err
	}
	cli := x.Docker
	cli.Timeout = 60 * time.Second
	if prepareRoot {
		if _, err = cli.Run(ctx, nativeV2ProfileRootArgs(volume, image)...); err != nil {
			return zero, fmt.Errorf("NATIVE_PROFILE_ROOT_INITIALIZATION_FAILED: %w", err)
		}
		if err = check(); err != nil {
			return zero, err
		}
	}
	return x.readNativeV2ProfileEvidence(ctx, j, v, image, check, manager...)
}

// The bounded offline inventory uses the caller’s exact quiescence check.
func (x LiveUpdate) readNativeV2ProfileEvidence(ctx context.Context, j DurableJournal, v nativeV2StageVolume, image string, check func() error, manager ...string) (NativeV2ProfileProof, error) {
	var zero NativeV2ProfileProof
	cli := x.Docker
	cli.Timeout = 60 * time.Second
	if err := check(); err != nil {
		return zero, err
	}
	if err := nativeV2VolumeDirectory(ctx, cli, check, v.Mountpoint, false, false, false); err != nil {
		return zero, err
	}
	outer, err := getDinDOuter(ctx, cli, cli.InnerContainer)
	if err != nil || !outer.State.Running || verifyDinDOuterIdentity(outer, j.InstanceID) != nil || !nativeV2FullID.MatchString(outer.ID) || !operationRe.MatchString(j.OperationID) {
		return zero, errors.New("NATIVE_PROFILE_DIND_AUTHORITY_INVALID")
	}
	raw, err := cli.RunHost(ctx, nativeV2ProfileInventoryArgs(outer.ID, v, image, j.EngineID, j.OperationID, manager...)...)
	if err != nil {
		return zero, fmt.Errorf("NATIVE_PROFILE_OFFLINE_INVENTORY_FAILED: %w", err)
	}
	var evidence struct {
		Digest string `json:"digest"`
		Count  int    `json:"count"`
	}
	if json.Unmarshal([]byte(raw), &evidence) != nil || !nativeV2FullID.MatchString(evidence.Digest) || evidence.Count < 0 || evidence.Count > 4096 {
		return zero, errors.New("NATIVE_PROFILE_FENCE_RESULT_INVALID")
	}
	if err = check(); err != nil {
		return zero, err
	}
	return NativeV2ProfileProof{Volume: v.Name, Digest: evidence.Digest, Count: evidence.Count}, nil
}
