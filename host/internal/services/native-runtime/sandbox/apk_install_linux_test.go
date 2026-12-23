package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAPKNativeCommands(t *testing.T) {
	verify, initDB, solve, install, err := apkNativeCommands(planFixture())
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{verify, initDB, solve, install} {
		joined := strings.Join(args, " ")
		for _, required := range []string{"--no-network", "--keys-dir /etc/apk/keys"} {
			if !strings.Contains(joined, required) {
				t.Fatal(joined)
			}
		}
		for _, forbidden := range []string{"--allow-untrusted", "--no-scripts", "https://"} {
			if strings.Contains(joined, forbidden) {
				t.Fatal(joined)
			}
		}
	}
	// All archives are verified, but only the signed and fixed runtime roots are passed to
	// the solver and installer. Dependencies must be selected by apk itself.
	for _, name := range []string{"busybox-1.37.0-r20.apk", "musl-1.2.5-r13.apk"} {
		if !strings.Contains(strings.Join(verify, " "), name) {
			t.Fatal("missing verification", name)
		}
	}
	for _, args := range [][]string{solve, install} {
		if slices.Contains(args, "--initdb") {
			t.Fatal("database creation mixed with solver or installer", args)
		}
		if !slices.Equal(args[len(args)-13:], []string{"alpine-baselayout-data", "bash", "busybox", "busybox-binsh", "dbus", "font-dejavu", "fontconfig", "libvpx", "opus", "pulseaudio", "pulseaudio-utils", "sway", "wayvnc"}) || strings.Contains(strings.Join(args, " "), ".apk") || strings.Contains(strings.Join(args, " "), "musl") {
			t.Fatal("dependency forced into world", args)
		}
	}
	if !strings.Contains(strings.Join(verify, " "), " verify ") || solve[0] != "--simulate" || strings.Contains(strings.Join(install, " "), "--simulate") {
		t.Fatal("wrong stage arguments")
	}
	if !slices.Equal(initDB, append(apkOfflinePrefix("aarch64"), "--initdb", "add")) || !slices.Equal(solve, append([]string{"--simulate"}, install...)) {
		t.Fatal("database init must be a separate offline transaction without packages", initDB, solve)
	}
}

