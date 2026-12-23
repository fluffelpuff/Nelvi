package sandbox

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func apkTestMember(t *testing.T, name string, b []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	tr := tar.NewWriter(z)
	if e := tr.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: int64(len(b)), Typeflag: tar.TypeReg}); e != nil {
		t.Fatal(e)
	}
	if _, e := tr.Write(b); e != nil {
		t.Fatal(e)
	}
	if e := tr.Close(); e != nil {
		t.Fatal(e)
	}
	if e := z.Close(); e != nil {
		t.Fatal(e)
	}
	return out.Bytes()
}
func apkTestSign(t *testing.T, key *rsa.PrivateKey, name string, member []byte) []byte {
	t.Helper()
	h := sha1.Sum(member)
	sig, e := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA1, h[:])
	if e != nil {
		t.Fatal(e)
	}
	return append(apkTestMember(t, ".SIGN.RSA."+name, sig), member...)
}
func TestAPKVerifiedSnapshot(t *testing.T) {
	root := cacheFixture(t)
	ctx := context.Background()
	key, e := rsa.GenerateKey(rand.Reader, 2048)
	if e != nil {
		t.Fatal(e)
	}
	other, e := rsa.GenerateKey(rand.Reader, 2048)
	if e != nil {
		t.Fatal(e)
	}
	keyName := "alpine-devel@lists.alpinelinux.org-12345678.rsa.pub"
	store := func(b []byte) string {
		t.Helper()
		id := fmt.Sprintf("%x", sha256.Sum256(b))
		if e := cacheAPKBlob(ctx, root, id, bytes.NewReader(b), 1<<20); e != nil {
			t.Fatal(e)
		}
		return id
	}
	pub := pem.EncodeToMemory(&pem.Block{Type: "RSA PUBLIC KEY", Bytes: x509.MarshalPKCS1PublicKey(&key.PublicKey)})
	p := planFixture()
	p.Packages = p.Packages[:1]
	p.RequestedPackages = []string{p.Packages[0].Name}
	p.Repositories[0].Keys = []APKKey{{keyName, store(pub)}}
	pkg := p.Packages[0]
	data := apkTestMember(t, "usr/bin/example", []byte("fixture only"))
	meta := fmt.Sprintf("pkgname = %s\npkgver = %s\narch = %s\ndatahash = %x\n", pkg.Name, pkg.Version, p.Architecture, sha256.Sum256(data))
	control := apkTestMember(t, ".PKGINFO", []byte(meta))
	raw := append(apkTestSign(t, key, keyName, control), data...)
	p.Packages[0].Digest = store(raw)
	indexText := func(check string, size int) []byte {
		return []byte(fmt.Sprintf("C:%s\nP:%s\nV:%s\nA:%s\nS:%d\nI:8192\n\n", check, pkg.Name, pkg.Version, p.Architecture, size))
	}
	h := sha1.Sum(control)
	check := "Q1" + base64.StdEncoding.EncodeToString(h[:])
	if e := CheckAPKArchiveSelection(raw, pkg, p.Architecture, check, int64(len(raw))); e != nil {
		t.Fatal("lab rejected the valid signed-index identity", e)
	}
	badCheck := "Q1" + base64.StdEncoding.EncodeToString(make([]byte, 20))
	for _, tc := range []struct {
		arch, checksum string
		size           int64
		want           error
	}{
		{"noarch", check, int64(len(raw)), ErrAPKIndexRecordMissing},
		{p.Architecture, badCheck, int64(len(raw)), ErrAPKIndexChecksum},
		{p.Architecture, check, int64(len(raw)) + 1, ErrAPKIndexSize},
	} {
		if e := CheckAPKArchiveSelection(raw, pkg, tc.arch, tc.checksum, tc.size); !errors.Is(e, tc.want) {
			t.Fatalf("selection mismatch: got %v want %v", e, tc.want)
		}
	}
	for _, tc := range []struct {
		entries map[string]apkIndexEntry
		want    error
	}{
		{map[string]apkIndexEntry{}, ErrAPKIndexRecordMissing},
		{map[string]apkIndexEntry{pkg.Name + "\x00" + pkg.Version + "\x00" + p.Architecture: {name: pkg.Name, version: pkg.Version, arch: p.Architecture, checksum: badCheck, size: int64(len(raw))}}, ErrAPKIndexChecksum},
		{map[string]apkIndexEntry{pkg.Name + "\x00" + pkg.Version + "\x00" + p.Architecture: {name: pkg.Name, version: pkg.Version, arch: p.Architecture, checksum: check, size: int64(len(raw)) + 1}}, ErrAPKIndexSize},
	} {
		e := apkVerifyPackage(raw, map[string]*rsa.PublicKey{keyName: &key.PublicKey}, tc.entries, pkg, p.Architecture, nil)
		codes := apkDiagnosticCodes(e)
		if !errors.Is(e, tc.want) || !slices.Contains(codes, "P4_PACKAGE_NOT_IN_SIGNED_INDEX") || !slices.Contains(codes, tc.want.Error()) {
			t.Fatalf("manager mismatch: %v codes=%v want=%v", e, codes, tc.want)
		}
	}
	idx := apkTestMember(t, "APKINDEX", indexText(check, len(raw)))
	p.Repositories[0].IndexDigest = store(apkTestSign(t, key, keyName, idx))
	trust := apkTrust{p.ArtifactDigest, p.RuntimeBaseDigest, p.App, p.Architecture, p.Distribution, map[string][]APKKey{"main": append([]APKKey(nil), p.Repositories[0].Keys...)}}
	if e := verifyAPKSnapshot(ctx, root, p, trust, 1<<20); e != nil {
		t.Fatal(e)
	}
	if e := verifyAPKSnapshot(ctx, root, p, trust, 1); e == nil {
		t.Fatal("budget ignored")
	}
	wrong := trust
	wrong.artifact = strings.Repeat("b", 64)
	if e := verifyAPKSnapshot(ctx, root, p, wrong, 1<<20); e == nil {
		t.Fatal("wrong artifact accepted")
	}
	wrong = trust
	wrong.keys = map[string][]APKKey{"main": {{keyName, strings.Repeat("b", 64)}}}
	if e := verifyAPKSnapshot(ctx, root, p, wrong, 1<<20); e == nil {
		t.Fatal("unapproved key accepted")
	}
	originalIndex := p.Repositories[0].IndexDigest
	originalPackage := p.Packages[0].Digest
	p.Repositories[0].IndexDigest = store(apkTestSign(t, other, keyName, idx))
	if e := verifyAPKSnapshot(ctx, root, p, trust, 1<<20); e == nil {
		t.Fatal("wrong index signature accepted")
	}
	p.Repositories[0].IndexDigest = store(apkTestSign(t, key, keyName, apkTestMember(t, "APKINDEX", indexText("Q1"+base64.StdEncoding.EncodeToString(make([]byte, 20)), len(raw)))))
	if e := verifyAPKSnapshot(ctx, root, p, trust, 1<<20); e == nil {
		t.Fatal("wrong index membership accepted")
	}
	p.Repositories[0].IndexDigest = originalIndex
	modified := append([]byte(nil), raw...)
	modified[len(modified)-1] ^= 1
	p.Packages[0].Digest = store(modified)
	if e := verifyAPKSnapshot(ctx, root, p, trust, 1<<20); e == nil {
		t.Fatal("changed data accepted")
	}
	p.Packages[0].Digest = store(append(apkTestSign(t, other, keyName, control), data...))
	if e := verifyAPKSnapshot(ctx, root, p, trust, 1<<20); e == nil {
		t.Fatal("wrong package signature accepted")
	}
	p.Packages[0].Digest = originalPackage
	snapshot := p
	snapshot.Packages = nil
	resolved, entries, e := prepareAPKResolution(ctx, root, "session-"+strings.Repeat("e", 24), snapshot, trust, 1<<20)
	if e != nil || len(entries["main"]) != 1 || !strings.HasSuffix(strings.Join(resolved.resolveArgs, " "), "fetch --recursive --url --simulate alpine-baselayout-data bash busybox busybox-binsh dbus font-dejavu fontconfig libvpx musl opus pulseaudio pulseaudio-utils sway wayvnc") {
		t.Fatal("signed snapshot resolution preparation", e)
	}
	if staged, e := os.ReadDir(filepath.Join(resolved.directory, "input", "repos", "main", p.Architecture)); e != nil || len(staged) != 1 || staged[0].Name() != "APKINDEX.tar.gz" {
		t.Fatal("unexpected archive in resolution stage", e)
	}
	job := "session-" + strings.Repeat("d", 24)
	if _, e := verifyAndStageAPKInputs(ctx, root, job, p, wrong, 1<<20); e == nil {
		t.Fatal("untrusted staging accepted")
	}
	prepared, e := prepareAPKInstall(ctx, root, job, p, trust, 1<<20)
	if e != nil {
		t.Fatal("verified staging failed or untrusted attempt created job", e)
	}
	if entry := prepared.expected[pkg.Name]; !entry.hasInstalledSize || entry.installedSize != 8192 {
		t.Fatal("signed installed size lost in verified preparation")
	}
	installed := fmt.Sprintf("C:%s\nP:%s\nV:%s\nA:%s\n", check, pkg.Name, pkg.Version, p.Architecture)
	if e = prepared.validateInstalled(ctx, strings.NewReader(installed), 4096); e != nil {
		t.Fatal("verified installed set rejected", e)
	}
	if e = prepared.validateInstalled(ctx, strings.NewReader(strings.Replace(installed, check, "Q1invalid", 1)), 4096); e == nil {
		t.Fatal("mismatched installed checksum accepted")
	}
	// Lost acknowledgement: verify the exact immutable publication and signed
	// installed inventory without creating another worker or modifying it.
	r := fixture()
	r.App = p.App
	r.Revision, e = p.RevisionID()
	if e != nil {
		t.Fatal(e)
	}
	source := filepath.Join(root, "replay-source")
	if e = os.MkdirAll(filepath.Join(source, "lib/apk/db"), 0755); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(source, "lib/apk/db/installed"), []byte(installed), 0644); e != nil {
		t.Fatal(e)
	}
	testAPKLaunchRoot(t, source)
	if e = filepath.WalkDir(source, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(path, int(r.Mapping.Base), int(r.Mapping.Base))
	}); e != nil {
		t.Fatal(e)
	}
	budget := apkWorkspaceBudget{Bytes: 4096, Inodes: 32}
	publication, e := publishAPKTree(ctx, root, r, source, budget, p, func() error { return nil })
	if e != nil {
		t.Fatal(e)
	}
	dest, e := apkRevisionDir(root, r, false)
	if e != nil {
		t.Fatal(e)
	}
	got, e := replayAPKPublication(ctx, root, dest, r, p, trust, 1<<20, 4096, budget)
	if e != nil || got != publication {
		t.Fatal(got, e)
	}
	if _, e = replayAPKPublication(ctx, root, dest, r, p, wrong, 1<<20, 4096, budget); e == nil {
		t.Fatal("untrusted replay accepted")
	}
	if _, e = replayAPKPublication(ctx, root, dest, r, p, trust, 1<<20, 4096, apkWorkspaceBudget{Bytes: 8192, Inodes: 32}); e == nil {
		t.Fatal("changed replay budget accepted")
	}
	if _, e = replayAPKPublication(ctx, root, dest, r, p, trust, 1<<20, 1, budget); e == nil {
		t.Fatal("changed replay DB budget accepted")
	}
	if e = os.WriteFile(filepath.Join(dest, "rootfs/lib/apk/db/installed"), []byte("tampered"), 0444); e != nil {
		t.Fatal(e)
	}
	if _, e = replayAPKPublication(ctx, root, dest, r, p, trust, 1<<20, 4096, budget); e == nil {
		t.Fatal("tampered replay accepted")
	}
	p.Packages[0].Version = "2-r0"
	if e := verifyAPKSnapshot(ctx, root, p, trust, 1<<20); e == nil {
		t.Fatal("wrong version accepted")
	}
}

