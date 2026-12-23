package servicecontroller

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nelvi/internal/nar"
)

type nativeBuildTestRunner struct {
	*coordinationEngine
	recipe                   nar.NativeBuildRecipe
	ref, base, id, arch      string
	baseRelease              string
	previousID, previousBase string
	builds                   int
	wrongResult              bool
}

func (r *nativeBuildTestRunner) Run(ctx context.Context, dir string, args ...string) ([]byte, error) {
	if args[0] == "info" && args[len(args)-1] == "{{.OSType}}/{{.Architecture}}" {
		return []byte("linux/" + r.arch), nil
	}
	if args[0] == "image" && args[1] == "inspect" && len(args) == 3 {
		im := r.find(args[2])
		if im == nil {
			return nil, errors.New("no image")
		}
		if im.id == r.base || im.id == r.id || im.id == r.previousID {
			release := "26.11.0.26112630"
			if r.baseRelease != "" {
				release = r.baseRelease
			}
			labels := map[string]string{componentLabel: nativeBaseComponent, "org.nelvi.version": release}
			if r.recipe.BaseContract != "" {
				labels[nar.NativeRuntimeContractLabel] = r.recipe.BaseContract
			}
			layers := []string{coordinationID("a")}
			if im.id == r.id || im.id == r.previousID {
				labels[nativeBuildLabel] = r.ref
				labels[nativeBuildBaseLabel] = r.base
				if im.id == r.previousID {
					labels[nativeBuildBaseLabel] = r.previousBase
				}
				layers = append(layers, coordinationID("b"))
				if r.wrongResult {
					layers[0] = coordinationID("e")
				}
			}
			return json.Marshal([]any{map[string]any{"Id": im.id, "RepoTags": coordinationKeys(im.tags), "RepoDigests": coordinationKeys(im.digests), "Os": "linux", "Architecture": r.arch, "Config": map[string]any{"Labels": labels, "User": "65532:65532", "Entrypoint": []string{"/usr/local/bin/nelvi-native-start"}}, "RootFS": map[string]any{"Type": "layers", "Layers": layers}}})
		}
	}
	if args[0] == "image" && args[1] == "build" {
		r.builds++
		if !strings.Contains(strings.Join(args, " "), "--platform linux/"+r.arch) || strings.Contains(strings.Join(args, " "), "--network=host") {
			return nil, errors.New("wrong build args")
		}
		raw, err := os.ReadFile(filepath.Join(dir, "Dockerfile"))
		if err != nil {
			return nil, err
		}
		release := "26.11.0.26112630"
		if r.baseRelease != "" {
			release = r.baseRelease
		}
		if !strings.Contains(string(raw), "FROM nelvi-native-runtime:"+release) || strings.Contains(string(raw), string(r.recipe.Launcher)) || !strings.Contains(string(raw), "firefox-esr") {
			return nil, errors.New("invalid generated Dockerfile")
		}
		launcher, e := os.ReadFile(filepath.Join(dir, "launcher.sh"))
		if e != nil || string(launcher) != string(r.recipe.Launcher) {
			return nil, errors.New("launcher bytes changed")
		}
		r.addImage(r.id, true, nil, nil)
		for i, a := range args {
			if a == "--iidfile" {
				return nil, os.WriteFile(args[i+1], []byte(r.id), 0600)
			}
		}
		return nil, errors.New("missing build output file")
	}
	return r.coordinationEngine.Run(ctx, dir, args...)
}
func TestNativeBuildSelectedEngineAndCache(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			recipe := nar.NativeBuildRecipe{BaseContract: nar.NativeRuntimeContractV1, Snapshot: "20261126T000000Z", Packages: []string{"firefox-esr"}, Launcher: []byte("#!/bin/bash\nexec firefox-esr\n")}
			_, ref, err := nar.NativeBuildResource(recipe)
			if err != nil {
				t.Fatal(err)
			}
			e := &coordinationEngine{images: map[string]*coordinationImage{}, containers: map[string]coordinationContainer{}, daemon: "engine"}
			runner := &nativeBuildTestRunner{coordinationEngine: e, recipe: recipe, ref: ref, base: coordinationID("c"), id: coordinationID("d"), arch: arch}
			e.addImage(runner.base, true, []string{"nelvi-native-runtime:" + "26.11.0.26112630"}, nil)
			c := NewDockerControllerWithRunner(Config{CoreInstanceID: "instance", ExpectedDaemonID: "engine", RequireExpectedDaemon: true, ManagedNativeEgress: true, NativeRuntimeRelease: "26.11.0.26112630", NativeRuntimeImageID: coordinationID("c"), NativeImageReferenceLock: e.acquire, TempDir: t.TempDir()}, runner)
			spec := nar.NativeAppSpec{Image: ref, CPUMilli: 1000, MemoryMiB: 1024, PIDs: 256, Network: "none", Persistence: "none"}
			if _, err = c.PrepareNativeImage(context.Background(), spec); err == nil {
				t.Fatal("unapproved recipe used as registry image")
			}
			id, err := c.BuildNativeImage(context.Background(), spec, recipe)
			if err != nil || id != runner.id || runner.builds != 1 {
				t.Fatal(id, err, runner.builds)
			}
			if e.find(nativeOwnedAlias(ref, id)) == nil || e.find(c.nativePinAlias(id)) == nil {
				t.Fatal("daemon-wide owned and pin aliases missing")
			}
			if id, err = c.BuildNativeImage(context.Background(), spec, recipe); err != nil || id != runner.id || runner.builds != 1 {
				t.Fatal("cache not reused", id, err, runner.builds)
			}
			c.cfg.NativeImageApproval = func(context.Context, string) (string, error) { return runner.id, nil }
			spec.ImageID = id
			if got, err := c.PrepareNativeImage(context.Background(), spec); err != nil || got != id {
				t.Fatal("local launch resolution failed", got, err)
			}
			c.cfg.ExpectedDaemonID = "other"
			if _, err = c.BuildNativeImage(context.Background(), spec, recipe); err == nil {
				t.Fatal("wrong daemon accepted")
			}
			c.cfg.ExpectedDaemonID = "engine"
			wrong := recipe
			wrong.Packages = []string{"bash"}
			if _, err = c.BuildNativeImage(context.Background(), spec, wrong); err == nil {
				t.Fatal("changed recipe accepted")
			}
		})
	}
}
func TestNativeBuildRejectsWrongBaseLayers(t *testing.T) {
	recipe := nar.NativeBuildRecipe{BaseContract: nar.NativeRuntimeContractV1, Snapshot: "20261126T000000Z", Packages: []string{"firefox-esr"}, Launcher: []byte("#!/bin/bash\nexec firefox-esr\n")}
	_, ref, _ := nar.NativeBuildResource(recipe)
	e := &coordinationEngine{images: map[string]*coordinationImage{}, containers: map[string]coordinationContainer{}, daemon: "engine"}
	r := &nativeBuildTestRunner{coordinationEngine: e, recipe: recipe, ref: ref, base: coordinationID("c"), id: coordinationID("d"), arch: "amd64", wrongResult: true}
	e.addImage(r.base, true, []string{"nelvi-native-runtime:" + "26.11.0.26112630"}, nil)
	c := NewDockerControllerWithRunner(Config{CoreInstanceID: "instance", ExpectedDaemonID: "engine", RequireExpectedDaemon: true, ManagedNativeEgress: true, NativeRuntimeRelease: "26.11.0.26112630", NativeRuntimeImageID: coordinationID("c"), NativeImageReferenceLock: e.acquire, TempDir: t.TempDir()}, r)
	spec := nar.NativeAppSpec{Image: ref, CPUMilli: 1, MemoryMiB: 1, PIDs: 1, Network: "none", Persistence: "none"}
	if _, err := c.BuildNativeImage(context.Background(), spec, recipe); err == nil || e.find(nativeOwnedAlias(ref, r.id)) != nil {
		t.Fatal("wrong derived image accepted", err)
	}
}

