//go:build linux

package servicecontroller

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nelvi/internal/nar"
)

func testNativeRuntimeArchive(t *testing.T, tags []string) ([]byte, string, string) {
	t.Helper()
	cfg := []byte(`{"architecture":"amd64","os":"linux"}`)
	sum := sha256.Sum256(cfg)
	id := hex.EncodeToString(sum[:])
	configPath := "blobs/sha256/" + id
	manifest, _ := json.Marshal([]any{map[string]any{"Config": configPath, "RepoTags": tags, "Layers": []string{}}})
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, entry := range []struct {
		path string
		data []byte
	}{{configPath, cfg}, {"manifest.json", manifest}} {
		if err := w.WriteHeader(&tar.Header{Name: entry.path, Mode: 0600, Size: int64(len(entry.data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(entry.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	archive := buf.Bytes()
	proof := sha256.Sum256(archive)
	return archive, "sha256:" + id, hex.EncodeToString(proof[:])
}

func TestNativeRuntimeArchiveVerification(t *testing.T) {
	ref := "nelvi-native-runtime:26.11.0.26112633"
	archive, id, proof := testNativeRuntimeArchive(t, []string{ref})
	verify := func(raw []byte, expected, tag, hash string) error {
		return verifyNativeRecoveryArchive(context.Background(), bytes.NewReader(raw), expected, tag, hash)
	}
	if err := verify(archive, id, ref, proof); err != nil {
		t.Fatal(err)
	}
	if err := verify(archive, coordinationID("e"), ref, proof); !errors.Is(err, errNativeRuntimeBaseIdentity) {
		t.Fatal("wrong image ID accepted", err)
	}
	if err := verify(archive, id, ref, strings.Repeat("a", 64)); !errors.Is(err, errNativeRuntimeBaseIdentity) {
		t.Fatal("wrong archive proof accepted", err)
	}
	foreign, foreignID, foreignProof := testNativeRuntimeArchive(t, []string{ref, "foreign:latest"})
	if err := verify(foreign, foreignID, ref, foreignProof); !errors.Is(err, errNativeRuntimeBaseIdentity) {
		t.Fatal("foreign alias accepted", err)
	}
}

type recoveryBuildRunner struct {
	*nativeBuildTestRunner
	loads     int
	path, ref string
}

func (r *recoveryBuildRunner) Run(ctx context.Context, dir string, args ...string) ([]byte, error) {
	if len(args) == 4 && args[0] == "image" && args[1] == "load" && args[2] == "--input" {
		if args[3] != r.path {
			return nil, errors.New("unexpected archive path")
		}
		r.loads++
		r.addImage(r.base, true, []string{r.ref}, nil)
		return nil, nil
	}
	return r.nativeBuildTestRunner.Run(ctx, dir, args...)
}

func TestNativeRuntimeMissingImageRecovery(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("root-owned host archive integration fixture requires root")
	}
	ref := "nelvi-native-runtime:26.11.0.26112633"
	archive, id, proof := testNativeRuntimeArchive(t, []string{ref})
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, strings.TrimPrefix(id, "sha256:"))
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(path, "image.tar")
	if err := os.WriteFile(archivePath, archive, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "image.sha256"), []byte(proof+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	e := &coordinationEngine{images: map[string]*coordinationImage{}, containers: map[string]coordinationContainer{}, daemon: "engine"}
	r := &recoveryBuildRunner{nativeBuildTestRunner: &nativeBuildTestRunner{coordinationEngine: e, recipe: nar.NativeBuildRecipe{BaseContract: nar.NativeRuntimeContractV1}, base: id, id: coordinationID("d"), arch: "amd64", baseRelease: "26.11.0.26112633"}, path: archivePath, ref: ref}
	c := NewDockerControllerWithRunner(Config{CoreInstanceID: "instance", ExpectedDaemonID: "engine", RequireExpectedDaemon: true, NativeImageProvider: true, NativeImageReferenceLock: e.acquire, NativeRuntimeRelease: r.baseRelease, NativeRuntimeImageID: id, TempDir: t.TempDir()}, r)
	ctx := context.Background()
	if c.NativeImageBuildReady(ctx) {
		t.Fatal("missing image advertised")
	}
	// A modified archive cannot be imported, even though its filename and owner remain valid.
	if err := os.WriteFile(archivePath, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ensureNativeRuntimeBaseAt(ctx, r.arch, dir); !errors.Is(err, errNativeRuntimeBaseIdentity) || r.loads != 0 {
		t.Fatal("untrusted archive loaded", err, r.loads)
	}
	if err := os.WriteFile(archivePath, archive, 0600); err != nil {
		t.Fatal(err)
	}
	im, err := c.ensureNativeRuntimeBaseAt(ctx, r.arch, dir)
	if err != nil || im.ID != id || r.loads != 1 || !c.NativeImageBuildReady(ctx) {
		t.Fatal("verified archive not recovered", im.ID, err, r.loads)
	}
	if _, err = c.ensureNativeRuntimeBaseAt(ctx, r.arch, dir); err != nil || r.loads != 1 {
		t.Fatal("repeated import of ready image", err, r.loads)
	}
}
