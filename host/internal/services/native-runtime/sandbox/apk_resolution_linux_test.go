//go:build linux

package sandbox

import (
	"strings"
	"testing"
)

func TestAPKResolutionSelection(t *testing.T) {
	p := planFixture()
	p.Packages = nil
	indexes := map[string]map[string]apkIndexEntry{"main": {"busybox": {name: "busybox", version: "1.37.0-r20", arch: "aarch64", size: 20}, "musl": {name: "musl", version: "1.2.5-r13", arch: "aarch64", size: 30}}}
	prefix := "/install/input/repos/main/aarch64/"
	a, b := prefix+"busybox-1.37.0-r20.apk\n", prefix+"musl-1.2.5-r13.apk\n"
	extra := testRuntimeSelectionEntries(indexes["main"], p.Architecture, p.RequestedPackages)
	got, e := parseAPKSelection(strings.NewReader("file://"+b+a+extra), p, indexes, 62)
	id, err := p.snapshotID()
	if e != nil || err != nil || len(got.Packages) != 14 || got.Packages[0].Name != "alpine-baselayout-data" || got.Snapshot != id {
		t.Fatal(got, e, err)
	}
	for _, tc := range []struct {
		out    string
		budget int64
	}{{b + extra, 100}, {a + a + extra, 100}, {a + b + extra, 61}, {a + b, 100}, {a + extra + "https://evil.invalid/musl.apk\n", 100}, {strings.Replace(a, "main/", "other/", 1) + extra, 100}, {a + extra + "/untrusted\n", 100}} {
		if _, e := parseAPKSelection(strings.NewReader(tc.out), p, indexes, tc.budget); e == nil {
			t.Fatal("accepted invalid selection", tc)
		}
	}
}
func TestAPKResolutionRequestIdentity(t *testing.T) {
	p := providerInstallFixture(t)
	id := p.Revision
	p.Revision = ""
	got, e := p.resolvedRevisionID()
	if e != nil || got != id {
		t.Fatal(got, e)
	}
	if _, _, _, e = p.validatePlan(false); e == nil {
		t.Fatal("resolved packages accepted as snapshot")
	}
	p.Plan.Packages = nil
	r, _, _, e := p.validatePlan(false)
	if e != nil || r.Revision == id {
		t.Fatal(r, e)
	}
	snapshot, e := p.Plan.snapshotID()
	if e != nil || snapshot != r.Revision {
		t.Fatal(snapshot, e)
	}
	p.Revision = id
	if _, _, _, e = p.validatePlan(false); e == nil {
		t.Fatal("published ID accepted for resolution")
	}
}

func testRuntimeSelectionEntries(entries map[string]apkIndexEntry, arch string, requested []string) string {
	var out string
	for _, name := range apkRuntimeRoots(requested) {
		found := false
		for _, e := range entries {
			if e.name == name {
				found = true
				break
			}
		}
		if found {
			continue
		}
		entries[name] = apkIndexEntry{name: name, version: "1-r0", arch: arch, size: 1}
		out += "/install/input/repos/main/" + arch + "/" + name + "-1-r0.apk\n"
	}
	return out
}
