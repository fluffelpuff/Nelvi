package sandbox

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
)

func TestAPKInstallFileCapabilityScope(t *testing.T) {
	r, p, w := workerFixture(t)
	p.resolveArgs = []string{"--version"}
	for _, args := range [][]string{p.resolveArgs, p.verifyArgs, p.initArgs, p.solveArgs, p.installArgs} {
		phase := apkWorkerPhase(p, args)
		t.Run(phase, func(t *testing.T) {
			raw, err := apkWorkerConfig(r, p, w, args, "254:0")
			if err != nil {
				t.Fatal(err)
			}
			spec, err := directAPKInitSpec(r, raw)
			if err != nil {
				t.Fatal(err)
			}
			mask := directWorkerCaps
			if phase == "install" {
				mask = directAPKInstallCaps
			}
			if got := apkWorkerCapabilityMask(spec.Args); got != mask {
				t.Fatalf("phase %s: %x != %x", phase, got, mask)
			}
			var doc map[string]any
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			caps := doc["process"].(map[string]any)["capabilities"].(map[string]any)
			for _, key := range []string{"bounding", "effective", "permitted"} {
				var names []string
				for _, item := range caps[key].([]any) {
					names = append(names, item.(string))
				}
				if !reflect.DeepEqual(names, apkWorkerCapabilityNames(mask)) {
					t.Fatal(key, names)
				}
			}
			// Mutating the wire evidence must fail independently of the argv.
			caps["bounding"] = []string{"CAP_SYS_ADMIN"}
			bad, _ := json.Marshal(doc)
			if _, err = directAPKInitSpec(r, bad); err == nil {
				t.Fatal("altered capability evidence accepted")
			}
		})
	}
	for _, name := range ManagerCapabilities() {
		if name == "SETFCAP" {
			t.Fatal("manager authority broadened")
		}
	}
	for _, argv := range [][]string{{"/bin/sh", "-c", "apk add sway"}, {"/sbin/apk", "add", "sway"}, append(append([]string{"/sbin/apk"}, apkOfflinePrefix("aarch64")...), "add", "--allow-untrusted")} {
		if apkWorkerCapabilityMask(argv) != directWorkerCaps {
			t.Fatalf("noncanonical command gained SETFCAP: %q", argv)
		}
	}
	// The platform probe uses the same canonical add but an empty world.
	if apkWorkerCapabilityMask(append(append([]string{"/sbin/apk"}, apkOfflinePrefix("aarch64")...), "add")) != directAPKInstallCaps {
		t.Fatal("platform probe differs")
	}
}

func apkTestFileCap(mapping Mapping) []byte {
	b := make([]byte, 24)
	binary.LittleEndian.PutUint32(b, 0x03000001)
	binary.LittleEndian.PutUint32(b[4:], 1<<23)
	binary.LittleEndian.PutUint32(b[20:], mapping.Base)
	return b
}

func TestAPKStagingFileCapabilityFormat(t *testing.T) {
	mapping := fixture().Mapping
	good := apkTestFileCap(mapping)
	if !validAPKStagingFileCapability(good, mapping) {
		t.Fatal("valid mapped capability rejected")
	}
	for _, mutate := range []func([]byte) []byte{
		func(b []byte) []byte { return b[:20] },
		func(b []byte) []byte { binary.LittleEndian.PutUint32(b, 0x03000002); return b },
		func(b []byte) []byte { binary.LittleEndian.PutUint32(b[20:], 0); return b },
		func(b []byte) []byte { binary.LittleEndian.PutUint32(b[20:], mapping.Base+1); return b },
	} {
		if validAPKStagingFileCapability(mutate(append([]byte(nil), good...)), mapping) {
			t.Fatal("invalid capability accepted")
		}
	}
}

func requireAPKFileCap(t *testing.T, path string, value []byte) {
	t.Helper()
	if err := syscall.Setxattr(path, apkCapabilityXattr, value, 0); err != nil {
		if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EOPNOTSUPP) {
			t.Skipf("real namespaced xattrs unavailable: %v", err)
		}
		t.Fatal(err)
	}
}

func TestAPKPublicationNormalizesRealMappedFileCapability(t *testing.T) {
	root, source, r, budget := publicationFixture(t)
	file := filepath.Join(source, "bin", "app")
	if err := os.Chmod(file, 0755|os.ModeSetuid|os.ModeSetgid); err != nil {
		t.Fatal(err)
	}
	requireAPKFileCap(t, file, apkTestFileCap(r.Mapping))
	if noAPKXattrs(file) == nil {
		t.Fatal("source attribute missing")
	}
	if err := apkStagingXattrs(file, 0755, r.Mapping); err != nil {
		t.Fatal(err)
	}
	if _, err := publishAPKTree(context.Background(), root, r, source, budget, planFixture(), func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	dest, err := apkRevisionDir(root, r, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"app", "alias"} {
		path := filepath.Join(dest, "rootfs", "bin", name)
		if st, err := os.Lstat(path); err != nil || st.Mode() != 0555 {
			t.Fatal("published file retained privilege bits", st, err)
		}
		if err := noAPKXattrs(path); err != nil {
			t.Fatal("published file retained xattr", err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != "app-content" {
			t.Fatal(string(got), err)
		}
	}
	if err := verifyAPKPublishedTree(context.Background(), dest, r.Revision); err != nil {
		t.Fatal(err)
	}
	// Published integrity must reject even the exact mapped attribute allowed
	// to exist on disposable staging; no exception on the execution root.
	requireAPKFileCap(t, filepath.Join(dest, "rootfs", "bin", "app"), apkTestFileCap(r.Mapping))
	if verifyAPKPublishedTree(context.Background(), dest, r.Revision) == nil {
		t.Fatal("published privilege metadata accepted")
	}
}

func TestAPKPublicationRejectsOtherAndForeignXattrs(t *testing.T) {
	for _, variant := range []string{"user", "mixed", "foreign"} {
		t.Run(variant, func(t *testing.T) {
			root, source, r, budget := publicationFixture(t)
			file := filepath.Join(source, "bin", "app")
			if err := os.Chmod(file, 0755|os.ModeSetuid|os.ModeSetgid); err != nil {
				t.Fatal(err)
			}
			if variant == "mixed" || variant == "foreign" {
				cap := apkTestFileCap(r.Mapping)
				if variant == "foreign" {
					binary.LittleEndian.PutUint32(cap[20:], r.Mapping.Base+65536)
				}
				requireAPKFileCap(t, file, cap)
			}
			if variant != "foreign" {
				if err := syscall.Setxattr(file, "user.unapproved", []byte("no"), 0); err != nil {
					t.Fatal(err)
				}
			}
			_, err := publishAPKTree(context.Background(), root, r, source, budget, planFixture(), func() error { t.Error("unexpected commit"); return nil })
			if err == nil || !strings.Contains(err.Error(), "P4_ROOT_EXTENDED_METADATA") {
				t.Fatal(err)
			}
		})
	}
}
