package update

import (
	"context"
	"fmt"
	"nelvi.host/internal/engine"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRetentionUsesActualPreviousReleaseAndProtectsSharedIDs(t *testing.T) {
	const source = "26.11.0.2611278"
	const target = "26.11.0.26112711"
	digest := func(c string) string { return "sha256:" + strings.Repeat(c, 64) }
	current := DurableJournal{Phase: Committed, EngineID: "daemon-a", Project: "nelvi-a", SourceRelease: source, TargetRelease: target, NativeRuntimeImageID: digest("a")}
	prior := DurableJournal{Phase: Committed, EngineID: "daemon-a", Project: "nelvi-a", SourceRelease: "26.11.0.2611274", TargetRelease: source, NativeRuntimeImageID: digest("b"), ReleaseImageProofs: []releaseImageProof{{"inner", "daemon-a", "nelvi-terminal-runtime", "26.11.0.2611274", digest("c")}}}
	old := DurableJournal{Phase: Committed, EngineID: "daemon-a", Project: "nelvi-a", TargetRelease: "26.11.0.2611274", NativeRuntimeImageID: digest("d"), ControllerImageID: digest("a")}
	foreign := old
	foreign.EngineID = "daemon-b"
	pending := old
	pending.Phase = AppStopped
	newer := old
	newer.TargetRelease = "26.11.0.26112710"
	newer.NativeRuntimeImageID = digest("e")
	expired, keep := retentionPlan(current, []DurableJournal{prior, old, foreign, pending, newer})
	if len(expired) != 1 || expired[0].TargetRelease != old.TargetRelease {
		t.Fatalf("wrong expired states: %+v", expired)
	}
	if !keep[digest("a")] || !keep[digest("b")] || !keep[digest("e")] || keep[digest("c")] || keep[digest("d")] {
		t.Fatalf("wrong protected IDs: %+v", keep)
	}
	if olderThan(source, source) || olderThan(target, source) || !olderThan("26.11.0.2611274", source) {
		t.Fatal("wrong retention ordering")
	}
}

func TestRetentionRejectsUncommittedBeforeDockerOrFilesystem(t *testing.T) {
	x := LiveUpdate{}
	for _, phase := range []Phase{Planned, AppStopped, CoreCompleted} {
		err := x.retainCommitted(context.Background(), DurableJournal{Phase: phase})
		if err == nil || err.Error() != "RETENTION_REQUIRES_COMMITTED_JOURNAL" {
			t.Fatalf("%s: %v", phase, err)
		}
	}
}

func TestReleaseLifecycleLockSerializesMutators(t *testing.T) {
	home := t.TempDir()
	unlock, err := LockReleaseLifecycle(home)
	if err != nil {
		t.Fatal(err)
	}
	if u, e := LockReleaseLifecycle(home); e == nil {
		u()
		unlock()
		t.Fatal("concurrent release lifecycle accepted")
	}
	unlock()
	u, e := LockReleaseLifecycle(home)
	if e != nil {
		t.Fatal(e)
	}
	u()
}

func TestRetireInnerImageAndArchive(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("production script runs in Linux DinD")
	}
	for _, tool := range []string{"flock", "stat", "grep", "find"} {
		if _, e := exec.LookPath(tool); e != nil {
			t.Skip(tool + " missing")
		}
	}
	const release = "26.11.0.2611274"
	const tag = "nelvi-native-runtime:" + release
	id := "sha256:" + strings.Repeat("a", 64)
	for _, tc := range []struct {
		name, refs, inspect, daemon string
		remove, fail                bool
	}{
		{"unreferenced", "", fmt.Sprintf(`%s|native-runtime-base|%s|["%s"]|[]`, id, release, tag), "daemon-a", true, false},
		{"stopped-container", "container-id", fmt.Sprintf(`%s|native-runtime-base|%s|["%s"]|[]`, id, release, tag), "daemon-a", false, false},
		{"other-alias", "", fmt.Sprintf(`%s|native-runtime-base|%s|["%s","foreign:tag"]|[]`, id, release, tag), "daemon-a", false, false},
		{"wrong-label", "", fmt.Sprintf(`%s|foreign|%s|["%s"]|[]`, id, release, tag), "daemon-a", false, false},
		{"wrong-daemon", "", fmt.Sprintf(`%s|native-runtime-base|%s|["%s"]|[]`, id, release, tag), "daemon-b", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			coord := filepath.Join(base, "coord")
			archive := filepath.Join(coord, "recovery", strings.TrimPrefix(id, "sha256:"))
			if e := os.MkdirAll(archive, 0700); e != nil {
				t.Fatal(e)
			}
			if e := os.Chmod(coord, 0750); e != nil {
				t.Fatal(e)
			}
			for _, name := range []string{"image.tar", "image.sha256"} {
				if e := os.WriteFile(filepath.Join(archive, name), []byte("old"), 0600); e != nil {
					t.Fatal(e)
				}
			}
			other := filepath.Join(coord, "recovery", strings.Repeat("b", 64))
			if e := os.Mkdir(other, 0700); e != nil {
				t.Fatal(e)
			}
			fake := filepath.Join(base, "docker")
			body := `#!/bin/sh
set -eu
case "$1:$2" in
 info:--format) printf '%s\n' "$MOCK_DAEMON";;
 image:ls) if test ! -f "$MOCK_REMOVED"; then case "$*" in *Repository*) printf '%s|%s\n' "$MOCK_TAG" "$MOCK_ID";; *) printf '%s\n' "$MOCK_ID";; esac; fi;;
 ps:-aq) printf '%s\n' "$MOCK_REFS";;
 image:inspect) printf '%s\n' "$MOCK_INSPECT";;
 image:rm) test "$3" = --no-prune; test "$4" = "$MOCK_ID"; touch "$MOCK_REMOVED";;
 *) exit 99;;
esac
`
			if e := os.WriteFile(fake, []byte(body), 0700); e != nil {
				t.Fatal(e)
			}
			// Only the fixture root and owner are substituted; the production shell
			// instructions and Docker arguments run unchanged.
			script := strings.ReplaceAll(retireInnerImageScript, "/opt/nelvi/native-image-coordination", coord)
			for _, mode := range []string{"750", "700", "600"} {
				script = strings.ReplaceAll(script, "= 0:"+mode, fmt.Sprintf("= %d:%s", os.Geteuid(), mode))
			}
			removed := filepath.Join(base, "removed")
			cmd := exec.Command("sh", "-ec", script, "nelvi-retention", "daemon-a", tag, id, "native-runtime-base", release)
			cmd.Env = append(os.Environ(), "PATH="+base+":"+os.Getenv("PATH"), "MOCK_TAG="+tag, "MOCK_ID="+id, "MOCK_REFS="+tc.refs, "MOCK_INSPECT="+tc.inspect, "MOCK_DAEMON="+tc.daemon, "MOCK_REMOVED="+removed)
			output, e := cmd.CombinedOutput()
			if (e != nil) != tc.fail {
				t.Fatalf("unexpected result %v: %s", e, output)
			}
			_, e = os.Stat(removed)
			if (e == nil) != tc.remove {
				t.Fatalf("unexpected image deletion: %v", e)
			}
			_, e = os.Stat(archive)
			if os.IsNotExist(e) != tc.remove {
				t.Fatalf("unexpected archive deletion: %v", e)
			}
			if _, e = os.Stat(other); e != nil {
				t.Fatalf("unrelated archive removed: %v", e)
			}
		})
	}
}

