package nar

import (
	"strings"
	"testing"
)

func nativeTestDocument() *Document {
	d := NewDocument(FormatApp, "org.example.native", "1.0.0", "Native")
	d.Permissions = []string{"org.example.native.launch", "nelvi.runtime.use"}
	d.App = &AppSpec{Type: AppTypeNativeLinux, Native: &NativeAppSpec{Image: "registry.example/native/firefox@sha256:" + strings.Repeat("a", 64), CPUMilli: 1000, MemoryMiB: 1024, PIDs: 256, Network: "public-internet", Persistence: "user-profile"}, LaunchPermission: d.Permissions[0], Targets: []string{"workspace"}, Windows: []WindowDefinition{{ID: "main", Title: "Native", Initial: true}}}
	return d
}
func TestNativeAppRoundTrip(t *testing.T) {
	d := nativeTestDocument()
	raw, err := Encode(d)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.App.Type != AppTypeNativeLinux || decoded.App.Native == nil || *decoded.App.Native != *d.App.Native || decoded.App.Windows[0].UI != "" {
		t.Fatalf("unexpected app: %#v", decoded.App)
	}
}
func TestNativeAppRejectsInvalidContracts(t *testing.T) {
	cases := map[string]func(*Document){
		"tag":                              func(d *Document) { d.App.Native.Image = "registry.example/firefox:latest" },
		"flags":                            func(d *Document) { d.App.Native.Image = "--privileged" },
		"short digest":                     func(d *Document) { d.App.Native.Image = "registry.example/firefox@sha256:abcd" },
		"network":                          func(d *Document) { d.App.Native.Network = "host" },
		"persistence":                      func(d *Document) { d.App.Native.Persistence = "/etc" },
		"resources":                        func(d *Document) { d.App.Native.MemoryMiB = 1025 },
		"undeclared permission":            func(d *Document) { d.Permissions = d.Permissions[:1] },
		"guest":                            func(d *Document) { d.App.GuestAccess = true },
		"compose":                          func(d *Document) { d.App.Targets = []string{"compose"} },
		"no target":                        func(d *Document) { d.App.Targets = nil },
		"no declaration":                   func(d *Document) { d.App.Native = nil },
		"unknown type":                     func(d *Document) { d.App.Type = "other" },
		"native declaration on a Nexa app": func(d *Document) { d.App.Type = "" },
		"ui":                               func(d *Document) { d.App.Windows[0].UI = "ui" },
		"UI resource": func(d *Document) {
			d.Resources = []Resource{NewResource("ui", "nexa", "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
		},
		"binary resource": func(d *Document) {
			d.Resources = []Resource{NewResource("binary", "binary", "application/octet-stream", []byte("binary"))}
		},
		"invalid icon": func(d *Document) {
			d.Resources = []Resource{NewResource("icon", "image", "image/png", []byte("not png"))}
		},
		"invalid locale": func(d *Document) {
			d.Resources = []Resource{NewResource("locale.en-us", "locale", "application/json", []byte("[]"))}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			d := nativeTestDocument()
			mutate(d)
			if err := d.Validate(); err == nil {
				t.Fatal("invalid native app accepted")
			}
		})
	}
}
func TestNativeAppUnknownDockerOption(t *testing.T) {
	m := nativeAppMap(*nativeTestDocument().App.Native)
	m["privileged"] = true
	if _, err := nativeAppFromMap(m, nil); err == nil {
		t.Fatal("unknown Docker option accepted")
	}
}

func TestNativeImageIDCanonicalRoundTrip(t *testing.T) {
	d := nativeTestDocument()
	d.App.Native.ImageID = "sha256:" + strings.Repeat("d", 64)
	raw, err := Encode(d)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(raw)
	if err != nil || decoded.App.Native.ImageID != d.App.Native.ImageID {
		t.Fatal("image identity not preserved", err)
	}
	d.App.Native.ImageID = "sha256:bad"
	if _, err = Encode(d); err == nil {
		t.Fatal("invalid image identity accepted")
	}
}
