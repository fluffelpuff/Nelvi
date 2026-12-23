package update

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServiceReleaseInventory(t *testing.T) {
	home, source, core, frontend, dist := deploymentFixture(t)
	meta, err := StageReleaseBundle(context.Background(), home, deploymentTestVersion, core, frontend, dist, source, filepath.Join(source, "dist-compose"))
	if err != nil {
		t.Fatal(err)
	}
	if meta.Schema != serviceReleaseSchema || len(meta.Services) != 5 {
		t.Fatal(meta.Services, meta.Schema)
	}
	if meta.Services["nelvi-file-service"].Executable != meta.Services["nelvi-core"].Executable {
		t.Fatal("duplicated Core executable")
	}
	if err := os.RemoveAll(source); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(home, "shared", "releases", deploymentTestVersion)
	if _, err := VerifyRelease(home, deploymentTestVersion); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"bin/nelvi-compose", "bin/nelvi-metrics-agent", "bin/nelvi-docker-read-proxy", "compose-frontend/index.html", "compose-frontend/app.js"} {
		if !releaseFileDigest.MatchString(meta.Files[rel]) {
			t.Fatal("untracked artifact", rel)
		}
	}
	// An executable with valid bytes but no execute permission must not verify.
	p := filepath.Join(base, "bin", "nelvi-compose")
	if err := os.Chmod(p, 0444); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyRelease(home, deploymentTestVersion); err == nil || !strings.Contains(err.Error(), "BINARY_MODE_INVALID") {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0555); err != nil {
		t.Fatal(err)
	}
	// A hash-valid manifest cannot redirect a role to another artifact.
	meta.Services["nelvi-compose"] = ServiceArtifact{Executable: "bin/nelvi-core", PublicDir: "compose-frontend"}
	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	p = filepath.Join(base, "release.json")
	if err = os.Chmod(p, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(p, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(p, 0400); err != nil {
		t.Fatal(err)
	}
	if _, err = VerifyRelease(home, deploymentTestVersion); err == nil || !strings.Contains(err.Error(), "SERVICE_PATH_INVALID") {
		t.Fatal(err)
	}
}

func TestServiceReleaseRejectsIncompleteBundle(t *testing.T) {
	for _, scenario := range []string{"missing-binary", "wrong-architecture", "symlink-binary", "missing-index", "missing-js", "symlink-asset"} {
		t.Run(scenario, func(t *testing.T) {
			home, source, core, frontend, dist := deploymentFixture(t)
			bin := filepath.Join(source, "nelvi-compose")
			public := filepath.Join(source, "dist-compose")
			switch scenario {
			case "missing-binary":
				if err := os.Remove(bin); err != nil {
					t.Fatal(err)
				}
			case "wrong-architecture":
				raw, err := os.ReadFile(filepath.Join(source, "bin", "nelvi-native-egress-linux-arm64"))
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(bin, raw, 0700); err != nil {
					t.Fatal(err)
				}
			case "symlink-binary":
				if err := os.Remove(bin); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(core, bin); err != nil {
					t.Fatal(err)
				}
			case "missing-index":
				if err := os.Remove(filepath.Join(public, "index.html")); err != nil {
					t.Fatal(err)
				}
			case "missing-js":
				if err := os.Remove(filepath.Join(public, "app.js")); err != nil {
					t.Fatal(err)
				}
			case "symlink-asset":
				if err := os.Symlink(core, filepath.Join(public, "foreign.js")); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := StageReleaseBundle(context.Background(), home, deploymentTestVersion, core, frontend, dist, source, public); err == nil {
				t.Fatal("incomplete release published")
			}
			if _, err := os.Stat(filepath.Join(home, "shared", "releases", deploymentTestVersion)); !os.IsNotExist(err) {
				t.Fatal("release published", err)
			}
		})
	}
}

func TestControllerReleaseArtifactRequiredAndVerified(t *testing.T) {
	for _, missing := range []bool{false, true} {
		name := "complete"
		if missing {
			name = "missing-controller-binary"
		}
		t.Run(name, func(t *testing.T) {
			home, source, core, frontend, dist := deploymentFixture(t)
			write := func(rel string, data []byte) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(source, rel), data, 0700); err != nil {
					t.Fatal(err)
				}
			}
			write("compose.host-runtime.yml", []byte("services:\n  nelvi-service-controller:\n    image: "+ControllerRuntimeTag+"\n"))
			write("docker/host-runtime/Dockerfile.controller", []byte("fixture\n"))
			write("docker/host-runtime/nelvi-controller-start.sh", []byte("fixture\n"))
			if !missing {
				raw, err := os.ReadFile(core)
				if err != nil {
					t.Fatal(err)
				}
				write("nelvi-service-controller", raw)
			}
			meta, err := StageReleaseBundle(context.Background(), home, deploymentTestVersion, core, frontend, dist, source, filepath.Join(source, "dist-compose"))
			if missing {
				if err == nil {
					t.Fatal("published release without required controller artifact")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(meta.Services) != 6 || meta.Services["nelvi-service-controller"].Executable != "bin/nelvi-service-controller" || !releaseFileDigest.MatchString(meta.Files["bin/nelvi-service-controller"]) {
				t.Fatal(meta.Services)
			}
			if _, err = VerifyRelease(home, deploymentTestVersion); err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(home, "shared", "releases", deploymentTestVersion, "bin", "nelvi-service-controller")
			if err = os.Chmod(p, 0444); err != nil {
				t.Fatal(err)
			}
			if _, err = VerifyRelease(home, deploymentTestVersion); err == nil {
				t.Fatal("non-executable controller accepted")
			}
		})
	}
}

func TestManagedGatewayReleaseInventory(t *testing.T) {
	for _, withBinary := range []bool{false, true} {
		home, source, core, frontend, dist := deploymentFixture(t)
		for _, name := range []string{"Dockerfile.runtime", "nelvi-native-gateway-start.sh"} {
			testWrite(t, filepath.Join(source, "docker/native-gateway", name), []byte("fixture\n"))
		}
		if withBinary {
			b, err := os.ReadFile(core)
			if err != nil {
				t.Fatal(err)
			}
			testWrite(t, filepath.Join(source, "nelvi-native-gateway"), b)
		}
		meta, err := StageReleaseBundle(context.Background(), home, deploymentTestVersion, core, frontend, dist, source, filepath.Join(source, "dist-compose"))
		if !withBinary {
			if err == nil {
				t.Fatal("gateway without binary accepted")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if meta.Services["nelvi-native-gateway"].Executable != "bin/nelvi-native-gateway" || !releaseFileDigest.MatchString(meta.Files["bin/nelvi-native-gateway"]) {
			t.Fatal("gateway not inventoried")
		}
		if _, err = VerifyRelease(home, deploymentTestVersion); err != nil {
			t.Fatal(err)
		}
	}
}

func TestManagedNativeRuntimeReleaseInventory(t *testing.T) {
	for _, missing := range append([]string{""}, nativeRuntimeArtifactNames...) {
		t.Run("missing="+missing, func(t *testing.T) {
			home, source, core, frontend, dist := deploymentFixture(t)
			testWrite(t, filepath.Join(source, "host/internal/services/native-runtime/Dockerfile"), []byte("FROM runtime-common AS release-runtime\n"))
			b, err := os.ReadFile(core)
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range nativeRuntimeArtifactNames {
				if name != missing {
					testWrite(t, filepath.Join(source, name), b)
				}
			}
			meta, err := StageReleaseBundle(context.Background(), home, deploymentTestVersion, core, frontend, dist, source, filepath.Join(source, "dist-compose"))
			if missing != "" {
				if err == nil {
					t.Fatal("published incomplete runtime")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			digest, err := nativeRuntimeArtifactDigest(meta)
			if err != nil || !releaseFileDigest.MatchString(digest) {
				t.Fatal(digest, err)
			}
			if _, err = VerifyRelease(home, deploymentTestVersion); err != nil {
				t.Fatal(err)
			}
			delete(meta.Services, nativeRuntimeArtifactNames[0])
			if _, err = nativeRuntimeArtifactDigest(meta); err == nil {
				t.Fatal("missing runtime role accepted")
			}
		})
	}
}