func TestAPKEmptyDatabaseRejectsMissingForeignAndNonemptyState(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("mapped owner fixture requires root")
	}
	root := t.TempDir()
	mapping := Mapping{Base: 65536}
	for _, name := range []string{"", "etc", "etc/apk", "lib", "lib/apk", "lib/apk/db"} {
		path := filepath.Join(root, name)
		if name != "" {
			if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chown(path, int(mapping.Base), int(mapping.Base)); err != nil {
			t.Fatal(err)
		}
	}
	if err := validateAPKEmptyDatabase(root, mapping); err == nil {
		t.Fatal("missing database accepted")
	}
	world, installed := filepath.Join(root, "etc/apk/world"), filepath.Join(root, "lib/apk/db/installed")
	for _, p := range []string{world, installed} {
		if err := os.WriteFile(p, []byte("\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(p, int(mapping.Base), int(mapping.Base)); err != nil {
			t.Fatal(err)
		}
	}
	if err := validateAPKEmptyDatabase(root, mapping); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"busybox\n", strings.Repeat(" ", 4097)} {
		if err := os.WriteFile(world, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		if err := validateAPKEmptyDatabase(root, mapping); err == nil {
			t.Fatal("nonempty or oversized world accepted")
		}
	}
	if err := os.WriteFile(world, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(world, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := validateAPKEmptyDatabase(root, mapping); err == nil {
		t.Fatal("foreign owner accepted")
	}
	if err := os.Chown(world, int(mapping.Base), int(mapping.Base)); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(world, world+"-hardlink"); err != nil {
		t.Fatal(err)
	}
	if err := validateAPKEmptyDatabase(root, mapping); err == nil {
		t.Fatal("hardlink accepted")
	}
	if err := os.Remove(world + "-hardlink"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(installed); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(world, installed); err != nil {
		t.Fatal(err)
	}
	if err := validateAPKEmptyDatabase(root, mapping); err == nil {
		t.Fatal("symlink accepted")
	}
}

func installedFixture() (apkInstallPreparation, string) {
	p := apkInstallPreparation{revision: strings.Repeat("a", 64), expected: map[string]apkIndexEntry{
		"busybox": {name: "busybox", version: "1.37.0-r20", arch: "aarch64", checksum: "Q1busybox"},
		"example": {name: "example", version: "1-r0", arch: "noarch", checksum: "Q1example"},
	}}
	return p, "C:Q1busybox\nP:busybox\nV:1.37.0-r20\nA:aarch64\nF:bin\nR:busybox\n\nC:Q1example\nP:example\nV:1-r0\nA:noarch\n"
}
func TestAPKInstalledExactSet(t *testing.T) {
	p, valid := installedFixture()
	ctx := context.Background()
	if err := p.validateInstalled(ctx, strings.NewReader(valid), int64(len(valid))); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"missing":         strings.Split(valid, "\n\n")[0],
		"extra":           valid + "\nC:Q1evil\nP:evil\nV:1-r0\nA:noarch\n",
		"wrong version":   strings.Replace(valid, "1-r0", "2-r0", 1),
		"wrong arch":      strings.Replace(valid, "noarch", "aarch64", 1),
		"wrong checksum":  strings.Replace(valid, "Q1example", "Q1evil", 1),
		"duplicate":       valid + "\n" + valid,
		"duplicate field": strings.Replace(valid, "P:busybox", "P:busybox\nP:busybox", 1),
		"missing field":   strings.Replace(valid, "A:noarch\n", "", 1),
		"malformed":       valid + "bad line\n",
	} {
		t.Run(name, func(t *testing.T) {
			if p.validateInstalled(ctx, strings.NewReader(bad), 4096) == nil {
				t.Fatal("accepted")
			}
		})
	}
	if p.validateInstalled(ctx, strings.NewReader(valid), int64(len(valid)-1)) == nil {
		t.Fatal("budget ignored")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if p.validateInstalled(canceled, strings.NewReader(valid), 4096) == nil {
		t.Fatal("cancellation ignored")
	}
}
func TestAPKInstalledRootNoSymlinks(t *testing.T) {
	p, valid := installedFixture()
	p.directory = cacheFixture(t)
	db := filepath.Join(p.directory, "rootfs/lib/apk/db")
	if err := os.MkdirAll(db, 0700); err != nil {
		t.Fatal(err)
	}
	installed := filepath.Join(db, "installed")
	if err := os.WriteFile(installed, []byte(valid), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := p.validateInstalledRoot(ctx, 4096); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(p.directory, "other")
	if err := os.Link(installed, other); err != nil {
		t.Fatal(err)
	}
	if p.validateInstalledRoot(ctx, 4096) == nil {
		t.Fatal("hardlink accepted")
	}
	if err := os.Remove(installed); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, installed); err != nil {
		t.Fatal(err)
	}
	if p.validateInstalledRoot(ctx, 4096) == nil {
		t.Fatal("symlink accepted")
	}
	if err := os.Rename(db, db+"-other"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(db+"-other", db); err != nil {
		t.Fatal(err)
	}
	if p.validateInstalledRoot(ctx, 4096) == nil {
		t.Fatal("directory symlink accepted")
	}
}

func TestAPKBaseDataPreparationAndAudioGroup(t *testing.T) {
	p := apkInstallPreparation{installArgs: []string{"original"}, expected: map[string]apkIndexEntry{}}
	if _, err := p.baseDataPreparation("aarch64"); err == nil {
		t.Fatal("unverified base accepted")
	}
	p.expected[apkBaseDataPackage] = apkIndexEntry{name: apkBaseDataPackage}
	base, err := p.baseDataPreparation("aarch64")
	if err != nil || !slices.Equal(base.installArgs, append(apkOfflinePrefix("aarch64"), "add", apkBaseDataPackage)) || p.installArgs[0] != "original" {
		t.Fatal(base, err)
	}
	if _, err = p.baseDataPreparation("invalid"); err == nil {
		t.Fatal("invalid architecture accepted")
	}
	if os.Geteuid() != 0 {
		t.Skip("mapped owner fixture requires root")
	}
	root := t.TempDir()
	mapping := Mapping{Base: 65536}
	for _, name := range []string{"etc", "etc/apk", "etc/apk/keys"} {
		path := filepath.Join(root, name)
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(path, int(mapping.Base), int(mapping.Base)); err != nil {
			t.Fatal(err)
		}
	}
	group := filepath.Join(root, "etc/group")
	if validateAPKBaseAudioGroup(root, mapping) == nil {
		t.Fatal("missing group accepted")
	}
	for _, tc := range []struct {
		body  string
		valid bool
	}{{"root:x:0:\naudio:x:29:\n", true}, {"root:x:0:\n", false}, {"audio:x:0:\n", false}, {"audio:x:65536:\n", false}, {"audio:x:29:\naudio:x:30:\n", false}, {"audio:x:bad:\n", false}} {
		if err := os.WriteFile(group, []byte(tc.body), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(group, int(mapping.Base), int(mapping.Base)); err != nil {
			t.Fatal(err)
		}
		if (validateAPKBaseAudioGroup(root, mapping) == nil) != tc.valid {
			t.Fatalf("unexpected result: %q", tc.body)
		}
	}
	if err := os.Remove(group); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/group", group); err != nil {
		t.Fatal(err)
	}
	if validateAPKBaseAudioGroup(root, mapping) == nil {
		t.Fatal("host symlink accepted")
	}
}