func TestVerifiedReleaseRetirementRejectsCorruptOrForeignFiles(t *testing.T) {
	home := t.TempDir()
	writableOnCleanup(t, home)
	v := "26.11.0.2611274"
	testRelease(t, home, v)
	if err := removeVerifiedRelease(home, v); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "shared", "releases", v)); !os.IsNotExist(err) {
		t.Fatal("verified old release not removed")
	}
	testRelease(t, home, v)
	dir := filepath.Join(home, "shared", "releases", v)
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "unowned"), []byte("user data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := removeVerifiedRelease(home, v); err == nil {
		t.Fatal("unverified release removed")
	}
	if _, err := os.Stat(filepath.Join(dir, "unowned")); err != nil {
		t.Fatal("foreign file removed")
	}
}

func TestRetireInnerReleaseRequiresCompleteManifestAndNoReferences(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("production script runs in Linux DinD")
	}
	for _, tool := range []string{"sha256sum", "find", "awk"} {
		if _, e := exec.LookPath(tool); e != nil {
			t.Skip(tool + " missing")
		}
	}
	const release = "26.11.0.2611274"
	for _, mode := range []string{"valid", "extra-file", "changed-file", "referenced"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			// Installed releases are read-only. When the retirement is refused they stay so,
			// and a non-root user could not remove the temporary directory afterwards.
			t.Cleanup(func() {
				filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
					if err == nil && info.IsDir() {
						os.Chmod(p, 0700)
					}
					return nil
				})
			})
			base := filepath.Join(root, "shared", "releases")
			testRelease(t, root, release)
			dir := filepath.Join(base, release)
			manifest, e := VerifyRelease(root, release)
			if e != nil {
				t.Fatal(e)
			}
			raw, e := os.ReadFile(filepath.Join(dir, "release.json"))
			if e != nil {
				t.Fatal(e)
			}
			if e = os.Chmod(dir, 0755); e != nil {
				t.Fatal(e)
			}
			if mode == "extra-file" {
				if e = os.WriteFile(filepath.Join(dir, "unowned"), []byte("user"), 0600); e != nil {
					t.Fatal(e)
				}
			}
			if mode == "changed-file" {
				p := filepath.Join(dir, "frontend/index.html")
				if e = os.Chmod(p, 0600); e != nil {
					t.Fatal(e)
				}
				if e = os.WriteFile(p, []byte("changed"), 0600); e != nil {
					t.Fatal(e)
				}
			}
			fake := filepath.Join(root, "docker")
			if e = os.WriteFile(fake, []byte(`#!/bin/sh
set -eu
case "$1" in
 info) echo daemon-a;;
 ps) if test "$MOCK_MODE" = referenced; then echo container-a; fi;;
 inspect) echo "$MOCK_DIR/frontend";;
 *) exit 99;;
esac
`), 0700); e != nil {
				t.Fatal(e)
			}
			script := strings.ReplaceAll(retireInnerReleaseScript, "/opt/nelvi/host/shared/releases", base)
			args := []string{"-ec", script, "nelvi-retention", "daemon-a", release, hashBytes(raw)}
			for path, digest := range manifest.Files {
				args = append(args, path, digest)
			}
			cmd := exec.Command("sh", args...)
			cmd.Env = append(os.Environ(), "PATH="+root+":"+os.Getenv("PATH"), "MOCK_MODE="+mode, "MOCK_DIR="+dir)
			out, e := cmd.CombinedOutput()
			if (e != nil) != (mode == "extra-file" || mode == "changed-file") {
				t.Fatalf("unexpected result %v: %s", e, out)
			}
			_, e = os.Stat(dir)
			if os.IsNotExist(e) != (mode == "valid") {
				t.Fatalf("unexpected directory removal: %v", e)
			}
		})
	}
}

