#!/bin/bash
set -euo pipefail
umask 077
# The managed runtime preserves the fixed executable paths used by sandbox
# mounts and peer identity checks. The immutable release is mounted read-only.
artifact_names=(nelvi-native-manager nelvi-native-relay nelvi-nwc)
active_artifact_dir() {
    local active
    IFS= read -r active < /nelvi/instance/runtime/active-release || return 1
    [[ $active =~ ^[0-9]{2}\.(0[1-9]|1[0-2])\.[0-9]{1,3}\.[0-9]{6}[1-9][0-9]*(-dev)?$ ]] || return 1
    printf '/nelvi/releases/%s/bin' "$active"
}
artifact_digest() {
    local name
    for name in "${artifact_names[@]}"; do
        sha256sum "$1/$name" | cut -d' ' -f1 || return 1
    done | sha256sum | cut -d' ' -f1
}
if [[ ${1:-} == verify ]]; then
    [[ -f /opt/nelvi-release-artifacts && $# == 3 ]]
    dir=$(active_artifact_dir)
    [[ $dir == "/nelvi/releases/$2/bin" ]]
    [[ $(stat -Lc '%d:%i' /proc/1/exe) == "$(stat -Lc '%d:%i' "$dir/nelvi-native-manager")" ]]
    for name in "${artifact_names[@]}"; do
        [[ $(stat -Lc '%d:%i' "/usr/local/bin/$name") == "$(stat -Lc '%d:%i' "$dir/$name")" ]]
    done
    [[ $(artifact_digest /usr/local/bin) == "$3" ]]
    exit
fi
root=/var/lib/nelvi/native
if [[ $# != 0 ]]; then
    [[ $# == 1 && ( $1 == apk-oci-self-test || $1 == native-direct-self-test ) ]] || exit 1
    [[ ! -e /run/nelvi-native-control && ! -L /run/nelvi-native-control && ! -e /run/nelvi-native-gateway && ! -L /run/nelvi-native-gateway ]] || exit 1
    mountpoint -q "$root" && [[ -d "$root" && ! -L "$root" ]] || exit 1
    entries=$(ls -A -- "$root") || exit 1
    [[ -z "$entries" ]] || exit 1
fi
# Inspect exactly one owned mount and no nested mounts. Preserve its identity
# and VFS/superblock flags; only the propagation relationship may change.
mount_proof() {
    awk -v p="$1" -v mode="$2" -v private="$3" '
        $5==p {
            n++
            if ((","$6",") !~ (","mode",") || ((","$6",") ~ /,rw,/) == ((","$6",") ~ /,ro,/)) bad=1
            for(i=7;i<=NF && $i!="-";i++)
                if(private=="yes" && $i ~ /^(shared:|master:|propagate_from:)/) bad=1
            if(i+3!=NF || $(i+1)=="overlay") bad=1
            proof=$1" "$2" "$3" "$4" "$5" "$6" "$(i+1)" "$(i+2)" "$(i+3)
        }
        index($5,p"/")==1 {bad=1}
        END {if(n!=1 || bad) exit 1; print proof}
    '
}
private_mount() {
    local path="$1" mode="$2" before after identity
    [[ -d "$path" && ! -L "$path" ]] || return 1
    before=$(mount_proof "$path" "$mode" no </proc/self/mountinfo) || return 1
    identity=$(stat -c '%d:%i' "$path") || return 1
    mount --make-private "$path" || return 1
    after=$(mount_proof "$path" "$mode" yes </proc/self/mountinfo) || return 1
    [[ "$before" == "$after" && "$identity" == "$(stat -c '%d:%i' "$path")" ]]
}
rm -f /run/nelvi-native-ready
mountpoint -q "$root" || { echo 'P2_STORAGE_NOT_MOUNTED' >&2; exit 1; }
[[ -d "$root" && ! -L "$root" && $(stat -c '%u:%g' "$root") == 0:0 ]]
[[ $(findmnt -rn -o FSTYPE -T "$root" | tr -d '[:space:]') != overlay ]]
# Docker volumes can arrive as slave mounts inside the existing DinD topology.
# Narrow only the exact volume mounts in this Runtime namespace, before the
# overlay test or manager recovery. Never change the carrier's propagation.
private_mount "$root" rw || { echo 'P2_STORAGE_PRIVATE_MOUNT_FAILED' >&2; exit 1; }
# The staged/active v2 contract also has these coordination volumes. The
# standalone storage probe has neither; any present path must be an exact
# mount. Preserve the gateway reader's read-only boundary.
for path in /run/nelvi-native-control /run/nelvi-native-gateway; do
    if [[ -e "$path" || -L "$path" ]]; then
        mode=rw
        [[ "$path" != /run/nelvi-native-gateway ]] || mode=ro
        private_mount "$path" "$mode" || { echo 'P2_STORAGE_PRIVATE_COORDINATION_MOUNT_FAILED' >&2; exit 1; }
    fi
done
case "$(stat -c '%a' "$root")" in
    700) ;;
    755) chmod 0700 "$root" ;;
    *) echo 'P2_STORAGE_ROOT_MODE_INVALID' >&2; exit 1 ;;
esac
[[ $(stat -c '%u:%g:%a' "$root") == 0:0:700 ]]
probe=$(mktemp -d "$root/.p2-overlay.XXXXXXXX")
cleanup() {
    if mountpoint -q "$probe/merged"; then umount "$probe/merged" || return 1; fi
    rm -rf -- "$probe"
}
trap cleanup EXIT
mkdir "$probe/lower" "$probe/upper" "$probe/work" "$probe/merged"
printf 'immutable\n' > "$probe/lower/check"
mount -t overlay overlay -o "lowerdir=$probe/lower,upperdir=$probe/upper,workdir=$probe/work" "$probe/merged"
[[ $(cat "$probe/merged/check") == immutable ]]
printf 'private\n' > "$probe/merged/check"
[[ $(cat "$probe/lower/check") == immutable && $(cat "$probe/upper/check") == private ]]
cleanup
trap - EXIT
for name in apps profiles cache sessions; do
    path="$root/$name"
    if [[ ! -e "$path" && ! -L "$path" ]]; then mkdir -m 0700 "$path"; fi
    [[ -d "$path" && ! -L "$path" && $(stat -c '%u:%g:%a' "$path") == 0:0:700 ]]
done
if [[ -f /opt/nelvi-release-artifacts ]]; then
    if [[ $# == 1 ]]; then
        # Pre-cutover probes use only the already verified target bin directory,
        # never the still-active old release pointer.
        dir=/nelvi/native-artifacts
        mountpoint -q "$dir"
    else
        dir=$(active_artifact_dir)
    fi
    for name in "${artifact_names[@]}"; do
        source="$dir/$name"
        target="/usr/local/bin/$name"
        [[ -f $source && ! -L $source && $(stat -c '%a' "$source") == 555 ]]
        mount --bind "$source" "$target"
        mount --make-private "$target"
        mount -o remount,bind,ro,nosuid,nodev "$target"
    done
fi
printf 'P2_STORAGE_PASS\n'
# Readiness is published by PID 1 only after P3 delegation succeeds.
exec /usr/local/bin/nelvi-native-manager "$@"
