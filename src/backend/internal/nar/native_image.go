package nar

import (
	"encoding/json"
	"errors"
	"slices"
)

const NativeRuntimeBaseComponent = "native-runtime-base"
const NativeRuntimeComponentLabel = "org.nelvi.component"

// NativeImageInspection is the bounded subset of Docker's image inspection
// used by both the provider and NDK. Validating it does not establish trust.
type NativeImageInspection struct {
	ID           string `json:"Id"`
	RepoDigests  []string
	OS           string `json:"Os"`
	Architecture string
	Config       struct {
		Labels                   map[string]string
		User                     string
		Entrypoint, Cmd, OnBuild []string
		Volumes                  map[string]any
	}
	RootFS struct {
		Type   string
		Layers []string
	}
}

func InspectNativeImage(ref, pin string, raw []byte) (NativeImageInspection, error) {
	im, err := InspectNativeImageConfiguration(raw)
	if err != nil {
		return NativeImageInspection{}, err
	}
	spec := NativeAppSpec{Image: ref, ImageID: im.ID, CPUMilli: 1, MemoryMiB: 1, PIDs: 1, Network: "none", Persistence: "none"}
	if spec.Validate() != nil || IsNativeBuildReference(ref) || (pin != "" && im.ID != pin) || !slices.Contains(im.RepoDigests, ref) {
		return NativeImageInspection{}, errors.New("native image digest, ID or platform mismatch")
	}
	return im, nil
}

// InspectNativeImageConfiguration validates a locally built image before it has
// a registry digest. It does not approve the image for runtime execution.
func InspectNativeImageConfiguration(raw []byte) (NativeImageInspection, error) {
	var images []NativeImageInspection
	if json.Unmarshal(raw, &images) != nil || len(images) != 1 {
		return NativeImageInspection{}, errors.New("invalid native image inspection")
	}
	im := images[0]
	if !nativeImageIDPattern.MatchString(im.ID) || im.OS != "linux" || (im.Architecture != "amd64" && im.Architecture != "arm64") {
		return NativeImageInspection{}, errors.New("native image ID or platform mismatch")
	}
	if im.Config.Labels[NativeRuntimeComponentLabel] != NativeRuntimeBaseComponent || im.Config.User != "65532:65532" || len(im.Config.Entrypoint) != 1 || im.Config.Entrypoint[0] != "/usr/local/bin/nelvi-native-start" || len(im.Config.Cmd) != 0 || len(im.Config.Volumes) != 0 || len(im.Config.OnBuild) != 0 {
		return NativeImageInspection{}, errors.New("native image does not meet runtime base contract")
	}
	return im, nil
}
