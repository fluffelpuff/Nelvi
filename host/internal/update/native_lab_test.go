//go:build nelvi_native_lab

package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"nelvi.host/internal/services/native-runtime/sandbox"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLabRejectsWrongIndexArchiveOnCacheHit(t *testing.T) {
	member := func(name string, data []byte) []byte {
		t.Helper()
		var b bytes.Buffer
		gz := gzip.NewWriter(&b)
		tw := tar.NewWriter(gz)
		if e := tw.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: int64(len(data))}); e != nil {
			t.Fatal(e)
		}
		if _, e := tw.Write(data); e != nil {
			t.Fatal(e)
		}
		if e := tw.Close(); e != nil {
			t.Fatal(e)
		}
		if e := gz.Close(); e != nil {
			t.Fatal(e)
		}
		return b.Bytes()
	}
	// This deliberately unsigned synthetic archive proves only cache admission;
	// the Linux manager still independently requires a trusted signature.
	data := member("bin/example", []byte("fixture"))
	control := member(".PKGINFO", []byte(fmt.Sprintf("pkgname = firefox\npkgver = 1-r0\narch = noarch\ndatahash = %x\n", sha256.Sum256(data))))
	raw := append(append(member(".SIGN.RSA.fixture.rsa.pub", []byte("fixture")), control...), data...)
	l := nativeLab{dir: t.TempDir()}
	id, n, e := l.cacheBlob(bytes.NewReader(raw), 1<<20, int64(len(raw)))
	if e != nil {
		t.Fatal(e)
	}
	h := sha1.Sum(control)
	v := labSelected{Repository: "community", Name: "firefox", Version: "1-r0", Architecture: "aarch64", Checksum: "Q1" + base64.StdEncoding.EncodeToString(h[:]), Size: n}
	if e = l.checkSelectedBlob(id, v); e != nil {
		t.Fatal(e)
	}
	// Same name, version and byte length, but an older signed index checksum.
	v.Checksum = "Q1" + base64.StdEncoding.EncodeToString(make([]byte, 20))
	if e = l.checkSelectedBlob(id, v); !errors.Is(e, sandbox.ErrAPKIndexChecksum) {
		t.Fatalf("stale archive accepted: %v", e)
	}
}

