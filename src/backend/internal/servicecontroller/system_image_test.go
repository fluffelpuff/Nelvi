package servicecontroller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"nelvi/internal/nar"
)

const approvedImage = "registry.example.org/nelvi/office@sha256:" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

type systemImageRunner struct {
	fakeRunner
	imagePresent  bool
	imageMatches  bool
	imageHealthy  bool
	volumeLabels  map[string]string
	foreignVolume bool
	failStart     bool
	originalCalls [][]string
}

func (r *systemImageRunner) Run(ctx context.Context, dir string, args ...string) ([]byte, error) {
	r.originalCalls = append(r.originalCalls, append([]string(nil), args...))
	if len(args) >= 2 && args[0] == "image" && args[1] == "inspect" {
		if !r.imagePresent {
			return nil, errors.New("image missing")
		}
		if len(args) > 3 && args[2] == "--format" {
			switch args[3] {
			case "{{json .RepoDigests}}":
				if r.imageMatches {
					return []byte("[\"" + approvedImage + "\"]"), nil
				}
				return []byte("[\"bad-image\"]"), nil
			case "{{.Os}}":
				return []byte("linux"), nil
			case "{{json .Config.Healthcheck.Test}}":
				if r.imageHealthy {
					return []byte("[\"CMD-SHELL\",\"curl localhost || exit 1\"]"), nil
				}
				return []byte("null"), nil
			}
		}
	}
	if len(args) >= 2 && args[0] == "volume" && args[1] == "create" {
		if r.foreignVolume {
			return []byte("preexisting"), nil
		}
		if r.volumeLabels == nil {
			r.volumeLabels = map[string]string{}
		}
		for i := 2; i+1 < len(args); i++ {
			if args[i] == "--label" {
				parts := strings.SplitN(args[i+1], "=", 2)
				r.volumeLabels[parts[0]] = parts[1]
			}
		}
		return []byte("created"), nil
	}
	if len(args) >= 2 && args[0] == "volume" && args[1] == "inspect" {
		d, _ := json.Marshal(r.volumeLabels)
		return d, nil
	}
	if len(args) >= 2 && args[0] == "container" && args[1] == "create" {
		// The baseline fake runner deliberately prohibits *any* mount; the system
		// image runner only allows the exact controller-owned Docker volume mount.
		filtered := make([]string, 0, len(args))
		for i := 0; i < len(args); i++ {
			if args[i] == "--mount" {
				if i+1 >= len(args) || !strings.HasPrefix(args[i+1], "type=volume,source=nelvi-system-data-") || !strings.HasSuffix(args[i+1], ",target=/var/lib/office") {
					return nil, errors.New("unsafe system image mount")
				}
				i++
				continue
			}
			filtered = append(filtered, args[i])
		}
		r.fakeRunner.image = approvedImage
		return r.fakeRunner.Run(ctx, dir, filtered...)
	}
	return r.fakeRunner.Run(ctx, dir, args...)
}
func newSystemImageNAR(t *testing.T) []byte {
	t.Helper()
	doc, err := nar.Decode(testContainerService(t))
	if err != nil {
		t.Fatal(err)
	}
	doc.Service.Runtime = "system-image"
	doc.Service.Container.Files = nil
	doc.Service.Container.Args = nil
	doc.Service.Container.Healthcheck.Kind = "image"
	raw, err := nar.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
func bindingFor(raw []byte) SystemImageBinding {
	h := sha256.Sum256(raw)
	return SystemImageBinding{Reference: approvedImage, ArtifactSHA256: hex.EncodeToString(h[:]), DataPath: "/var/lib/office"}
}
func TestSystemImageDeploymentRequiresExactCoreBinding(t *testing.T) {
	raw := newSystemImageNAR(t)
	for _, tc := range []struct {
		name    string
		binding SystemImageBinding
	}{
		{"no distribution approval", SystemImageBinding{}},
		{"mutable tag", SystemImageBinding{Reference: "registry.example.org/app:latest", ArtifactSHA256: bindingFor(raw).ArtifactSHA256}},
		{"foreign NAR", SystemImageBinding{Reference: approvedImage, ArtifactSHA256: strings.Repeat("0", 64)}},
		{"host mount request", SystemImageBinding{Reference: approvedImage, ArtifactSHA256: bindingFor(raw).ArtifactSHA256, DataPath: "/var/run/docker.sock"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &systemImageRunner{imagePresent: true, imageMatches: true, imageHealthy: true}
			c := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, r)
			_, err := c.Deploy(context.Background(), raw, DeploymentContext{InstanceID: "service:com.example.service:org:org-a", OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890", SystemImage: tc.binding})
			if err == nil {
				t.Fatal("untrusted system image deployment accepted")
			}
			for _, call := range r.originalCalls {
				if len(call) > 1 && call[0] == "container" && call[1] == "create" {
					t.Fatal("unsafe system image container was created")
				}
			}
		})
	}
}
func TestSystemImageCannotPullOrBuildAndMustPreserveRevisionVolume(t *testing.T) {
	raw := newSystemImageNAR(t)
	for _, tc := range []struct {
		name                      string
		present, matches, healthy bool
	}{
		{"not preloaded", false, true, true}, {"wrong digest", true, false, true}, {"no image healthcheck", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &systemImageRunner{imagePresent: tc.present, imageMatches: tc.matches, imageHealthy: tc.healthy}
			c := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, r)
			_, err := c.Deploy(context.Background(), raw, DeploymentContext{InstanceID: "service:com.example.service:org:org-a", OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890", SystemImage: bindingFor(raw)})
			if err == nil {
				t.Fatal("invalid pinned image accepted")
			}
			for _, call := range r.originalCalls {
				if len(call) > 1 && call[0] == "image" && (call[1] == "pull" || call[1] == "build") {
					t.Fatal("system image was pulled or built")
				}
			}
		})
	}
	r := &systemImageRunner{imagePresent: true, imageMatches: true, imageHealthy: true}
	c := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, r)
	deployment, err := c.Deploy(context.Background(), raw, DeploymentContext{InstanceID: "service:com.example.service:org:org-a", OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890", SystemImage: bindingFor(raw)})
	if err != nil {
		t.Fatal(err)
	}
	if deployment.Image != approvedImage || !r.started {
		t.Fatalf("image not started: %+v", deployment)
	}
	foundMount, foundReadOnly, foundIsolated := false, false, false
	for _, call := range r.originalCalls {
		text := strings.Join(call, " ")
		if strings.Contains(text, "image build") || strings.Contains(text, "image pull") || strings.Contains(text, "image rm") {
			t.Fatal("external image must never be modified/pulled/built")
		}
		if strings.HasPrefix(text, "container create") {
			foundMount = strings.Contains(text, "--mount type=volume,source=nelvi-system-data-") && strings.Contains(text, ",target=/var/lib/office")
			foundReadOnly = strings.Contains(text, "--read-only") && strings.Contains(text, "--user 65532:65532")
		}
		if strings.HasPrefix(text, "network create") {
			foundIsolated = strings.Contains(text, "--internal")
		}
	}
	if !foundMount || !foundReadOnly || !foundIsolated {
		t.Fatal("system image must preserve managed data and container/network isolation")
	}
	if systemImageVolumeName("nelvi", "service:com.example.service:org:org-a", bindingFor(raw).ArtifactSHA256, approvedImage) == systemImageVolumeName("nelvi", "service:com.example.service:org:org-b", bindingFor(raw).ArtifactSHA256, approvedImage) {
		t.Fatal("volume data leaked across organizations")
	}
}

// Reusing a deterministic volume name is allowed only if it belongs to the
// exact Core, instance and artifact. Docker volume create is idempotent, so
// a forged/preexisting name must be checked with volume inspect as well.
func TestSystemImageRejectsForeignPreexistingVolume(t *testing.T) {
	raw := newSystemImageNAR(t)
	r := &systemImageRunner{imagePresent: true, imageMatches: true, imageHealthy: true, foreignVolume: true, volumeLabels: map[string]string{managedLabel: "false"}}
	c := NewDockerControllerWithRunner(Config{TempDir: t.TempDir()}, r)
	_, err := c.Deploy(context.Background(), raw, DeploymentContext{InstanceID: "service:com.example.service:org:org-a", OrganizationID: "org-a", ServiceToken: "test-service-token-012345678901234567890", SystemImage: bindingFor(raw)})
	if err == nil || !strings.Contains(err.Error(), "mismatched ownership") {
		t.Fatalf("foreign volume was not rejected: %v", err)
	}
	for _, call := range r.originalCalls {
		if len(call) >= 2 && call[0] == "container" && call[1] == "create" {
			t.Fatal("controller mounted a foreign persistent volume")
		}
	}
}

func TestSystemImageRevisionAndTenantVolumesAreDifferent(t *testing.T) {
	oldRef := approvedImage
	newRef := "registry.example.org/nelvi/office@sha256:" + strings.Repeat("b", 64)
	sha := strings.Repeat("c", 64)
	a := systemImageVolumeName("core-one", "instance-a", sha, oldRef)
	tests := []string{
		systemImageVolumeName("core-one", "instance-a", sha, newRef),
		systemImageVolumeName("core-one", "instance-b", sha, oldRef),
		systemImageVolumeName("core-two", "instance-a", sha, oldRef),
		systemImageVolumeName("core-one", "instance-a", strings.Repeat("d", 64), oldRef),
	}
	for _, other := range tests {
		if other == a || other == "" {
			t.Fatal("persistent volumes are not revision/instance/Core/artifact isolated")
		}
	}
	if systemImageVolumeName("core-one", "instance-a", sha, oldRef) != a {
		t.Fatal("rollback would not recover the prior revision volume")
	}
}
