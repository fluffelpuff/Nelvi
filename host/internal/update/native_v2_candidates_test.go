package update

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/instances"
	"nelvi.host/internal/services"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func nativeV2JournalProof(j DurableJournal) NativeV2Candidates {
	p := NativeV2Candidates{Instance: j.InstanceID, DaemonID: j.EngineID, Release: j.TargetRelease, Architecture: "arm64"}
	for i, component := range []string{"native-runtime-system", "native-gateway-system"} {
		p.Images = append(p.Images, NativeV2Candidate{Component: component, SourceSHA256: strings.Repeat("a", 64), Tag: "nelvi-" + component + ":dev-arm64-" + strings.Repeat("b", 24), ImageID: "sha256:" + strings.Repeat(string(rune('c'+i)), 64)})
	}
	return p
}

func TestNativeV2CandidateJournalRoundTrip(t *testing.T) {
	store, j := createJournalFixture(t)
	p := nativeV2JournalProof(j)
	j.NativeV2Candidates = &p
	if err := store.Create(j); err != nil {
		t.Fatal(err)
	}
	got, err := store.Read()
	if err != nil || got.NativeV2Candidates == nil || got.NativeV2Candidates.Images[1] != p.Images[1] {
		t.Fatalf("candidate proof lost: %v", err)
	}
	got, err = store.RecordEvidence(j.OperationID, j.EngineID, BuiltVerified, []byte("fixture verification"))
	if err != nil || got.NativeV2Candidates == nil || got.NativeV2Candidates.Images[0] != p.Images[0] {
		t.Fatalf("candidate proof lost on phase transition: %v", err)
	}
}

func TestNativeV2CandidateJournalRejectsForeignProof(t *testing.T) {
	for _, mutate := range []func(*NativeV2Candidates){
		func(p *NativeV2Candidates) { p.Instance = "foreign" },
		func(p *NativeV2Candidates) { p.DaemonID = "foreign" },
		func(p *NativeV2Candidates) { p.Release = "26.11.0.26112011" },
		func(p *NativeV2Candidates) { p.Active = true },
		func(p *NativeV2Candidates) { p.Images = p.Images[:1] },
		func(p *NativeV2Candidates) {
			p.Images[1].Tag = strings.ReplaceAll(p.Images[1].Tag, strings.Repeat("b", 24), strings.Repeat("f", 24))
		},
		func(p *NativeV2Candidates) { p.Images[1].ImageID = p.Images[0].ImageID },
	} {
		store, j := createJournalFixture(t)
		p := nativeV2JournalProof(j)
		mutate(&p)
		j.NativeV2Candidates = &p
		if err := store.Create(j); err == nil {
			t.Fatal("foreign or incomplete preparation proof accepted")
		}
	}
}