func TestLabIdentityTranslation(t *testing.T) {
	l := nativeLab{owner: "native-lab-owner", instance: "example", daemon: "daemon"}
	labels := map[string]string{labLabel: l.owner, labParentLabel: l.instance, labDaemonLabel: labDigest([]byte(l.daemon)), "org.nelvi.instance": l.owner, "org.nelvi.component": labRuntimeRole}
	raw, _ := json.Marshal([]any{map[string]any{"Config": map[string]any{"Labels": labels}, "HostConfig": map[string]any{"Privileged": true}}})
	out, e := l.policyEvidence(string(raw), labRuntimeRole, "native-runtime-system", false)
	if e != nil || !strings.Contains(out, `"org.nelvi.component":"native-runtime-system"`) || !strings.Contains(out, `"Privileged":true`) {
		t.Fatalf("policy evidence %s %v", out, e)
	}
	for _, key := range []string{labLabel, labParentLabel, labDaemonLabel, "org.nelvi.instance", "org.nelvi.component"} {
		prior := labels[key]
		labels[key] = "foreign"
		raw, _ := json.Marshal([]any{map[string]any{"Config": map[string]any{"Labels": labels}}})
		if _, e = l.policyEvidence(string(raw), labRuntimeRole, "native-runtime-system", false); e == nil {
			t.Fatalf("foreign %s accepted", key)
		}
		labels[key] = prior
	}
}
func TestLabBlobIntegrity(t *testing.T) {
	l := nativeLab{dir: t.TempDir()}
	id, n, e := l.cacheBlob(strings.NewReader("fixture"), 64, 7)
	if e != nil || n != 7 || id != labDigest([]byte("fixture")) {
		t.Fatalf("cache %s %d %v", id, n, e)
	}
	f, _, e := l.blob(id)
	if e != nil {
		t.Fatal(e)
	}
	f.Close()
	if e = os.WriteFile(filepath.Join(l.dir, "blobs", id), []byte("changed"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, _, e = l.blob(id); e == nil {
		t.Fatal("tampering accepted")
	}
	if _, _, e = l.cacheBlob(strings.NewReader("too long"), 3, 0); e == nil {
		t.Fatal("bound not enforced")
	}
}
func TestLabSelection(t *testing.T) {
	p := labInstallRequest{Architecture: "aarch64", MaxInput: 10, Plan: sandbox.APKRevisionPlan{RequestedPackages: []string{"firefox"}}}
	s := labSelection{Snapshot: strings.Repeat("a", 64), Packages: []labSelected{{Repository: "community", Name: "firefox", Version: "1-r0", Architecture: "aarch64", Checksum: "Q1" + base64.StdEncoding.EncodeToString(make([]byte, 20)), Size: 9}}}
	if e := validateLabSelection(p, s); e != nil {
		t.Fatal(e)
	}
	for _, mutate := range []func(*labSelected){func(v *labSelected) { v.Name = "../firefox" }, func(v *labSelected) { v.Architecture = "x86_64" }, func(v *labSelected) { v.Repository = "other" }, func(v *labSelected) { v.Size = 11 }, func(v *labSelected) { v.Checksum = "bad" }} {
		v := s.Packages[0]
		mutate(&v)
		bad := s
		bad.Packages = []labSelected{v}
		if validateLabSelection(p, bad) == nil {
			t.Fatalf("bad selection accepted: %+v", v)
		}
	}
}

func TestLabStartupExitIsNotGraphicsTimeout(t *testing.T) {
	var o labObservation
	o.Status.Phase = "starting"
	if e := labStartupFailure(o); e != nil {
		t.Fatal(e)
	}
	o.Status.Phase = "stopping"
	o.Status.Exit = &struct{ Code, Signal int }{Code: 127}
	o.Status.Reason = "process-exited"
	if e := labStartupFailure(o); e == nil || !strings.Contains(e.Error(), "127") {
		t.Fatal("actual exit not reported", e)
	}
	o.Status.Exit = nil
	o.Status.Phase = "recovery-required"
	o.Status.Reason = "runtime-evidence-unverified"
	if e := labStartupFailure(o); e == nil {
		t.Fatal("recovery required hidden by timeout")
	}
}

func TestLabReceiptSurvivesManagerRebuild(t *testing.T) {
	root := t.TempDir()
	l := nativeLab{root: root, dir: t.TempDir(), arch: "arm64"}
	manifest := []byte(`{"id":"org.example.native-firefox"}`)
	mf := filepath.Join(root, "ndk/internal/llmkit/content/examples/native-firefox-v2/app.json")
	if e := os.MkdirAll(filepath.Dir(mf), 0755); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(mf, manifest, 0644); e != nil {
		t.Fatal(e)
	}
	if _, e := l.installed(); !errors.Is(e, os.ErrNotExist) {
		t.Fatalf("missing receipt: %v", e)
	}
	h := strings.Repeat("a", 64)
	artifact := labDigest(manifest)
	plan := sandbox.APKRevisionPlan{App: labApp, ArtifactDigest: artifact, Architecture: "aarch64", Distribution: "alpine:3.22", RuntimeBaseDigest: h, RequestedPackages: []string{"firefox"}, Launcher: []string{"/usr/bin/firefox"}, Repositories: []sandbox.APKRepository{{ID: "main", IndexDigest: h, Keys: []sandbox.APKKey{{Name: "alpine.rsa.pub", Digest: h}}}}, Packages: []sandbox.APKPackage{{Name: "firefox", Version: "1-r0", Repository: "main", Digest: h}}}
	revision, e := plan.RevisionID()
	if e != nil {
		t.Fatal(e)
	}
	r := labInstallReceipt{Image: "sha256:" + h, Fixture: artifact, Request: labInstallRequest{Plan: plan, App: labApp, Artifact: artifact, Base: h, Revision: revision}, Publication: labPublication{Version: 1, Revision: revision, RootDigest: h}}
	if e = l.writeJSON("firefox-install.json", r); e != nil {
		t.Fatal(e)
	}
	if _, e = l.installed(); !errors.Is(e, errLabRuntimeDependencies) {
		t.Fatalf("missing font dependencies must trigger installation: %v", e)
	}
	for _, name := range []string{"alpine-baselayout-data", "bash", "busybox", "busybox-binsh", "dbus", "font-dejavu", "fontconfig", "libvpx", "opus", "pulseaudio", "pulseaudio-utils", "sway", "wayvnc"} {
		plan.Packages = append(plan.Packages, sandbox.APKPackage{Name: name, Version: "1-r0", Repository: "main", Digest: h})
	}
	revision, e = plan.RevisionID()
	if e != nil {
		t.Fatal(e)
	}
	r.Request.Plan = plan
	r.Request.Revision = revision
	r.Publication.Revision = revision
	if e = l.writeJSON("firefox-install.json", r); e != nil {
		t.Fatal(e)
	}
	if _, e = l.installed(); e != nil {
		t.Fatal("original publication provenance must remain valid", e)
	}
	l.arch = "amd64"
	if _, e = l.installed(); e == nil {
		t.Fatal("wrong architecture accepted")
	}
	l.arch = "arm64"
	if e = os.WriteFile(mf, []byte("changed"), 0644); e != nil {
		t.Fatal(e)
	}
	if _, e = l.installed(); e == nil {
		t.Fatal("changed manifest accepted")
	}
	if e = os.WriteFile(mf, manifest, 0644); e != nil {
		t.Fatal(e)
	}
	r.Image = "sha256:" + strings.Repeat("b", 64)
	if e = l.writeJSON("firefox-install.json", r); e != nil {
		t.Fatal(e)
	}
	if _, e = l.installed(); e == nil {
		t.Fatal("invalid original image provenance accepted")
	}
	limits := labAppLimits()
	if limits != (sandbox.Limits{}) {
		t.Fatal(limits)
	}
}

func TestLabResizeRejectsInvalidGeometry(t *testing.T) {
	l := nativeLab{}
	id := "session-" + strings.Repeat("a", 24)
	for _, arg := range []string{"", "../../other:960:600", id + ":319:600", id + ":3841:600", id + ":960:239", id + ":960:2161", id + ":960:600:extra", id + ":960;exec:600"} {
		if err := l.resizeFirefox(arg); err == nil {
			t.Fatalf("invalid resize accepted: %s", arg)
		}
	}
}

func TestLabFirefoxStopTargets(t *testing.T) {
	for _, arg := range []string{"firefox", "firefox-ngs"} {
		if !labFirefoxStopTarget(arg) {
			t.Fatalf("rejected stop target %q", arg)
		}
	}
	for _, arg := range []string{"", "other", "firefox-ngs/other", "../firefox"} {
		if labFirefoxStopTarget(arg) {
			t.Fatalf("accepted foreign target %q", arg)
		}
	}
}