func TestOpenRetentionPinsProtectVerifiedJournalAndRejectCorrupt(t *testing.T) {
	store, j := createJournalFixture(t)
	if err := store.Create(j); err != nil {
		t.Fatal(err)
	}
	pins, err := openRetentionPins(store.Registry)
	if err != nil || !pins.instances[j.InstanceID] || !pins.releases[j.SourceRelease] || !pins.releases[j.TargetRelease] {
		t.Fatalf("open journal lost: %+v %v", pins, err)
	}
	// An invalid Docker context proves that the shared cleanup defers before
	// touching the engine or any staged release, not merely before image rm.
	x := LiveUpdate{Registry: store.Registry}
	if err := x.retainShared(context.Background(), engine.Client{Context: "retention-test-context-not-present"}); err != nil {
		t.Fatalf("shared cleanup did not defer: %v", err)
	}
	lock, err := store.lockDir()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(lock, "journal.json"), []byte(`{"schema":"nelvi.host-update/v2","instanceId":"sample"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = openRetentionPins(store.Registry); err == nil {
		t.Fatal("invalid open journal permitted retention")
	}
}

func TestRetentionPinsNativeAndCohortIdentities(t *testing.T) {
	digest := func(c string) string { return "sha256:" + strings.Repeat(c, 64) }
	candidates := func(release, id string) NativeV2Candidates {
		return NativeV2Candidates{Release: release, Images: []NativeV2Candidate{{ImageID: digest(id)}}}
	}
	j := DurableJournal{InstanceID: "a", SourceRelease: "26.11.0.2611278", TargetRelease: "26.11.0.2611281", ControllerImageID: digest("a"), ReleaseImageProofs: []releaseImageProof{{Release: "26.11.0.2611278", ID: digest("b")}}, NativeV2Mounts: &NativeV2MountPlan{Staged: &NativeV2Topology{Candidates: candidates("26.11.0.2611274", "c")}}, NativeV2Target: &NativeV2Topology{Candidates: candidates("26.11.0.2611281", "d")}}
	p := newRetentionPins()
	p.pinJournal(j)
	p.pinJournal(DurableJournal{InstanceID: "b", SourceRelease: "26.11.0.2611275", TargetRelease: j.TargetRelease, TerminalImageID: digest("e")})
	for _, release := range []string{j.SourceRelease, j.TargetRelease, "26.11.0.2611274", "26.11.0.2611275"} {
		if !p.releases[release] {
			t.Fatal("lost release pin", release)
		}
	}
	for _, c := range []string{"a", "b", "c", "d", "e"} {
		if !p.images[digest(c)] {
			t.Fatal("lost image pin", c)
		}
	}
	if !p.instances["a"] || !p.instances["b"] {
		t.Fatal("lost instance pins")
	}
	// An old journal's exact ID is also protected when another retained release
	// references that ID. Do not rely on iteration order across instances.
	h := DurableJournal{TargetRelease: "26.11.0.2611275", NativeRuntimeImageID: digest("f")}
	protectReleaseImageIDs([]DurableJournal{h}, p)
	if !p.images[digest("f")] {
		t.Fatal("shared image identity not pinned")
	}
}

func TestOrphanReleaseStageCleanup(t *testing.T) {
	home := t.TempDir()
	base := filepath.Join(home, "shared", "releases")
	mk := func(c string) string {
		t.Helper()
		dir := filepath.Join(base, ".stage-26.11.0.2611291-"+strings.Repeat(c, 24))
		if err := os.MkdirAll(filepath.Join(dir, "frontend"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "frontend", "index.html"), []byte("partial"), 0600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	clean, bound, linked, foreign, hard := mk("a"), mk("b"), mk("c"), mk("d"), mk("e")
	outside := filepath.Join(home, "profile")
	if err := os.WriteFile(outside, []byte("keep user data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(linked, "frontend", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(foreign, "unowned"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, filepath.Join(hard, "frontend", "link")); err != nil {
		t.Fatal(err)
	}
	// A published release that was never deployed is not an orphan stage.
	prepared := filepath.Join(base, "26.11.0.2611291")
	if err := os.Mkdir(prepared, 0700); err != nil {
		t.Fatal(err)
	}
	if err := retireHostReleaseStages(context.Background(), home, []string{"/host_mnt" + bound + "/frontend"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(clean); !os.IsNotExist(err) {
		t.Fatalf("unreferenced stage not collected: %v", err)
	}
	for _, dir := range []string{bound, linked, foreign, hard, prepared, outside} {
		if _, err := os.Lstat(dir); err != nil {
			t.Fatalf("protected path removed %s: %v", dir, err)
		}
	}
}

func TestRetireInnerStagesProtectsReferencesAndUnknownFiles(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		t.Skip("production script runs as root in Linux DinD")
	}
	for _, tool := range []string{"stat", "find", "grep", "awk"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " missing")
		}
	}
	root := t.TempDir()
	base := filepath.Join(root, "host", "shared", "releases")
	mk := func(c string) string {
		t.Helper()
		dir := filepath.Join(base, ".stage-26.11.0.2611291-"+strings.Repeat(c, 24))
		if err := os.MkdirAll(filepath.Join(dir, "frontend"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "frontend", "index.html"), []byte("partial"), 0600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	clean, bound, foreign, linked := mk("a"), mk("b"), mk("c"), mk("d")
	if err := os.WriteFile(filepath.Join(foreign, "unowned"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(linked, "frontend", "link")); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(root, "docker")
	if err := os.WriteFile(fake, []byte(`#!/bin/sh
set -eu
case "$1" in
 info) echo daemon-a;;
 ps) echo container-a;;
 inspect) echo "$MOCK_MOUNT";;
 *) exit 99;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	script := strings.ReplaceAll(retireInnerStagesScript, "/opt/nelvi", root)
	cmd := exec.Command("sh", "-ec", script, "nelvi-retention-stages", "daemon-a")
	cmd.Env = append(os.Environ(), "PATH="+root+":"+os.Getenv("PATH"), "MOCK_MOUNT="+bound+"/frontend")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("stage retirement: %v %s", err, out)
	}
	if _, err := os.Lstat(clean); !os.IsNotExist(err) {
		t.Fatal("orphan stage not removed", err)
	}
	for _, dir := range []string{bound, foreign, linked} {
		if _, err := os.Lstat(dir); err != nil {
			t.Fatal("protected stage removed", dir, err)
		}
	}
}