func TestVerifyNativeV2CandidateImages(t *testing.T) {
	_, j := createJournalFixture(t)
	p := nativeV2JournalProof(j)
	for _, failure := range []string{"", "missing", "tag-changed", "source-changed", "architecture-changed", "daemon-changed", "daemon-changed-after"} {
		t.Run(failure, func(t *testing.T) {
			checks := 0
			run := func(_ context.Context, args ...string) (string, error) {
				if args[0] == "info" {
					checks++
					if failure == "daemon-changed" || (failure == "daemon-changed-after" && checks == 2) {
						return "foreign-daemon", nil
					}
					return p.DaemonID, nil
				}
				for _, image := range p.Images {
					if args[2] != image.ImageID && args[2] != image.Tag {
						continue
					}
					if failure == "missing" {
						return "", errors.New("missing image")
					}
					id, arch := image.ImageID, p.Architecture
					labels := map[string]string{"org.nelvi.component": image.Component, "org.nelvi.version": p.Release, "org.nelvi.native.runtime-contract": "nelvi.native-runtime/v2", "org.nelvi.native.v2-source": image.SourceSHA256, "org.nelvi.native.p2-source": image.SourceSHA256}
					entry := []string{"/usr/local/bin/nelvi-native-gateway"}
					if image.Component == "native-runtime-system" {
						entry = []string{"/bin/bash", "/usr/local/bin/nelvi-native-system-start"}
					}
					if failure == "tag-changed" && args[2] == image.Tag {
						id = "sha256:" + strings.Repeat("e", 64)
					}
					if failure == "source-changed" {
						labels["org.nelvi.native.v2-source"] = strings.Repeat("f", 64)
					}
					if failure == "architecture-changed" {
						arch = "amd64"
					}
					b, _ := json.Marshal([]any{map[string]any{"Id": id, "Os": "linux", "Architecture": arch, "Config": map[string]any{"Labels": labels, "User": "0:0", "Entrypoint": entry}}})
					return string(b), nil
				}
				return "", errors.New("unexpected image")
			}
			err := verifyNativeV2CandidateImages(context.Background(), run, p, p.Instance, p.DaemonID, p.Release, p.Architecture)
			if (failure == "") != (err == nil) {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
}

func TestNativeV2CandidateIdentity(t *testing.T) {
	release := "26.11.0.26112716"
	hash := strings.Repeat("a", 64)
	id := "sha256:" + strings.Repeat("b", 64)
	for _, component := range []string{"native-runtime-system", "native-gateway-system"} {
		t.Run(component, func(t *testing.T) {
			p := NativeV2Candidate{Component: component, SourceSHA256: hash}
			labels := map[string]string{"org.nelvi.component": component, "org.nelvi.version": release, "org.nelvi.native.runtime-contract": "nelvi.native-runtime/v2", "org.nelvi.native.v2-source": hash}
			entry := []string{"/usr/local/bin/nelvi-native-gateway"}
			if component == "native-runtime-system" {
				entry = []string{"/bin/bash", "/usr/local/bin/nelvi-native-system-start"}
				labels["org.nelvi.native.p2-source"] = hash
			}
			cfg := map[string]any{"Labels": labels, "User": "0:0", "Entrypoint": entry}
			img := map[string]any{"Id": id, "Os": "linux", "Architecture": "arm64", "Config": cfg}
			raw := func() string { b, _ := json.Marshal([]any{img}); return string(b) }
			if got, e := parseNativeV2Candidate(raw(), release, "arm64", p); e != nil || got != id {
				t.Fatalf("valid candidate rejected: %v", e)
			}
			for _, key := range []string{"org.nelvi.component", "org.nelvi.version", "org.nelvi.native.runtime-contract", "org.nelvi.native.v2-source"} {
				saved := labels[key]
				labels[key] = "wrong"
				if _, e := parseNativeV2Candidate(raw(), release, "arm64", p); e == nil {
					t.Fatalf("accepted changed %s", key)
				}
				labels[key] = saved
			}
			if _, e := parseNativeV2Candidate(raw(), release, "amd64", p); e == nil {
				t.Fatal("wrong architecture accepted")
			}
			cfg["Volumes"] = map[string]any{"/unsafe": map[string]any{}}
			if _, e := parseNativeV2Candidate(raw(), release, "arm64", p); e == nil {
				t.Fatal("unexpected volume accepted")
			}
		})
	}
}
func TestNativeV2CandidateTreeAndSource(t *testing.T) {
	root := t.TempDir()
	f := filepath.Join(root, "input")
	if e := os.WriteFile(f, []byte("one"), 0600); e != nil {
		t.Fatal(e)
	}
	a, e := nativeV2TreeSHA(context.Background(), root)
	if e != nil {
		t.Fatal(e)
	}
	b, e := nativeV2TreeSHA(context.Background(), root)
	if e != nil || a != b {
		t.Fatal("hash not stable")
	}
	if e = os.WriteFile(f, []byte("two"), 0600); e != nil {
		t.Fatal(e)
	}
	b, e = nativeV2TreeSHA(context.Background(), root)
	if e != nil || a == b {
		t.Fatal("hash did not change")
	}
	if e = os.Symlink(f, filepath.Join(root, "link")); e != nil {
		t.Fatal(e)
	}
	if _, e = nativeV2TreeSHA(context.Background(), root); e == nil {
		t.Fatal("symlink accepted")
	}
	dir := filepath.Join(root, "host/internal/services/native-runtime")
	archive, _, e := services.NativeBuildContext()
	if e != nil {
		t.Fatal(e)
	}
	reader := tar.NewReader(bytes.NewReader(archive))
	var incomplete, duplicate bytes.Buffer
	w := tar.NewWriter(&incomplete)
	dup := tar.NewWriter(&duplicate)
	for {
		h, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		dest := filepath.Join(dir, h.Name)
		if e = os.MkdirAll(filepath.Dir(dest), 0700); e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(dest, data, 0600); e != nil {
			t.Fatal(e)
		}
		write := func(writer *tar.Writer) {
			if e := writer.WriteHeader(&tar.Header{Name: h.Name, Mode: 0600, Size: int64(len(data))}); e != nil {
				t.Fatal(e)
			}
			if _, e := writer.Write(data); e != nil {
				t.Fatal(e)
			}
		}
		if h.Name != "sandbox/apk_diagnostic_linux.go" {
			write(w)
		}
		write(dup)
		if h.Name == "Dockerfile" {
			write(dup)
		}
	}
	if e := w.Close(); e != nil {
		t.Fatal(e)
	}
	if e := dup.Close(); e != nil {
		t.Fatal(e)
	}
	if e := matchEmbeddedNativeSource(root, archive); e != nil {
		t.Fatal(e)
	}
	if e := matchEmbeddedNativeSource(root, incomplete.Bytes()); e == nil || !strings.Contains(e.Error(), "CONTEXT_INCOMPLETE") {
		t.Fatalf("omitted source accepted: %v", e)
	}
	if e := matchEmbeddedNativeSource(root, duplicate.Bytes()); e == nil {
		t.Fatal("duplicate accepted")
	}
	added := filepath.Join(dir, "sandbox/future_linux.go")
	if e := os.WriteFile(added, []byte("package sandbox\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := matchEmbeddedNativeSource(root, archive); e == nil {
		t.Fatal("new source missing from old archive accepted")
	}
	if e := os.Remove(added); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, "sandbox/future_linux_test.go"), []byte("package sandbox\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := matchEmbeddedNativeSource(root, archive); e != nil {
		t.Fatalf("test-only file should not alter production context: %v", e)
	}
	probe := filepath.Join(dir, "ngs/motion_cgo_linux_test.go")
	probeBytes, e := os.ReadFile(probe)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.Remove(probe); e != nil {
		t.Fatal(e)
	}
	if e = matchEmbeddedNativeSource(root, archive); e == nil || !strings.Contains(e.Error(), "BUILD_PROBES_INCOMPLETE") {
		t.Fatalf("missing required build probe accepted: %v", e)
	}
	if e = os.WriteFile(probe, probeBytes, 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("other"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := matchEmbeddedNativeSource(root, archive); e == nil || !strings.Contains(e.Error(), "NATIVE_V2_EMBEDDED_SOURCE_MISMATCH: Dockerfile") {
		t.Fatal("mismatched source accepted")
	}
}
func TestNativeV2CandidateRequiresConfirmation(t *testing.T) {
	out, e := PrepareNativeV2Candidates(context.Background(), instances.Registry{}, engine.Client{}, instances.Instance{}, "", "26.11.0.26112716", "arm64", "daemon", false)
	if e == nil || out.Active || len(out.Images) != 0 {
		t.Fatal("unconfirmed build accepted")
	}
}
func TestNativeV2MigrationProfileIdentity(t *testing.T) {
	owner := "core-owner"
	org, user, app := "org-a", "user-a", "app-a"
	b, _ := json.Marshal([]string{owner, org, user, app})
	name := fmt.Sprintf("nelvi-native-profile-%x", sha256.Sum256(b))
	labels := map[string]string{"org.nelvi.managed": "true", "org.nelvi.component": "native-user-profile", "org.nelvi.instance": owner, "org.nelvi.organization-id": org, "org.nelvi.user-id": user, "org.nelvi.service-id": app}
	v := map[string]any{"Name": name, "Driver": "local", "Scope": "local", "Labels": labels}
	raw := func() string { b, _ := json.Marshal([]any{v}); return string(b) }
	if p, e := nativeV2Profile(raw(), name, owner); e != nil || p.User != user || p.App != app {
		t.Fatalf("valid profile rejected: %v", e)
	}
	if _, e := nativeV2Profile(raw(), name, "foreign"); e == nil {
		t.Fatal("foreign owner accepted")
	}
	labels["org.nelvi.user-id"] = "user-b"
	if _, e := nativeV2Profile(raw(), name, owner); e == nil {
		t.Fatal("profile name binding not checked")
	}
	labels["org.nelvi.user-id"] = user
	v["Options"] = map[string]string{"device": "/host"}
	if _, e := nativeV2Profile(raw(), name, owner); e == nil {
		t.Fatal("host-backed volume accepted")
	}
}

func TestManagedGatewayArtifactProof(t *testing.T) {
	_, j := createJournalFixture(t)
	p := nativeV2JournalProof(j)
	a := &p.Images[1]
	a.ArtifactSHA256 = strings.Repeat("d", 64)
	a.Tag = a.canonicalTag(p.Release, p.Architecture)
	if a.Tag != a.canonicalTag("26.12.0.2612099", p.Architecture) {
		t.Fatal("gateway image tied to release")
	}
	if err := p.validate(p.Instance, p.DaemonID, p.Release, p.Architecture); err != nil {
		t.Fatal(err)
	}
	meta := Manifest{Version: p.Release, Services: map[string]ServiceArtifact{"nelvi-native-gateway": {Executable: "bin/nelvi-native-gateway"}}, Files: map[string]string{"bin/nelvi-native-gateway": a.ArtifactSHA256}}
	if err := VerifyNativeV2ReleaseArtifacts(meta, p); err != nil {
		t.Fatal(err)
	}
	meta.Files["bin/nelvi-native-gateway"] = strings.Repeat("e", 64)
	if VerifyNativeV2ReleaseArtifacts(meta, p) == nil {
		t.Fatal("different executable accepted")
	}
	a.ArtifactSHA256 = ""
	if p.validate(p.Instance, p.DaemonID, p.Release, p.Architecture) == nil {
		t.Fatal("stable tag without executable proof accepted")
	}
}

func TestManagedNativeRuntimeArtifactProof(t *testing.T) {
	_, j := createJournalFixture(t)
	p := nativeV2JournalProof(j)
	meta := Manifest{Version: p.Release, Services: map[string]ServiceArtifact{}, Files: map[string]string{}}
	for i, name := range nativeRuntimeArtifactNames {
		path := "bin/" + name
		meta.Services[name] = ServiceArtifact{Executable: path}
		meta.Files[path] = strings.Repeat(string(rune('a'+i)), 64)
	}
	digest, err := nativeRuntimeArtifactDigest(meta)
	if err != nil {
		t.Fatal(err)
	}
	a := &p.Images[0]
	a.ArtifactSHA256 = digest
	a.Tag = a.canonicalTag(p.Release, p.Architecture)
	if a.Tag != a.canonicalTag("26.12.0.2612099", p.Architecture) {
		t.Fatal("runtime image tied to release")
	}
	if err = p.validate(p.Instance, p.DaemonID, p.Release, p.Architecture); err != nil {
		t.Fatal(err)
	}
	if err = VerifyNativeV2ReleaseArtifacts(meta, p); err != nil {
		t.Fatal(err)
	}
	meta.Files["bin/nelvi-nwc"] = strings.Repeat("d", 64)
	if VerifyNativeV2ReleaseArtifacts(meta, p) == nil {
		t.Fatal("changed compositor accepted")
	}
}

func TestReleaseCompilerNativeContext(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "compiler")
	if err = prepareReleaseCompilerContext(context.Background(), root, dest); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dest, "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"AS manager-build", "AS relay-build", "AS nwc-smoke", "COPY --from=manager-build /out/nelvi-native-manager /nelvi-native-artifacts/nelvi-native-manager", "COPY --from=relay-build /out/nelvi-native-relay /nelvi-native-artifacts/nelvi-native-relay", "COPY --from=nwc-smoke /out/nelvi-nwc /nelvi-native-artifacts/nelvi-nwc"} {
		if !strings.Contains(string(b), marker) {
			t.Fatal("missing compiler input", marker)
		}
	}
	for _, name := range []string{"manager/main_linux.go", "relay/main_linux.go", "graphics/build-nwc.sh", "graphics/build-codecs.sh"} {
		if _, err = os.Stat(filepath.Join(dest, name)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDisabledNativeUpdateDoesNotRequireImages(t *testing.T) {
	_, j := createJournalFixture(t)
	p := nativeV2JournalProof(j)
	p.Images = []NativeV2Candidate{}
	calls := 0
	run := func(_ context.Context, args ...string) (string, error) {
		calls++
		if args[0] != "info" {
			t.Fatalf("disabled target inspected an image: %v", args)
		}
		return j.EngineID, nil
	}
	if err := verifyNativeV2CandidateImages(context.Background(), run, p, j.InstanceID, j.EngineID, j.TargetRelease, p.Architecture, true); err != nil || calls != 2 {
		t.Fatalf("disabled target rejected: calls=%d, error=%v", calls, err)
	}
	if err := verifyNativeV2CandidateImages(context.Background(), run, p, j.InstanceID, j.EngineID, j.TargetRelease, p.Architecture, false); err == nil {
		t.Fatal("enabled target accepted missing images")
	}
	if err := verifyNativeV2CandidateImages(context.Background(), run, p, j.InstanceID, "foreign-daemon", j.TargetRelease, p.Architecture, true); err == nil {
		t.Fatal("disabled target accepted foreign daemon")
	}
}
