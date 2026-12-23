package nar

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"regexp"
)

const AppTypeNativeLinux = "native-linux"

// NativeAppSpec is a declaration, never a Docker launch configuration.
// The controller must independently enforce its own limits and image policy.
type NativeAppSpec struct {
	Image       string `json:"image,omitempty"`
	ImageID     string `json:"imageId,omitempty"`
	CPUMilli    uint64 `json:"cpuMilli"`
	MemoryMiB   uint64 `json:"memoryMiB"`
	PIDs        uint64 `json:"pids"`
	Network     string `json:"network"`
	Persistence string `json:"persistence"`
}

// Only canonical repository names with a SHA-256 digest or signed recipe IDs; no tags, flags, URLs,
// credentials or host paths. Registry allowlisting is a separate deployment gate.
var nativeImageIDPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

var nativeImagePattern = regexp.MustCompile(`^[a-z0-9]+(?:[.-][a-z0-9]+)*(?::[0-9]{1,5})?/[a-z0-9]+(?:[._-][a-z0-9]+)*(?:/[a-z0-9]+(?:[._-][a-z0-9]+)*)*@sha256:[0-9a-f]{64}$`)

func (n NativeAppSpec) Validate() error {
	if len(n.Image) > 512 || (!nativeImagePattern.MatchString(n.Image) && !IsNativeBuildReference(n.Image)) {
		return errors.New("native image requires registry/repository@sha256 digest or canonical build reference")
	}
	if n.ImageID != "" && !nativeImageIDPattern.MatchString(n.ImageID) {
		return errors.New("native imageId requires SHA-256 config digest")
	}
	if n.CPUMilli < 1 || n.CPUMilli > 1000 || n.MemoryMiB < 1 || n.MemoryMiB > 1024 {
		return errors.New("invalid legacy image resource metadata")
	}
	return n.validateResources()
}

func (n NativeAppSpec) validateResources() error {
	if n.PIDs < 1 || n.PIDs > 256 {
		return errors.New("native task request exceeds development runtime limits")
	}
	if n.Network != "none" && n.Network != "public-internet" {
		return errors.New("invalid native network requirement")
	}
	if n.Persistence != "none" && n.Persistence != "user-profile" {
		return errors.New("invalid native persistence requirement")
	}
	return nil
}

func validateNativeApp(app AppSpec, resources map[string]Resource) error {
	if app.Native == nil {
		return errors.New("native-linux app requires native declaration")
	}
	if app.NativeInstall != nil {
		if err := app.Native.ValidateInstall(*app.NativeInstall); err != nil {
			return err
		}
	} else if err := app.Native.Validate(); err != nil {
		return err
	}
	if app.GuestAccess || len(app.Targets) != 1 || app.Targets[0] != "workspace" || app.LaunchPermission == "" {
		return errors.New("native app requires workspace-only target and launch permission")
	}
	if len(app.Windows) != 1 || !app.Windows[0].Initial {
		return errors.New("native app requires one initial window")
	}
	if len(app.FileAssociations)+len(app.ServiceDependencies)+len(app.OAuthIntegrations)+len(app.Workers)+len(app.Schedules)+len(app.WorkerSubscriptions) > 0 || app.PickFileOnLaunch {
		return errors.New("native app cannot declare unrelated execution contracts")
	}
	if IsNativeBuildReference(app.Native.Image) {
		if app.Native.ImageID != "" {
			return errors.New("native build package cannot declare an output image ID")
		}
		if _, err := decodeNativeBuildResource(resources[NativeBuildResourceID], app.Native.Image); err != nil {
			return err
		}
	}
	for _, r := range resources {
		switch r.Type {
		case NativeBuildResourceType:
			if !IsNativeBuildReference(app.Native.Image) || r.ID != NativeBuildResourceID {
				return errors.New("unexpected native build resource")
			}
		case "locale", "localemeta":
			var v map[string]string
			if r.MediaType != "application/json" || len(r.Content) > 256*1024 || json.Unmarshal(r.Content, &v) != nil || len(v) == 0 {
				return fmt.Errorf("invalid native locale %s", r.ID)
			}
		case "image":
			if r.ID != "icon" || r.MediaType != "image/png" || len(r.Content) > 256*1024 {
				return errors.New("native app permits only one bounded PNG icon")
			}
			cfg, err := png.DecodeConfig(bytes.NewReader(r.Content))
			if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 512 || cfg.Height > 512 {
				return errors.New("invalid native PNG icon")
			}
			if _, err = png.Decode(bytes.NewReader(r.Content)); err != nil {
				return errors.New("invalid native PNG icon content")
			}
		default:
			return fmt.Errorf("native app resource type %q forbidden", r.Type)
		}
	}
	return nil
}

func nativeAppMap(n NativeAppSpec) map[string]any {
	out := map[string]any{"cpuMilli": n.CPUMilli, "memoryMiB": n.MemoryMiB, "pids": n.PIDs, "network": n.Network, "persistence": n.Persistence}
	if n.Image != "" {
		out["image"] = n.Image
	}
	if n.ImageID != "" {
		out["imageId"] = n.ImageID
	}
	return out
}
func nativeAppFromMap(m map[string]any, install *NativeInstallSpec) (NativeAppSpec, error) {
	fields := []string{"cpuMilli", "memoryMiB", "pids", "network", "persistence"}
	required := []string{"pids", "network", "persistence"}
	if install == nil {
		required = append(required, "cpuMilli", "memoryMiB")
	}
	if install == nil {
		required = append(required, "image")
	}
	if err := keys(m, append(append([]string(nil), fields...), "imageId", "image"), required); err != nil {
		return NativeAppSpec{}, err
	}
	var n NativeAppSpec
	var err error
	if n.Image, err = text(m, "image", install == nil); err != nil {
		return n, err
	}
	if n.ImageID, err = text(m, "imageId", false); err != nil {
		return n, err
	}
	if n.CPUMilli, err = unsigned(m, "cpuMilli", false); err != nil {
		return n, err
	}
	if n.MemoryMiB, err = unsigned(m, "memoryMiB", false); err != nil {
		return n, err
	}
	if n.PIDs, err = unsigned(m, "pids", true); err != nil {
		return n, err
	}
	if n.Network, err = text(m, "network", true); err != nil {
		return n, err
	}
	if n.Persistence, err = text(m, "persistence", true); err != nil {
		return n, err
	}
	if install != nil {
		return n, n.ValidateInstall(*install)
	}
	return n, n.Validate()
}
