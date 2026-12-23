package update

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nelvi.host/internal/engine"
	"nelvi.host/internal/instances"
)

func TestSharedDeploymentImageVerification(t *testing.T) {
	ctx := context.Background()
	const release, daemon = "26.12.0.2612104", "daemon-test"
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("IMAGE_FIXTURES", dir)
	t.Setenv("IMAGE_DAEMON", daemon)
	t.Setenv("IMAGE_BAD_ARCH_ID", "")
	// No mutating Docker command is implemented by this fixture.
	script := `#!/bin/sh
set -eu
[ "$1" = exec ] && [ "$2" = nelvi-dind-test ] && [ "$3" = docker ] || exit 99
shift 3
case "$1" in
 info) printf '%s\n' "$IMAGE_DAEMON";;
 image) [ "$2" = inspect ] || exit 98
   if [ "$3" = --format ]; then
     [ "$4" = '{{.Architecture}}' ] || exit 97
     if [ "$5" = "$IMAGE_BAD_ARCH_ID" ]; then echo arm64; else echo amd64; fi
   else
     cat "$IMAGE_FIXTURES/$3.json"
   fi;;
 *) exit 96;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	meta := Manifest{Version: release, Architecture: "amd64", RuntimeContract: serviceRuntimeContract, RuntimeLauncher: runtimeLauncherV2, Services: serviceArtifacts(true)}
	proofs := deploymentImageProofs{
		core: "sha256:" + strings.Repeat("a", 64), frontend: "sha256:" + strings.Repeat("b", 64), services: "sha256:" + strings.Repeat("c", 64),
		controller: "sha256:" + strings.Repeat("d", 64), native: "sha256:" + strings.Repeat("e", 64), terminal: "sha256:" + strings.Repeat("f", 64),
	}
	write := func(tag, id string, config map[string]any) {
		t.Helper()
		raw, err := json.Marshal([]map[string]any{{"Id": id, "Os": "linux", "Architecture": "amd64", "Config": config}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, tag+".json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	labels := func(values map[string]string) map[string]any { return map[string]any{"Labels": values} }
	write(coreTag(runtimeLauncherV2), proofs.core, labels(map[string]string{"org.nelvi.artifact-reference": "v1"}))
	write(instances.FrontendRuntimeV3, proofs.frontend, labels(nil))
	write(serviceTag(runtimeLauncherV2), proofs.services, labels(map[string]string{"org.nelvi.artifact-reference": "v1", "org.nelvi.runtime-contract": serviceRuntimeContract}))
	write(ControllerRuntimeTag, proofs.controller, labels(map[string]string{"org.nelvi.artifact-reference": "v1", "org.nelvi.component": "service-controller"}))
	nativeTag, terminalTag := "nelvi-native-runtime:"+release, "nelvi-terminal-runtime:"+release
	write(nativeTag, proofs.native, map[string]any{"Labels": map[string]string{"org.nelvi.component": "native-runtime-base", "org.nelvi.version": release, "org.nelvi.native.runtime-contract": "nelvi.native-runtime/v1"}, "User": "65532:65532", "Entrypoint": []string{"/usr/local/bin/nelvi-native-start"}})
	write(terminalTag, proofs.terminal, labels(map[string]string{"org.nelvi.version": release, "org.nelvi.component": "terminal-runtime"}))
	cli := engine.Client{InnerContainer: "nelvi-dind-test"}
	install := func(p deploymentImageProofs, disabled bool) error {
		return VerifyInstallPreparedImages(ctx, cli, daemon, release, meta, instances.SystemConfiguration{TerminalRuntimeDisabled: disabled}, p.core, p.frontend, p.services, p.controller, p.native, p.terminal)
	}
	update := func(p deploymentImageProofs) error {
		return verifyPreparedReleaseImages(ctx, cli, DurableJournal{EngineID: daemon, TargetRelease: release, RuntimeLauncher: runtimeLauncherV2, CoreRuntimeImageID: p.core, FrontendRuntimeImageID: p.frontend, ServiceRuntimeImageID: p.services, ControllerImageID: p.controller, NativeRuntimeImageID: p.native, TerminalImageID: p.terminal}, meta.Architecture, false)
	}
	if err := install(proofs, false); err != nil {
		t.Fatal(err)
	}
	if err := update(proofs); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		alter func(*deploymentImageProofs)
	}{
		{"core", func(p *deploymentImageProofs) { p.core = proofs.terminal }},
		{"frontend", func(p *deploymentImageProofs) { p.frontend = proofs.terminal }},
		{"services", func(p *deploymentImageProofs) { p.services = proofs.terminal }},
		{"controller", func(p *deploymentImageProofs) { p.controller = proofs.terminal }},
		{"native", func(p *deploymentImageProofs) { p.native = proofs.terminal }},
		{"terminal", func(p *deploymentImageProofs) { p.terminal = proofs.core }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := proofs
			tc.alter(&p)
			a, b := install(p, false), update(p)
			if a == nil || b == nil || a.Error() != b.Error() {
				t.Fatalf("changed proof was not rejected by the common gate: install=%v update=%v", a, b)
			}
		})
	}
	t.Setenv("IMAGE_BAD_ARCH_ID", proofs.controller)
	if a, b := install(proofs, false), update(proofs); a == nil || b == nil || a.Error() != b.Error() {
		t.Fatalf("wrong controller architecture accepted: %v / %v", a, b)
	}
	t.Setenv("IMAGE_BAD_ARCH_ID", "")
	t.Setenv("IMAGE_DAEMON", "daemon-other")
	if a, b := install(proofs, false), update(proofs); a == nil || b == nil || a.Error() != b.Error() {
		t.Fatalf("foreign daemon accepted: %v / %v", a, b)
	}
	t.Setenv("IMAGE_DAEMON", daemon)
	missing := proofs
	missing.core = ""
	if err := install(missing, false); err == nil {
		t.Fatal("missing mandatory installation image proof accepted")
	}
	if err := install(proofs, true); err == nil {
		t.Fatal("unexpected terminal image proof accepted")
	}
	if err := os.Remove(filepath.Join(dir, terminalTag+".json")); err != nil {
		t.Fatal(err)
	}
	missing = proofs
	missing.terminal = ""
	if err := install(missing, false); err == nil {
		t.Fatal("missing enabled terminal image proof accepted")
	}
	if err := install(missing, true); err != nil {
		t.Fatal(err)
	}
	if err := update(missing); err != nil {
		t.Fatal(err)
	}
	missing.native = ""
	if err := install(missing, true); err == nil {
		t.Fatal("missing enabled native image proof accepted")
	}
	if err := os.Remove(filepath.Join(dir, nativeTag+".json")); err != nil {
		t.Fatal(err)
	}
	for _, terminalOff := range []bool{false, true} {
		p := missing
		if !terminalOff {
			p.terminal = proofs.terminal
			write(terminalTag, proofs.terminal, labels(map[string]string{"org.nelvi.version": release, "org.nelvi.component": "terminal-runtime"}))
		}
		if err := VerifyInstallPreparedImages(ctx, cli, daemon, release, meta, instances.SystemConfiguration{NativeRuntimeDisabled: true, TerminalRuntimeDisabled: terminalOff}, p.core, p.frontend, p.services, p.controller, p.native, p.terminal); err != nil {
			t.Fatalf("disabled native requires an image (terminal off=%t): %v", terminalOff, err)
		}
	}

}
