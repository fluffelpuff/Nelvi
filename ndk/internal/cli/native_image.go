package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"nelvi/internal/nar"
)

const nativeImageUsage = "usage: ndk native-image inspect REGISTRY/REPOSITORY@sha256:DIGEST | build REGISTRY/REPOSITORY:TAG linux/amd64|linux/arm64 DIRECTORY | publish REGISTRY/REPOSITORY:TAG"

// Explicit developer commands use the developer's selected Docker daemon and
// existing registry credentials. Neither the Core nor NAPPs can invoke them.
func nativeImage(args []string, out io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	run := func(args ...string) ([]byte, error) { return exec.CommandContext(ctx, "docker", args...).Output() }
	return nativeImageCommand(args, out, run)
}

var nativeTagPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
var pushedDigestPattern = regexp.MustCompile(`(?m)^.*digest: (sha256:[0-9a-f]{64}) size: [0-9]+\s*$`)

func nativeTaggedRepository(tag string) (string, error) {
	i := strings.LastIndex(tag, ":")
	if i <= strings.LastIndex(tag, "/") || i < 0 || !nativeTagPattern.MatchString(tag[i+1:]) {
		return "", errors.New("native image requires an explicit registry repository and tag")
	}
	repo := tag[:i]
	spec := nar.NativeAppSpec{Image: repo + "@sha256:" + strings.Repeat("0", 64), CPUMilli: 1, MemoryMiB: 1, PIDs: 1, Network: "none", Persistence: "none"}
	if err := spec.Validate(); err != nil {
		return "", err
	}
	return repo, nil
}

func nativeImageCommand(args []string, out io.Writer, run func(...string) ([]byte, error)) error {
	if len(args) < 2 {
		return errors.New(nativeImageUsage)
	}
	ref := args[1]
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	switch args[0] {
	case "inspect":
		if len(args) != 2 {
			return errors.New(nativeImageUsage)
		}
		spec := nar.NativeAppSpec{Image: ref, CPUMilli: 1, MemoryMiB: 1, PIDs: 1, Network: "none", Persistence: "none"}
		if err := spec.Validate(); err != nil {
			return err
		}
		raw, err := run("image", "inspect", ref)
		if err != nil {
			return errors.New("Docker image inspection failed; pull or publish the exact immutable image first")
		}
		pins, err := nativeImagePins(ref, raw)
		if err != nil {
			return err
		}
		return enc.Encode(pins)
	case "build", "publish":
		repo, err := nativeTaggedRepository(ref)
		if err != nil {
			return err
		}
		if args[0] == "build" {
			if len(args) != 4 || (args[2] != "linux/amd64" && args[2] != "linux/arm64") || strings.TrimSpace(args[3]) == "" {
				return errors.New(nativeImageUsage)
			}
			if _, err = run("build", "--platform", args[2], "--tag", ref, "--", args[3]); err != nil {
				return errors.New("native Docker image build failed")
			}
		} else if len(args) != 2 {
			return errors.New(nativeImageUsage)
		}
		raw, err := run("image", "inspect", ref)
		if err != nil {
			return errors.New("native Docker image inspection failed")
		}
		im, err := nar.InspectNativeImageConfiguration(raw)
		if err != nil {
			return err
		}
		platform := im.OS + "/" + im.Architecture
		if args[0] == "build" {
			if platform != args[2] {
				return errors.New("built native image platform mismatch")
			}
			return enc.Encode(map[string]string{"tag": ref, "imageId": im.ID, "platform": platform})
		}
		// Read the digest from this exact successful push, not an arbitrary old
		// RepoDigests entry. Reject ambiguous/multi-platform output and re-inspect.
		pushed, err := run("image", "push", ref)
		if err != nil {
			return errors.New("native Docker image push failed")
		}
		matches := pushedDigestPattern.FindAllStringSubmatch(string(pushed), -1)
		if len(matches) != 1 {
			return errors.New("cannot establish one published repository digest")
		}
		immutable := repo + "@" + matches[0][1]
		raw, err = run("image", "inspect", immutable)
		if err != nil {
			return errors.New("published digest is not locally inspectable")
		}
		verified, err := nar.InspectNativeImage(immutable, im.ID, raw)
		if err != nil {
			return err
		}
		if verified.OS+"/"+verified.Architecture != platform {
			return errors.New("published native image platform mismatch")
		}
		return enc.Encode(nativeImagePinResult{Image: immutable, ImageID: im.ID, Platform: platform})
	default:
		return errors.New(nativeImageUsage)
	}
}

type nativeImagePinResult struct {
	Image    string `json:"image"`
	ImageID  string `json:"imageId"`
	Platform string `json:"platform"`
}

func nativeImagePins(ref string, raw []byte) (nativeImagePinResult, error) {
	im, err := nar.InspectNativeImage(ref, "", raw)
	if err != nil {
		return nativeImagePinResult{}, err
	}
	return nativeImagePinResult{Image: ref, ImageID: im.ID, Platform: im.OS + "/" + im.Architecture}, nil
}
