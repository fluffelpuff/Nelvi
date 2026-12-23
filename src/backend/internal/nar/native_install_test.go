package nar

import (
	"crypto/ed25519"
	"crypto/rand"
	"reflect"
	"testing"
)

func nativeInstallTestDocument() *Document {
	d := nativeTestDocument()
	d.App.Native.Image = ""
	d.App.NativeInstall = &NativeInstallSpec{BaseContract: NativeRuntimeContractV2, Distribution: "alpine:3.22", Repositories: []string{"main", "community"}, Packages: []string{"firefox", "sway", "wayvnc"}, Launcher: []string{"/usr/bin/firefox"}}
	return d
}
func TestNativeInstallSignedRoundTrip(t *testing.T) {
	d := nativeInstallTestDocument()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err = Sign(d, key, "test"); err != nil {
		t.Fatal(err)
	}
	raw, err := Encode(d)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.App.NativeInstall, d.App.NativeInstall) {
		t.Fatal("manifest mismatch")
	}
	if err = Verify(got); err != nil {
		t.Fatal(err)
	}
	if got.App.Native.Validate() == nil {
		t.Fatal("v2 accepted by v1 validator")
	}
	got.App.NativeInstall.Packages[0] = "busybox"
	if Verify(got) == nil {
		t.Fatal("mutated package request signature accepted")
	}
}
func TestNativeInstallRejectsInvalidContracts(t *testing.T) {
	cases := map[string]func(*Document){
		"v1":            func(d *Document) { d.App.NativeInstall.BaseContract = NativeRuntimeContractV1 },
		"debian":        func(d *Document) { d.App.NativeInstall.Distribution = "debian:trixie" },
		"url":           func(d *Document) { d.App.NativeInstall.Repositories = []string{"https://example.org"} },
		"duplicate":     func(d *Document) { d.App.NativeInstall.Packages = []string{"firefox", "firefox"} },
		"option":        func(d *Document) { d.App.NativeInstall.Packages = []string{"--allow-untrusted"} },
		"constraint":    func(d *Document) { d.App.NativeInstall.Packages = []string{"firefox<1"} },
		"host launcher": func(d *Document) { d.App.NativeInstall.Launcher = []string{"/host/bin/firefox"} },
		"traversal":     func(d *Document) { d.App.NativeInstall.Launcher = []string{"/usr/bin/../firefox"} },
		"mixed":         func(d *Document) { d.App.Native.Image = nativeTestDocument().App.Native.Image },
		"missing":       func(d *Document) { d.App.NativeInstall = nil },
		"guest":         func(d *Document) { d.App.GuestAccess = true },
		"resource":      func(d *Document) { d.App.Native.PIDs = 257 },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			d := nativeInstallTestDocument()
			change(d)
			if _, err := Encode(d); err == nil {
				t.Fatal("invalid contract accepted")
			}
		})
	}
	m := nativeInstallMap(*nativeInstallTestDocument().App.NativeInstall)
	m["privileged"] = true
	if _, err := nativeInstallFromMap(m); err == nil {
		t.Fatal("unknown field accepted")
	}
}

func TestNativeInstallWithoutCPUOrRAMMetadata(t *testing.T) {
	d := nativeInstallTestDocument()
	d.App.Native.CPUMilli, d.App.Native.MemoryMiB = 0, 0
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err = Sign(d, key, "test"); err != nil {
		t.Fatal(err)
	}
	raw, err := Encode(d)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err = Verify(decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.App.Native.CPUMilli != 0 || decoded.App.Native.MemoryMiB != 0 {
		t.Fatal("unexpected CPU/RAM metadata")
	}
}
