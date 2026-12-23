package sandbox

import (
	"errors"
	"sort"
)

const apkBaseDataPackage = "alpine-baselayout-data"

// Every v2 provider session is graphical. These roots are owned by this runtime
// release, not by the signed app or its repository authority. The original signed
// RequestedPackages and Launcher remain byte-for-byte independent of this union.
func apkRuntimeRoots(requested []string) []string {
	// The PulseAudio package post-install joins the local audio group. The
	// signed Alpine base data supplies the standard account database; it must
	// be in the same resolved, verified offline transaction (not the host).
	names := map[string]bool{apkBaseDataPackage: true, "bash": true, "busybox": true, "busybox-binsh": true, "dbus": true, "font-dejavu": true, "fontconfig": true, "libvpx": true, "opus": true, "pulseaudio": true, "pulseaudio-utils": true, "sway": true, "wayvnc": true}
	for _, name := range requested {
		names[name] = true
	}
	out := make([]string, 0, len(names))
	for name := range names {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// RequireAPKRuntimeClosure checks the release-owned graphical dependencies without changing the signed roots.
func RequireAPKRuntimeClosure(p APKRevisionPlan) error {
	names := make(map[string]bool, len(p.Packages))
	for _, pkg := range p.Packages {
		names[pkg.Name] = true
	}
	for _, name := range apkRuntimeRoots(p.RequestedPackages) {
		if !names[name] {
			return errors.New("P4_RUNTIME_PACKAGE_MISSING")
		}
	}
	return nil
}
