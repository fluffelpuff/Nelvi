package update

import (
	"context"
	"crypto/sha1"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const deploymentTestVersion = "26.11.0.26112811"

// Staged releases are immutable; restore write access so TempDir can remove them.
func writableOnCleanup(t *testing.T, root string) {
	t.Helper()
	t.Cleanup(func() {
		_ = filepath.Walk(root, func(p string, i os.FileInfo, err error) error {
			if err == nil && i.IsDir() {
				_ = os.Chmod(p, 0700)
			}
			return nil
		})
	})
}

func deploymentFixture(t *testing.T) (home, source, core, frontend, distribution string) {
	t.Helper()
	home, source = t.TempDir(), t.TempDir()
	writableOnCleanup(t, home)
	write := func(rel string, data []byte) {
		t.Helper()
		p := filepath.Join(source, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0700); err != nil {
			t.Fatal(err)
		}
	}
	elf := func(machine uint16) []byte {
		h := make([]byte, 64)
		copy(h, []byte{127, 'E', 'L', 'F'})
		h[4] = 2
		h[5] = 1
		binary.LittleEndian.PutUint16(h[18:20], machine)
		return h
	}
	for _, p := range append(append([]string(nil), deploymentFiles...), deploymentRequiredFiles...) {
		write(p, []byte("fixture\n"))
	}
	for _, p := range deploymentTrees {
		write(p+"/fixture.txt", []byte("fixture tree\n"))
	}
	for _, p := range []string{"src/backend/cmd/nelvi/main.go", "src/backend/cmd/nelvi-metrics-agent/main.go", "src/backend/cmd/nelvi-docker-read-proxy/main.go", "src/compose/src/index.html"} {
		write(p, []byte("fixture\n"))
	}
	for _, p := range []string{"VERSION", "src/VERSION"} {
		write(p, []byte(deploymentTestVersion+"\n"))
	}
	amd, arm := elf(62), elf(183)
	write("bin/nelvi-native-egress-linux-amd64", amd)
	write("bin/nelvi-native-egress-linux-arm64", arm)
	write("bin/nelvi-native-egress.sha256", []byte(hashBytes(amd)+"  nelvi-native-egress-linux-amd64\n"+hashBytes(arm)+"  nelvi-native-egress-linux-arm64\n"))
	write("core", amd)
	for _, name := range []string{"nelvi-compose", "nelvi-metrics-agent", "nelvi-docker-read-proxy"} {
		write(name, amd)
	}
	write("dist-compose/index.html", []byte("<main></main>"))
	write("dist-compose/app.js", []byte("ok"))
	write("frontend/index.html", []byte("<main></main>"))
	write("frontend/app.js", []byte("ok"))
	write("docker/host-runtime/Dockerfile.services", []byte("fixture\n"))
	write("docker/host-runtime/nelvi-service-start.sh", []byte("fixture\n"))
	write("frontend/ngsw-worker.js", []byte("worker"))
	write("frontend/ngsw.json", []byte(fmt.Sprintf(`{"index":"/index.html","appData":{"nelvi":{"version":%q}},"hashTable":{"/index.html":"%x","/app.js":"%x"}}`, deploymentTestVersion, sha1.Sum([]byte("<main></main>")), sha1.Sum([]byte("ok")))))
	write("frontend/nelvi-frontend-version.json", []byte(`{"version":"`+deploymentTestVersion+`"}`))
	write("distribution/distribution.json", []byte(`{}`))
	return home, source, filepath.Join(source, "core"), filepath.Join(source, "frontend"), filepath.Join(source, "distribution")
}

func TestPermanentDeploymentSurvivesRemovedSource(t *testing.T) {
	home, source, core, frontend, dist := deploymentFixture(t)
	if _, err := StageReleaseBundle(context.Background(), home, deploymentTestVersion, core, frontend, dist, source, filepath.Join(source, "dist-compose")); err != nil {
		t.Fatal(err)
	}
	expected, err := plannedNativeEgressHostDigest(source, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(source); err != nil {
		t.Fatal(err)
	}
	root, meta, digest, err := DeploymentRelease(home, deploymentTestVersion)
	if err != nil {
		t.Fatal(err)
	}
	if !meta.Deployment || meta.Architecture != "amd64" || root != filepath.Join(home, "shared", "releases", deploymentTestVersion, "deployment") {
		t.Fatal(root, meta)
	}
	j := DurableJournal{TargetRelease: deploymentTestVersion, ControllerSource: root, ReleaseManifestSHA256: digest, NativeEgressMount: true, NativeEgressHostDigest: expected}
	if err = verifyJournalDeployment(home, j); err != nil {
		t.Fatal(err)
	}
	if err = verifyNativeEgressHostDigest(j); err != nil {
		t.Fatal(err)
	}
	checksums, err := releaseChecksums(home, deploymentTestVersion, meta)
	if err != nil || !strings.Contains(checksums, "deployment/docker/dind/Dockerfile\n") || !strings.Contains(checksums, "release.json\n") {
		t.Fatal(err)
	}
	// A modified file and rewritten manifest must not repin the journal.
	path := filepath.Join(root, "docker/dind/Dockerfile")
	if err = os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	body := []byte("changed")
	if err = os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(path, 0444); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = DeploymentRelease(home, deploymentTestVersion); err == nil {
		t.Fatal("changed input verified")
	}
	meta.Files["deployment/docker/dind/Dockerfile"] = hashBytes(body)
	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(filepath.Dir(root), "release.json")
	if err = os.Chmod(manifest, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(manifest, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(manifest, 0400); err != nil {
		t.Fatal(err)
	}
	if err = verifyJournalDeployment(home, j); err == nil {
		t.Fatal("rewritten manifest repinned")
	}
}

func TestDeploymentStageRejectsIncompleteAndUnsafeInputs(t *testing.T) {
	for _, name := range []string{"missing", "symlink", "bad-checksum"} {
		t.Run(name, func(t *testing.T) {
			home, source, core, frontend, dist := deploymentFixture(t)
			p := filepath.Join(source, "docker/dind/Dockerfile")
			switch name {
			case "missing":
				if err := os.Remove(p); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				if err := os.Remove(p); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("/dev/null", p); err != nil {
					t.Fatal(err)
				}
			case "bad-checksum":
				if err := os.WriteFile(filepath.Join(source, "bin/nelvi-native-egress.sha256"), []byte("invalid"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := StageReleaseBundle(context.Background(), home, deploymentTestVersion, core, frontend, dist, source, filepath.Join(source, "dist-compose")); err == nil {
				t.Fatal("unsafe release published")
			}
			if _, err := os.Stat(filepath.Join(home, "shared", "releases", deploymentTestVersion)); !os.IsNotExist(err) {
				t.Fatal("incomplete release published", err)
			}
		})
	}
}

func TestDeploymentInputsExistInReleaseSource(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range append(append(append([]string(nil), deploymentFiles...), deploymentRequiredFiles...), deploymentTrees...) {
		if strings.HasPrefix(p, "bin/") {
			continue
		} // built by the existing host wrapper
		if _, err = os.Stat(filepath.Join(root, p)); err != nil {
			t.Error(p, err)
		}
	}
}

func TestPrepareDeploymentReleaseSharedPath(t *testing.T) {
	home, source, core, frontend, dist := deploymentFixture(t)
	ctx := context.Background()
	write := func(p string, b []byte) {
		t.Helper()
		if err := os.WriteFile(p, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	contract := sourceReleaseContract{Schema: "nelvi.source-release/v2", Version: deploymentTestVersion, ProductSeries: "26.11", ReleaseType: "DEV", Implementation: "v1"}
	testJSON(t, filepath.Join(source, "src", "release-contract.json"), contract)
	testWrite(t, filepath.Join(source, "src", "release-implementations.json"), []byte(`{"schema":"nelvi.release-implementations/v1","series":{"26.11":"v1"},"profiles":{"v1":{"apps":{"nelvi.test":"test"}}}}`))
	contract.BuildMode = "MAIN"
	testJSON(t, filepath.Join(frontend, "nelvi-frontend-version.json"), contract)
	write(filepath.Join(frontend, "main-abcdefgh.js"), []byte("main"))
	testJSON(t, filepath.Join(dist, "distribution.json"), map[string]string{"schema": "nelvi.distribution/v1", "id": "nelvi", "version": deploymentTestVersion})
	// Real Go metadata is required for a current release contract.
	mainFile := filepath.Join(t.TempDir(), "main.go")
	write(mainFile, []byte("package main\nfunc main() {}\n"))
	cmd := exec.Command("go", "build", "-tags", "nelvi_release,nelvi_impl_v1", "-o", core, mainFile)
	cmd.Env = append(os.Environ(), "GO111MODULE=off", "GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0")
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture build: %v: %s", err, raw)
	}
	builds := 0
	build := func(ctx context.Context) error {
		builds++
		_, err := StageReleaseBundle(ctx, home, deploymentTestVersion, core, frontend, dist, source, filepath.Join(source, "dist-compose"))
		return err
	}
	for i := 0; i < 2; i++ {
		root, meta, digest, err := PrepareDeploymentRelease(ctx, home, deploymentTestVersion, source, "MAIN", "amd64", "nelvi", build)
		if err != nil || root != filepath.Join(home, "shared", "releases", deploymentTestVersion, "deployment") || meta.Version != deploymentTestVersion || !releaseFileDigest.MatchString(digest) {
			t.Fatalf("prepare: %s %s %v", root, digest, err)
		}
	}
	for _, v := range []struct{ mode, arch, distribution, want string }{
		{"MAIN", "arm64", "nelvi", "RELEASE_ARCHITECTURE_MISMATCH"},
		{"MAIN", "amd64", "nelvi-minimal", "RELEASE_DISTRIBUTION_MISMATCH"},
		{"DEV", "amd64", "nelvi", "RELEASE_ARTIFACT_ID_MISMATCH"},
	} {
		if _, _, _, err := PrepareDeploymentRelease(ctx, home, deploymentTestVersion, source, v.mode, v.arch, v.distribution, build); err == nil || !strings.Contains(err.Error(), v.want) {
			t.Fatalf("expected %s: %v", v.want, err)
		}
	}
	// A damaged immutable cache must not trigger the builder.
	path := filepath.Join(home, "shared", "releases", deploymentTestVersion, "frontend", "index.html")
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := PrepareDeploymentRelease(ctx, home, deploymentTestVersion, source, "MAIN", "amd64", "nelvi", build); err == nil {
		t.Fatal("damaged release accepted")
	}
	if builds != 1 {
		t.Fatalf("release rebuilt %d times", builds)
	}
}