func TestNativeBuildWithoutManagedEgress(t *testing.T) {
	recipe := nar.NativeBuildRecipe{BaseContract: nar.NativeRuntimeContractV1, Snapshot: "20261126T000000Z", Packages: []string{"firefox-esr"}, Launcher: []byte("#!/bin/bash\nexec firefox-esr\n")}
	_, ref, err := nar.NativeBuildResource(recipe)
	if err != nil {
		t.Fatal(err)
	}
	e := &coordinationEngine{images: map[string]*coordinationImage{}, containers: map[string]coordinationContainer{}, daemon: "engine"}
	r := &nativeBuildTestRunner{coordinationEngine: e, recipe: recipe, ref: ref, base: coordinationID("c"), id: coordinationID("d"), arch: "amd64"}
	e.addImage(r.base, true, []string{"nelvi-native-runtime:" + "26.11.0.26112630"}, nil)
	c := NewDockerControllerWithRunner(Config{CoreInstanceID: "instance", ExpectedDaemonID: "engine", RequireExpectedDaemon: true, NativeImageProvider: true, NativeRuntimeRelease: "26.11.0.26112630", NativeRuntimeImageID: coordinationID("c"), NativeImageReferenceLock: e.acquire, TempDir: t.TempDir()}, r)
	spec := nar.NativeAppSpec{Image: ref, CPUMilli: 1000, MemoryMiB: 1024, PIDs: 256, Network: "public-internet", Persistence: "none"}
	if id, err := c.BuildNativeImage(context.Background(), spec, recipe); err != nil || id != r.id {
		t.Fatal(id, err)
	}
	if c.managedEgressReady(context.Background()) == nil {
		t.Fatal("image provider implicitly enabled app internet")
	}
	c.cfg.NativeImageReferenceLock = nil
	if _, err = c.BuildNativeImage(context.Background(), spec, recipe); err == nil {
		t.Fatal("uncoordinated image build accepted")
	}
}