// Alpine's busybox-binsh is built noarch, but apk index --rewrite-arch
// records it under the repository CPU architecture. Exercise the same signed
// bytes through cache admission, resolver, manager and installed-state checks.
func TestAPKRewrittenNoarchIndex(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyName := "alpine.rsa.pub"
	keys := map[string]*rsa.PublicKey{keyName: &key.PublicKey}
	pkg := APKPackage{Name: "busybox-binsh", Version: "1.37.0-r20", Repository: "main"}
	data := apkTestMember(t, "fixture", []byte("architecture independent"))
	archive := func(arch string) ([]byte, string) {
		control := apkTestMember(t, ".PKGINFO", []byte(fmt.Sprintf("pkgname = %s\npkgver = %s\narch = %s\ndatahash = %x\n", pkg.Name, pkg.Version, arch, sha256.Sum256(data))))
		sum := sha1.Sum(control)
		return append(apkTestSign(t, key, keyName, control), data...), "Q1" + base64.StdEncoding.EncodeToString(sum[:])
	}
	for _, target := range []string{"aarch64", "x86_64"} {
		t.Run(target, func(t *testing.T) {
			raw, check := archive("noarch")
			record := func(arch, checksum string, size int64) string {
				return fmt.Sprintf("C:%s\nP:%s\nV:%s\nA:%s\nS:%d\n\n", checksum, pkg.Name, pkg.Version, arch, size)
			}
			index := func(records string) map[string]apkIndexEntry {
				out, e := apkVerifiedIndex(apkTestSign(t, key, keyName, apkTestMember(t, "APKINDEX", []byte(records))), keys)
				if e != nil {
					t.Fatal(e)
				}
				return out
			}
			for _, indexArch := range []string{target, "noarch"} {
				entries := index(record(indexArch, check, int64(len(raw))))
				p := planFixture()
				p.Architecture = target
				p.Packages = nil
				p.RequestedPackages = []string{pkg.Name}
				extra := testRuntimeSelectionEntries(entries, target, p.RequestedPackages)
				selection, e := parseAPKSelection(strings.NewReader("/install/input/repos/main/"+target+"/"+pkg.Name+"-"+pkg.Version+".apk\n"+extra), p, map[string]map[string]apkIndexEntry{"main": entries}, 1<<20)
				if e != nil || len(selection.Packages) != 13 {
					t.Fatal(selection, e)
				}
				s := selection.Packages[3]
				if e = CheckAPKArchiveSelection(raw, pkg, s.Architecture, s.Checksum, s.Size); e != nil {
					t.Fatal("cache", e)
				}
				var expected apkIndexEntry
				if e = apkVerifyPackage(raw, keys, entries, pkg, target, func(v apkIndexEntry) { expected = v }); e != nil {
					t.Fatal("manager", e)
				}
				if expected.arch != indexArch || expected.archiveArch != "noarch" {
					t.Fatal(expected)
				}
				installed := apkInstallPreparation{revision: strings.Repeat("a", 64), expected: map[string]apkIndexEntry{pkg.Name: expected}}
				for _, installedArch := range []string{indexArch, "noarch"} {
					db := fmt.Sprintf("C:%s\nP:%s\nV:%s\nA:%s\n", check, pkg.Name, pkg.Version, installedArch)
					if e = installed.validateInstalled(context.Background(), strings.NewReader(db), 4096); e != nil {
						t.Fatal("installed", e)
					}
				}
				wrongDB := fmt.Sprintf("C:%s\nP:%s\nV:%s\nA:armv7\n", check, pkg.Name, pkg.Version)
				if installed.validateInstalled(context.Background(), strings.NewReader(wrongDB), 4096) == nil {
					t.Fatal("foreign installed arch accepted")
				}
			}
			// Do not infer identity from the filename, relax the signature or allow
			// a CPU-specific archive to masquerade as an architecture-neutral one.
			badCheck := "Q1" + base64.StdEncoding.EncodeToString(make([]byte, 20))
			for _, tc := range []struct {
				records string
				want    error
			}{
				{record(target, badCheck, int64(len(raw))), ErrAPKIndexChecksum},
				{record(target, check, int64(len(raw))+1), ErrAPKIndexSize},
				{record("armv7", check, int64(len(raw))), ErrAPKIndexRecordMissing},
				{record(target, check, int64(len(raw))) + record("noarch", check, int64(len(raw))), ErrAPKIndexRecordMissing},
			} {
				if e := apkVerifyPackage(raw, keys, index(tc.records), pkg, target, nil); !errors.Is(e, tc.want) {
					t.Fatalf("got %v want %v", e, tc.want)
				}
			}
			specific, specificCheck := archive(target)
			if e := CheckAPKArchiveSelection(specific, pkg, "noarch", specificCheck, int64(len(specific))); !errors.Is(e, ErrAPKIndexRecordMissing) {
				t.Fatal("inverse cache match", e)
			}
			if e := apkVerifyPackage(specific, keys, index(record("noarch", specificCheck, int64(len(specific)))), pkg, target, nil); !errors.Is(e, ErrAPKIndexRecordMissing) {
				t.Fatal("inverse manager match", e)
			}
			foreign, foreignCheck := archive("armv7")
			if e := CheckAPKArchiveSelection(foreign, pkg, target, foreignCheck, int64(len(foreign))); !errors.Is(e, ErrAPKIndexRecordMissing) {
				t.Fatal("foreign cache arch", e)
			}
			if e := apkVerifyPackage(foreign, keys, index(record(target, foreignCheck, int64(len(foreign)))), pkg, target, nil); e == nil {
				t.Fatal("foreign archive accepted")
			}
			if e := apkVerifyPackage(raw, map[string]*rsa.PublicKey{}, index(record(target, check, int64(len(raw)))), pkg, target, nil); e == nil {
				t.Fatal("untrusted signature accepted")
			}
			tampered := append([]byte(nil), raw...)
			tampered[len(tampered)-1] ^= 1
			if e := CheckAPKArchiveSelection(tampered, pkg, target, check, int64(len(raw))); e == nil {
				t.Fatal("tampered payload accepted by cache")
			}
			if e := apkVerifyPackage(tampered, keys, index(record(target, check, int64(len(raw)))), pkg, target, nil); e == nil {
				t.Fatal("tampered payload accepted by manager")
			}
		})
	}
}
