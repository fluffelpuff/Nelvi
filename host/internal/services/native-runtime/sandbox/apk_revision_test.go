package sandbox

import (
	"strings"
	"testing"
)

func planFixture() APKRevisionPlan {
	h := strings.Repeat("a", 64)
	return APKRevisionPlan{App: "firefox", ArtifactDigest: h, Architecture: "aarch64", Distribution: "alpine:3.22", RuntimeBaseDigest: h, RequestedPackages: []string{"busybox"}, Launcher: []string{"/usr/bin/firefox"}, Repositories: []APKRepository{{ID: "main", IndexDigest: h, Keys: []APKKey{{Name: "alpine.rsa.pub", Digest: h}}}}, Packages: []APKPackage{{Name: "musl", Version: "1.2.5-r13", Repository: "main", Digest: h}, {Name: "busybox", Version: "1.37.0-r20", Repository: "main", Digest: h}}}
}
func TestAPKRevisionIdentity(t *testing.T) {
	p := planFixture()
	id, e := p.RevisionID()
	if e != nil {
		t.Fatal(e)
	}
	p.Packages[0], p.Packages[1] = p.Packages[1], p.Packages[0]
	same, e := p.RevisionID()
	if e != nil || same != id || p.Packages[0].Name != "busybox" {
		t.Fatal("unstable or mutated plan", e)
	}
	for _, change := range []func(*APKRevisionPlan){func(p *APKRevisionPlan) { p.ArtifactDigest = strings.Repeat("b", 64) }, func(p *APKRevisionPlan) { p.RuntimeBaseDigest = strings.Repeat("b", 64) }, func(p *APKRevisionPlan) { p.Architecture = "x86_64" }, func(p *APKRevisionPlan) { p.Repositories[0].IndexDigest = strings.Repeat("b", 64) }, func(p *APKRevisionPlan) { p.Repositories[0].Keys[0].Digest = strings.Repeat("b", 64) }, func(p *APKRevisionPlan) { p.Packages[0].Digest = strings.Repeat("b", 64) }} {
		p := planFixture()
		change(&p)
		got, e := p.RevisionID()
		if e != nil || got == id {
			t.Fatal("unbound identity", e)
		}
	}
}
func TestAPKRejectsInvalidResolution(t *testing.T) {
	for _, change := range []func(*APKRevisionPlan){func(p *APKRevisionPlan) { p.ArtifactDigest = "bad" }, func(p *APKRevisionPlan) { p.Distribution = "latest" }, func(p *APKRevisionPlan) { p.Repositories[0].ID = "../main" }, func(p *APKRevisionPlan) { p.Repositories[0].Keys[0].Name = "../bad.rsa.pub" }, func(p *APKRevisionPlan) { p.Packages[0].Name = "--allow-untrusted" }, func(p *APKRevisionPlan) { p.Packages[0].Version = "../../bad" }, func(p *APKRevisionPlan) { p.Packages[0].Repository = "other" }, func(p *APKRevisionPlan) { p.Packages = append(p.Packages, p.Packages[0]) }} {
		p := planFixture()
		change(&p)
		if _, e := p.RevisionID(); e == nil {
			t.Fatal("invalid plan accepted")
		}
	}
}
func TestAPKOfflineArguments(t *testing.T) {
	args, e := planFixture().OfflineAPKArgs()
	if e != nil {
		t.Fatal(e)
	}
	joined := strings.Join(args, " ")
	for _, part := range []string{"--root /install/rootfs", "--keys-dir /etc/apk/keys", "--repositories-file /install/input/repositories", "--no-network", "add alpine-baselayout-data bash busybox busybox-binsh dbus font-dejavu fontconfig libvpx opus pulseaudio pulseaudio-utils sway wayvnc"} {
		if !strings.Contains(joined, part) {
			t.Fatal("missing " + part)
		}
	}
	for _, part := range []string{"--allow-untrusted", "--no-scripts", "https://", ".apk", "musl", "--initdb"} {
		if strings.Contains(joined, part) {
			t.Fatal("unsafe argument " + part)
		}
	}
}

func TestAPKRevisionBindsSignedRootSet(t *testing.T) {
	p := planFixture()
	a, err := p.RevisionID()
	if err != nil {
		t.Fatal(err)
	}
	p.RequestedPackages = []string{"busybox", "musl"}
	b, err := p.RevisionID()
	if err != nil || a == b {
		t.Fatal("root set not bound", err)
	}
	p.RequestedPackages = []string{"musl", "busybox"}
	c, err := p.RevisionID()
	if err != nil || b != c || p.RequestedPackages[0] != "musl" {
		t.Fatal("noncanonical root order", err)
	}
	for _, roots := range [][]string{nil, {"missing"}, {"busybox", "busybox"}, {"--allow-untrusted"}, {"busybox-"}} {
		p.RequestedPackages = roots
		if _, err := p.RevisionID(); err == nil {
			t.Fatal("invalid roots accepted", roots)
		}
	}
}

func TestAPKRevisionBindsOrderedLauncher(t *testing.T) {
	p := planFixture()
	a, err := p.RevisionID()
	if err != nil {
		t.Fatal(err)
	}
	p.Launcher = []string{"/usr/bin/firefox", "--new-window", "about:blank"}
	b, err := p.RevisionID()
	if err != nil || a == b {
		t.Fatal("launcher not bound", err)
	}
	p.Launcher[1], p.Launcher[2] = p.Launcher[2], p.Launcher[1]
	c, err := p.RevisionID()
	if err != nil || c == b {
		t.Fatal("argument order not bound", err)
	}
	for _, launcher := range [][]string{nil, {"/bin/sh"}, {"/usr/bin/firefox", "a\x00b"}} {
		p.Launcher = launcher
		if _, err := p.RevisionID(); err == nil {
			t.Fatal("invalid launcher accepted")
		}
	}
}

func TestAPKRuntimeRoots(t *testing.T) {
	p := planFixture()
	p.RequestedPackages = []string{"firefox", "sway"}
	want := "alpine-baselayout-data bash busybox busybox-binsh dbus firefox font-dejavu fontconfig libvpx opus pulseaudio pulseaudio-utils sway wayvnc"
	if got := strings.Join(apkRuntimeRoots(p.RequestedPackages), " "); got != want {
		t.Fatal(got)
	}
	if strings.Join(p.RequestedPackages, " ") != "firefox sway" {
		t.Fatal("signed roots mutated")
	}
	if RequireAPKRuntimeClosure(p) == nil {
		t.Fatal("incomplete closure accepted")
	}
	p.Packages = nil
	for _, name := range apkRuntimeRoots(p.RequestedPackages) {
		p.Packages = append(p.Packages, APKPackage{Name: name})
	}
	if err := RequireAPKRuntimeClosure(p); err != nil {
		t.Fatal(err)
	}
	for i := range p.Packages {
		incomplete := p
		incomplete.Packages = append(append([]APKPackage(nil), p.Packages[:i]...), p.Packages[i+1:]...)
		if RequireAPKRuntimeClosure(incomplete) == nil {
			t.Fatal("missing root accepted", p.Packages[i].Name)
		}
	}
}