func TestNativeBuildStableRuntimeContract(t *testing.T) {
	recipe := nar.NativeBuildRecipe{BaseContract: nar.NativeRuntimeContractV1, Snapshot: "20261126T000000Z", Packages: []string{"firefox-esr"}, Launcher: []byte("#!/bin/bash\nexec firefox-esr\n")}
	_, ref, err := nar.NativeBuildResource(recipe)
	if err != nil {
		t.Fatal(err)
	}
	e := &coordinationEngine{images: map[string]*coordinationImage{}, containers: map[string]coordinationContainer{}, daemon: "engine"}
	r := &nativeBuildTestRunner{coordinationEngine: e, recipe: recipe, ref: ref, base: coordinationID("c"), id: coordinationID("d"), arch: "arm64", baseRelease: "26.11.0.26112633"}
	e.addImage(r.base, true, []string{"nelvi-native-runtime:" + r.baseRelease}, nil)
	c := NewDockerControllerWithRunner(Config{CoreInstanceID: "instance", ExpectedDaemonID: "engine", RequireExpectedDaemon: true, NativeImageProvider: true, NativeImageReferenceLock: e.acquire, TempDir: t.TempDir(), NativeRuntimeRelease: r.baseRelease, NativeRuntimeImageID: coordinationID("e")}, r)
	spec := nar.NativeAppSpec{Image: ref, CPUMilli: 1000, MemoryMiB: 1024, PIDs: 256, Network: "none", Persistence: "none"}
	if _, err = c.BuildNativeImage(context.Background(), spec, recipe); err == nil || r.builds != 0 {
		t.Fatal("unverified base accepted", err)
	}
	c.cfg.NativeRuntimeImageID = r.base
	if id, err := c.BuildNativeImage(context.Background(), spec, recipe); err != nil || id != r.id || r.builds != 1 {
		t.Fatal(id, err, r.builds)
	}
	// A pinned existing session keeps its identity; new builds require the new base.
	oldID := r.id
	r.previousID, r.previousBase = r.id, r.base
	r.id, r.base = coordinationID("f"), coordinationID("e")
	r.baseRelease = "26.11.0.26112634"
	c.cfg.NativeRuntimeRelease, c.cfg.NativeRuntimeImageID = r.baseRelease, r.base
	e.addImage(r.base, true, []string{"nelvi-native-runtime:" + r.baseRelease}, nil)
	pinned := spec
	pinned.ImageID = oldID
	if id, err := c.BuildNativeImage(context.Background(), pinned, recipe); err != nil || id != oldID || r.builds != 1 {
		t.Fatal(id, err, r.builds)
	}
	if id, err := c.BuildNativeImage(context.Background(), spec, recipe); err != nil || id != r.id || r.builds != 2 {
		t.Fatal(id, err, r.builds)
	}
	if id, err := c.BuildNativeImage(context.Background(), spec, recipe); err != nil || id != r.id || r.builds != 2 {
		t.Fatal("current cache", id, err, r.builds)
	}
	if base, err := c.VerifyNativeBuildBase(context.Background(), r.id, ref); err != nil || base != r.base {
		t.Fatal(base, err)
	}
	if _, err := c.VerifyNativeBuildBase(context.Background(), oldID, ref); err == nil {
		t.Fatal("stale base verified")
	}
}

