package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestAPKWorkspaceBudget(t *testing.T) {
	page := uint64(os.Getpagesize())
	mapping := Mapping{Base: 65536}
	opts, err := (apkWorkspaceBudget{Bytes: page*2 + 1, Inodes: 16}).options(mapping)
	if err != nil || !strings.Contains(opts, "nr_inodes=16,mode=0700,uid=65536,gid=65536") || !strings.HasPrefix(opts, "size=") {
		t.Fatalf("%q %v", opts, err)
	}
	for _, b := range []apkWorkspaceBudget{{0, 16}, {page - 1, 16}, {page, 0}, {1 << 63, 16}, {page, 1 << 63}} {
		if _, err := b.options(mapping); err == nil {
			t.Fatalf("accepted %+v", b)
		}
	}
	if _, err := (apkWorkspaceBudget{page, 1}).options(Mapping{}); err == nil {
		t.Fatal("accepted invalid mapping")
	}
	b := apkWorkspaceBudget{page * 2, 16}
	fs := syscall.Statfs_t{Type: tmpfsMagic, Bsize: int64(page), Blocks: 2, Files: 16}
	if err := checkAPKWorkspaceCapacity(fs, b); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []syscall.Statfs_t{{Type: 1, Bsize: int64(page), Blocks: 2, Files: 16}, {Type: tmpfsMagic, Bsize: int64(page), Blocks: 3, Files: 16}, {Type: tmpfsMagic, Bsize: int64(page), Blocks: 2, Files: 17}, {Type: tmpfsMagic, Bsize: int64(page), Blocks: 2, Files: 0}} {
		if checkAPKWorkspaceCapacity(bad, b) == nil {
			t.Fatal("accepted invalid capacity")
		}
	}
}

func TestAPKWorkspaceMountEvidence(t *testing.T) {
	stage := "/var/lib/nelvi/native/cache/apk-staging/session-0123456789abcdef01234567"
	target := stage + "/rootfs"
	line := "42 1 0:42 / " + target + " rw,nosuid,nodev - tmpfs tmpfs rw,size=8192k\n"
	if id, err := apkWorkspaceMount(line, stage, target); err != nil || id != "42" {
		t.Fatalf("%s %v", id, err)
	}
	if id, err := apkWorkspaceMount("", stage, target); err != nil || id != "" {
		t.Fatal("empty mount table rejected")
	}
	for _, bad := range []string{line + line, strings.Replace(line, target, stage, 1), strings.Replace(line, "rw,nosuid,nodev", "rw", 1), strings.Replace(line, " - tmpfs", " shared:1 - tmpfs", 1), strings.Replace(line, "- tmpfs tmpfs", "- ext4 /dev/vda", 1), line + strings.Replace(line, target, target+"/etc", 1)} {
		if _, err := apkWorkspaceMount(bad, stage, target); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

func TestAPKWorkspaceRejectsUnsafeStage(t *testing.T) {
	root := cacheFixture(t)
	stage := filepath.Join(root, "cache", "apk-staging", "session-0123456789abcdef01234567")
	if err := os.MkdirAll(filepath.Join(stage, "rootfs"), 0700); err != nil {
		t.Fatal(err)
	}
	p, _ := installedFixture()
	p.directory = stage
	b := apkWorkspaceBudget{uint64(os.Getpagesize()), 16}
	mapping := Mapping{Base: 65536}
	if err := os.WriteFile(filepath.Join(stage, "rootfs", "existing"), []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := mountAPKWorkspace(root, p, mapping, b); err == nil || err.Error() != "P4_WORKSPACE_NOT_EMPTY" {
		t.Fatalf("unexpected %v", err)
	}
	if raw, err := os.ReadFile(filepath.Join(stage, "rootfs", "existing")); err != nil || string(raw) != "preserve" {
		t.Fatal("existing data changed")
	}
	p.directory = filepath.Join(root, "other")
	if _, err := mountAPKWorkspace(root, p, mapping, b); err == nil {
		t.Fatal("accepted foreign stage")
	}
}

func TestAPKWorkspaceParent(t *testing.T) {
	root := "/var/lib/nelvi/native"
	stage := root + "/cache/apk-staging/session-0123456789abcdef01234567"
	line := "42 1 254:1 /data " + root + " rw - ext4 /dev/vda1 rw\n"
	if err := checkAPKWorkspaceParent(line, root, stage); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", line + line, strings.Replace(line, " - ext4", " shared:1 - ext4", 1), line + strings.Replace(line, root, root+"/cache", 1)} {
		if checkAPKWorkspaceParent(bad, root, stage) == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}
