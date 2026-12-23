package update

import (
	"context"
	"encoding/json"
	"fmt"
	"nelvi.host/internal/engine"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const nativeBuildTestVersion = "26.11.0.26112613"

func nativeRuntimeInspectFixture() string {
	return fmt.Sprintf(`[{"Id":"sha256:%s","Os":"linux","Architecture":"amd64","Config":{"Labels":{"org.nelvi.component":"native-runtime-base","org.nelvi.native.runtime-contract":"nelvi.native-runtime/v1","org.nelvi.version":%q},"User":"65532:65532","Entrypoint":["/usr/local/bin/nelvi-native-start"],"Cmd":null}}]`, strings.Repeat("a", 64), nativeBuildTestVersion)
}

func TestNativeRuntimeImageContract(t *testing.T) {
	raw := nativeRuntimeInspectFixture()
	if _, err := parseNativeRuntimeImage(raw, nativeBuildTestVersion, "amd64"); err != nil {
		t.Fatal(err)
	}
	if _, err := parseNativeRuntimeImage(raw, nativeBuildTestVersion, "arm64"); err == nil {
		t.Fatal("wrong architecture accepted")
	}
	for _, change := range [][2]string{{"nelvi.native-runtime/v1", "nelvi.native-runtime/v99"}, {"native-runtime-base", "other"}, {nativeBuildTestVersion, "26.11.0.26112612"}, {"65532:65532", "root"}, {"nelvi-native-start", "other"}, {`"Cmd":null`, `"Cmd":["bash"]`}, {`"Os":"linux"`, `"Os":"windows"`}, {strings.Repeat("a", 64), "not-a-digest"}} {
		if _, err := parseNativeRuntimeImage(strings.Replace(raw, change[0], change[1], 1), nativeBuildTestVersion, "amd64"); err == nil {
			t.Fatalf("invalid image accepted: %s", change[0])
		}
	}
}

func nativeBuildSource(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := []string{"docker/native-runtime/Dockerfile", "docker/native-runtime/start.sh", "docker/native-runtime/sway.conf", "docker/native-runtime/wayvnc.conf", "src/backend/go.mod", "src/backend/cmd/nelvi-native-display/main.go", "src/backend/cmd/nelvi-native-rfb/main.go", "src/backend/cmd/nelvi-native-egress/main.go"}
	for _, p := range files {
		path := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("fixture\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "VERSION"), []byte(nativeBuildTestVersion+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestPrepareNativeRuntimeImageSelectedEngine(t *testing.T) {
	root := nativeBuildSource(t)
	if !validSourceForNative(root, nativeBuildTestVersion) {
		t.Fatal("complete source rejected")
	}
	if validSourceForNative(root, "26.11.0.26112612") {
		t.Fatal("stale source accepted")
	}
	// The current contract no longer builds from an arbitrary source checkout
	// or on the outer daemon. Neither rejection may execute Docker.
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("NELVI_TEST_CALLS", log)
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$NELVI_TEST_CALLS\"\nexit 99\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ inner, failure string }{
		{"", "DIND_REQUIRES_INNER_ENGINE"},
		{"nelvi-dind-test", "MANAGED_IMAGE_SOURCE_NOT_VERIFIED"},
	} {
		_, err := PrepareNativeRuntimeImage(context.Background(), root, root, nativeBuildTestVersion, "amd64", engine.Client{Context: "chosen", InnerContainer: tc.inner})
		if err == nil || !strings.Contains(err.Error(), tc.failure) {
			t.Fatalf("unexpected result: %v", err)
		}
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatal("Docker called before source authorization")
	}
	if err := os.Remove(filepath.Join(root, "docker/native-runtime/start.sh")); err != nil {
		t.Fatal(err)
	}
	if validSourceForNative(root, nativeBuildTestVersion) {
		t.Fatal("missing listener entrypoint accepted")
	}
}

func TestNativeRuntimeImageProofInExistingJournal(t *testing.T) {
	store, j := createJournalFixture(t)
	j.ControllerImageID = "sha256:" + strings.Repeat("b", 64)
	j.ControllerSource = t.TempDir()
	j.NativeEgressMount = true
	j.NativeEgressGID = 65532
	j.NativeRuntimeImageID = "sha256:" + strings.Repeat("a", 64)
	if err := store.Create(j); err != nil {
		t.Fatal(err)
	}
	saved, err := store.Read()
	if err != nil || saved.NativeRuntimeImageID != j.NativeRuntimeImageID {
		t.Fatal(saved.NativeRuntimeImageID, err)
	}
	saved.NativeRuntimeImageID = "invalid"
	if err := saved.seal(); err != nil {
		t.Fatal(err)
	}
	if saved.validate() == nil {
		t.Fatal("invalid native proof accepted")
	}
	saved.NativeRuntimeImageID = j.NativeRuntimeImageID
	saved.NativeEgressMount = false
	saved.NativeEgressGID = 0
	if err := saved.seal(); err != nil {
		t.Fatal(err)
	}
	if saved.validate() == nil {
		t.Fatal("offline journal accepted managed native proof")
	}
}

func TestNativeBaseReuseFromCommittedHistory(t *testing.T) {
	store, j := createJournalFixture(t)
	j.TargetRelease = nativeBuildTestVersion
	j.ControllerImageID = "sha256:" + strings.Repeat("b", 64)
	j.ControllerSource = t.TempDir()
	j.NativeEgressMount = true
	j.NativeEgressGID = 65532
	j.NativeRuntimeImageID = "sha256:" + strings.Repeat("a", 64)
	if err := store.Create(j); err != nil {
		t.Fatal(err)
	}
	j, err := store.Read()
	if err != nil {
		t.Fatal(err)
	}
	j.Phase = Committed
	j.CoreActivationStarted = true
	if err = j.seal(); err != nil {
		t.Fatal(err)
	}
	base, err := store.Registry.Dir(j.InstanceID)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "maintenance", "history", j.OperationID)
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(j)
	path := filepath.Join(dir, "journal.json")
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	proofs, err := nativeBaseHistory(store.Registry, j.TargetRelease)
	if err != nil || proofs[j.EngineID] != j.NativeRuntimeImageID {
		t.Fatal(proofs, err)
	}
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("NELVI_TEST_IMAGE", nativeRuntimeInspectFixture())
	t.Setenv("NELVI_TEST_DAEMON", j.EngineID)
	fake := `#!/bin/sh
if [ "$1" = exec ] && [ "$2" = nelvi-dind-test ] && [ "$3" = sh ] && [ "$4" = -ec ]; then exit 0; fi
[ "$1" = exec ] && [ "$2" = nelvi-dind-test ] && [ "$3" = docker ] || exit 99
shift 3
case "$1" in
info) printf '%s\n' "$NELVI_TEST_DAEMON";;
image) printf '%s\n' "$NELVI_TEST_IMAGE";;
*) exit 99;;
esac
`
	if err = os.WriteFile(filepath.Join(bin, "docker"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	root := nativeBuildSource(t)
	got, err := PrepareNativeRuntimeImage(context.Background(), root, store.Registry.Home, j.TargetRelease, "amd64", engine.Client{InnerContainer: "nelvi-dind-test"})
	if err != nil || got != j.NativeRuntimeImageID {
		t.Fatal(got, err)
	}
	t.Setenv("NELVI_TEST_DAEMON", "other-daemon")
	if _, err = PrepareNativeRuntimeImage(context.Background(), root, store.Registry.Home, j.TargetRelease, "amd64", engine.Client{InnerContainer: "nelvi-dind-test"}); err == nil {
		t.Fatal("wrong daemon reused")
	}
	j.NativeRuntimeImageID = "sha256:" + strings.Repeat("c", 64)
	raw, _ = json.Marshal(j)
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = nativeBaseHistory(store.Registry, j.TargetRelease); err == nil {
		t.Fatal("changed proof accepted")
	}
}

func TestDinDImageOnlyJournalProof(t *testing.T) {
	store, j := createJournalFixture(t)
	j.ControllerImageID = "sha256:" + strings.Repeat("b", 64)
	j.ControllerSource = t.TempDir()
	j.NativeImageMount = true
	j.NativeRuntimeImageID = "sha256:" + strings.Repeat("a", 64)
	if err := store.Create(j); err != nil {
		t.Fatal(err)
	}
	saved, err := store.Read()
	if err != nil || !saved.NativeImageMount || saved.NativeEgressMount {
		t.Fatal(saved, err)
	}
	saved.NativeRuntimeImageID = ""
	if err = saved.seal(); err != nil {
		t.Fatal(err)
	}
	if saved.validate() == nil {
		t.Fatal("coordination plan without base image proof accepted")
	}
}

func TestRuntimeImagePreparationRejectsMissingInnerBeforeBuild(t *testing.T) {
	if _, err := PrepareNativeRuntimeImage(context.Background(), "", "", nativeBuildTestVersion, "amd64", engine.Client{Context: "outer"}); err == nil || err.Error() != "DIND_REQUIRES_INNER_ENGINE" {
		t.Fatal(err)
	}
}
