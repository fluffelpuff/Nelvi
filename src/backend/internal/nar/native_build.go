package nar

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// A build reference identifies a signed recipe, NOT an OCI image/config digest.
// A separate verified runtime image ID is assigned by the selected controller.
const NativeRuntimeContractV1 = "nelvi.native-runtime/v1"
const NativeRuntimeContractLabel = "org.nelvi.native.runtime-contract"

const NativeBuildResourceID = "native.build"
const NativeBuildResourceType = "native-build"
const NativeBuildReferencePrefix = "nelvi-native-build:"
const MaxNativeBuildBytes = 2 << 20

var nativeBuildRefPattern = regexp.MustCompile(`^nelvi-native-build:[0-9a-f]{64}$`)
var nativeBuildPackage = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]{0,127}$`)
var nativeBuildFile = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

// The first build contract deliberately has no arbitrary Dockerfile, RUN,
// build arguments, URLs, secrets or host mounts. The controller generates the
// Dockerfile from this data using the release-owned Debian runtime base.
// Snapshot freezes the signed Debian package indexes (including dependencies).
// Launcher and configuration files run/read only inside the resulting app.
type NativeBuildRecipe struct {
	BaseContract string            `json:"baseContract"`
	Snapshot     string            `json:"snapshot"`
	Packages     []string          `json:"packages"`
	Launcher     []byte            `json:"launcher"`
	Files        map[string][]byte `json:"files,omitempty"`
}

func IsNativeBuildReference(ref string) bool { return nativeBuildRefPattern.MatchString(ref) }

func (r NativeBuildRecipe) Validate() error {
	if r.BaseContract != NativeRuntimeContractV1 {
		return errors.New("native build requires nelvi.native-runtime/v1")
	}
	t, err := time.Parse("20060102T150405Z", r.Snapshot)
	if err != nil || t.Year() < 2025 || t.Format("20060102T150405Z") != r.Snapshot {
		return errors.New("native build requires an exact Debian snapshot timestamp")
	}
	if len(r.Packages) < 1 || len(r.Packages) > 64 {
		return errors.New("native build package count out of bounds")
	}
	seen := map[string]bool{}
	for _, p := range r.Packages {
		if !nativeBuildPackage.MatchString(p) || strings.HasSuffix(p, "+") || strings.HasSuffix(p, "-") || seen[p] {
			return errors.New("invalid or duplicate native build package")
		}
		seen[p] = true
	}
	if len(r.Launcher) == 0 || len(r.Launcher) > 128<<10 || !utf8.Valid(r.Launcher) || bytes.ContainsRune(r.Launcher, 0) || !bytes.HasPrefix(r.Launcher, []byte("#!/bin/bash\n")) {
		return errors.New("native build requires a bounded Bash launcher")
	}
	if len(r.Files) > 16 {
		return errors.New("too many native build files")
	}
	total := len(r.Launcher)
	for name, data := range r.Files {
		if !nativeBuildFile.MatchString(name) || name == "." || name == ".." || strings.EqualFold(name, "launcher.sh") || len(data) > 128<<10 {
			return errors.New("invalid native build file")
		}
		total += len(data)
	}
	if total > 1<<20 {
		return errors.New("native build data exceeds bound")
	}
	return nil
}

func NativeBuildResource(recipe NativeBuildRecipe) (Resource, string, error) {
	if err := recipe.Validate(); err != nil {
		return Resource{}, "", err
	}
	raw, err := json.Marshal(recipe)
	if err != nil || len(raw) > MaxNativeBuildBytes {
		return Resource{}, "", errors.New("native build resource exceeds bound")
	}
	sum := sha256.Sum256(raw)
	return NewResource(NativeBuildResourceID, NativeBuildResourceType, "application/json", raw), NativeBuildReferencePrefix + hex.EncodeToString(sum[:]), nil
}

func decodeNativeBuildResource(r Resource, ref string) (NativeBuildRecipe, error) {
	var recipe NativeBuildRecipe
	if r.ID != NativeBuildResourceID || r.Type != NativeBuildResourceType || r.MediaType != "application/json" || len(r.Content) > MaxNativeBuildBytes {
		return recipe, errors.New("native build recipe resource missing or invalid")
	}
	d := json.NewDecoder(bytes.NewReader(r.Content))
	d.DisallowUnknownFields()
	if d.Decode(&recipe) != nil || d.Decode(new(any)) != io.EOF {
		return recipe, errors.New("invalid native build recipe JSON")
	}
	canonical, expected, err := NativeBuildResource(recipe)
	if err != nil {
		return recipe, err
	}
	if expected != ref || !bytes.Equal(canonical.Content, r.Content) || !bytes.Equal(canonical.SHA256, r.SHA256) {
		return recipe, errors.New("native build recipe identity mismatch")
	}
	return recipe, nil
}

func (d *Document) NativeBuildRecipe() (NativeBuildRecipe, error) {
	if d.App == nil || d.App.Native == nil || !IsNativeBuildReference(d.App.Native.Image) {
		return NativeBuildRecipe{}, errors.New("native build package required")
	}
	resources, err := validateResources(d.Resources)
	if err != nil {
		return NativeBuildRecipe{}, err
	}
	return decodeNativeBuildResource(resources[NativeBuildResourceID], d.App.Native.Image)
}