func TestNativeRuntimeBaseReadinessAndRetag(t *testing.T) {
	recipe := nar.NativeBuildRecipe{BaseContract: nar.NativeRuntimeContractV1}
	e := &coordinationEngine{images: map[string]*coordinationImage{}, containers: map[string]coordinationContainer{}, daemon: "engine"}
	r := &nativeBuildTestRunner{coordinationEngine: e, recipe: recipe, base: coordinationID("c"), id: coordinationID("d"), arch: "amd64", baseRelease: "26.11.0.26112633"}
	c := NewDockerControllerWithRunner(Config{CoreInstanceID: "instance", ExpectedDaemonID: "engine", RequireExpectedDaemon: true, NativeImageProvider: true, NativeImageReferenceLock: e.acquire, NativeRuntimeRelease: r.baseRelease, NativeRuntimeImageID: r.base, TempDir: t.TempDir()}, r)
	ctx := context.Background()
	ref := "nelvi-native-runtime:" + r.baseRelease
	e.addImage(r.base, true, nil, nil)
	if c.NativeImageBuildReady(ctx) {
		t.Fatal("missing tag advertised")
	}
	if im, err := c.ensureNativeRuntimeBaseAt(ctx, r.arch, t.TempDir()); err != nil || im.ID != r.base || !c.NativeImageBuildReady(ctx) {
		t.Fatal("exact base tag was not restored", im.ID, err)
	}
	delete(e.images[r.base].tags, ref)
	e.addImage(coordinationID("e"), true, []string{ref}, nil)
	if c.NativeImageBuildReady(ctx) {
		t.Fatal("foreign base advertised")
	}
	if _, err := c.ensureNativeRuntimeBaseAt(ctx, r.arch, t.TempDir()); !errors.Is(err, errNativeRuntimeBaseIdentity) || e.find(ref).id != coordinationID("e") {
		t.Fatal("foreign tag was not rejected", err)
	}
	delete(e.images, coordinationID("e"))
	delete(e.images, r.base)
	if _, err := c.ensureNativeRuntimeBaseAt(ctx, r.arch, filepath.Join(t.TempDir(), "missing")); !errors.Is(err, errNativeRuntimeBaseUnavailable) {
		t.Fatal("missing archive was not deferred", err)
	}
}
