package cli

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"nelvi/internal/nar"
	"nelvi/internal/narsource"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeAppNDKBuild(t *testing.T) {
	dir := t.TempDir()
	m := narsource.AppManifest{Schema: narsource.AppSourceSchema, Type: nar.AppTypeNativeLinux, ID: "org.example.native", Name: "Native", Version: "1.0.0", Publisher: "Example", Description: "Native package test", Icon: "app", Native: &nar.NativeAppSpec{Image: "registry.example/native/firefox@sha256:" + strings.Repeat("a", 64), ImageID: "sha256:" + strings.Repeat("b", 64), CPUMilli: 1000, MemoryMiB: 1024, PIDs: 256, Network: "none", Persistence: "none"}, LaunchPermission: "org.example.native.launch", Permissions: []string{"org.example.native.launch", "nelvi.runtime.use"}, Targets: []string{"workspace"}, Windows: []narsource.WindowDefinition{{ID: "main", Title: "Native", Initial: true}}, DefaultLocale: "en-US", Locales: map[string]string{"en-US": "en.json"}}
	m.IconFile = "icon.png"
	var icon bytes.Buffer
	if err := png.Encode(&icon, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "icon.png"), icon.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "app.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "en.json"), []byte(`{"app.name":"Native"}`), 0600); err != nil {
		t.Fatal(err)
	}
	call(t, "validate", dir)
	call(t, "build", "--source", dir)
	artifact := filepath.Join(dir, "dist", "org.example.native.napp")
	doc, err := nar.ReadFile(artifact)
	if err != nil {
		t.Fatal(err)
	}
	if doc.App.Type != nar.AppTypeNativeLinux || *doc.App.Native != *m.Native || len(doc.Resources) != 3 || doc.Metadata.IconResource != "icon" {
		t.Fatalf("unexpected package: %#v", doc)
	}
	if !strings.Contains(call(t, "inspect", artifact), `"appType": "native-linux"`) {
		t.Fatal("missing native app type")
	}
	call(t, "validate", artifact)
	// The source decoder must reject arbitrary runtime flags rather than ignore them.
	data = bytes.Replace(data, []byte(`"cpuMilli":1000`), []byte(`"cpuMilli":1000,"privileged":true`), 1)
	if err = os.WriteFile(filepath.Join(dir, "app.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = Run([]string{"validate", dir}, &bytes.Buffer{}); err == nil {
		t.Fatal("arbitrary runtime flag accepted")
	}
}

func TestNativeImagePins(t *testing.T) {
	ref := "registry.example/app@sha256:" + strings.Repeat("a", 64)
	id := "sha256:" + strings.Repeat("b", 64)
	raw, _ := json.Marshal([]any{map[string]any{"Id": id, "RepoDigests": []string{ref}, "Os": "linux", "Architecture": "amd64", "Config": map[string]any{"Labels": map[string]string{"org.nelvi.component": "native-runtime-base"}, "User": "65532:65532", "Entrypoint": []string{"/usr/local/bin/nelvi-native-start"}}}})
	got, err := nativeImagePins(ref, raw)
	if err != nil || got.ImageID != id || got.Platform != "linux/amd64" {
		t.Fatal(got, err)
	}
	if _, err = nativeImagePins("registry.example/other@sha256:"+strings.Repeat("a", 64), raw); err == nil {
		t.Fatal("wrong digest accepted")
	}
	if _, err = nativeImagePins(ref, bytes.Replace(raw, []byte(`"65532:65532"`), []byte(`"root"`), 1)); err == nil {
		t.Fatal("invalid runtime user accepted")
	}
}

func TestNativeInstallNDKBuild(t *testing.T) {
	dir := t.TempDir()
	m := narsource.AppManifest{Schema: narsource.AppSourceSchema, Type: nar.AppTypeNativeLinux, ID: "org.example.apk", Name: "APK", Version: "1.0.0", Publisher: "Example", Description: "APK package test", Icon: "app", Native: &nar.NativeAppSpec{CPUMilli: 1000, MemoryMiB: 1024, PIDs: 256, Network: "none", Persistence: "none"}, NativeInstall: &nar.NativeInstallSpec{BaseContract: nar.NativeRuntimeContractV2, Distribution: "alpine:3.22", Repositories: []string{"main", "community"}, Packages: []string{"firefox", "sway", "wayvnc"}, Launcher: []string{"/usr/bin/firefox"}}, LaunchPermission: "org.example.apk.launch", Permissions: []string{"org.example.apk.launch", "nelvi.runtime.use"}, Targets: []string{"workspace"}, Windows: []narsource.WindowDefinition{{ID: "main", Title: "APK", Initial: true}}}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "app.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	call(t, "validate", dir)
	call(t, "build", "--source", dir)
	path := filepath.Join(dir, "dist", "org.example.apk.napp")
	call(t, "validate", path)
	if !strings.Contains(call(t, "inspect", path), `"nativeInstall"`) {
		t.Fatal("missing signed declaration")
	}
	doc, err := nar.ReadFile(path)
	if err != nil || doc.App.NativeInstall == nil || doc.App.Native.Image != "" {
		t.Fatal(doc, err)
	}
	raw = bytes.Replace(raw, []byte(`"distribution":"alpine:3.22"`), []byte(`"distribution":"alpine:3.22","mounts":[]`), 1)
	if err = os.WriteFile(filepath.Join(dir, "app.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = Run([]string{"validate", dir}, &bytes.Buffer{}); err == nil {
		t.Fatal("unknown install field accepted")
	}
}
