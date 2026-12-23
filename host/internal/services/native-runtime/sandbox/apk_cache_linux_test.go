package sandbox

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func cacheFixture(t *testing.T) string {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("manager-owned cache requires root")
	}
	root := t.TempDir()
	if e := os.Mkdir(filepath.Join(root, "cache"), 0700); e != nil {
		t.Fatal(e)
	}
	return root
}
func hashAPK(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
func TestAPKCacheIntegrity(t *testing.T) {
	root := cacheFixture(t)
	ctx := context.Background()
	id := hashAPK("test bytes")
	if e := cacheAPKBlob(ctx, root, id, strings.NewReader("bad"), 100); e == nil {
		t.Fatal("wrong digest accepted")
	}
	if e := cacheAPKBlob(ctx, root, id, strings.NewReader("test bytes"), 2); e == nil {
		t.Fatal("oversized accepted")
	}
	if e := cacheAPKBlob(ctx, root, id, strings.NewReader("test bytes"), 100); e != nil {
		t.Fatal(e)
	}
	if e := cacheAPKBlob(ctx, root, id, strings.NewReader("unused"), 100); e != nil {
		t.Fatal(e)
	}
	dir, e := apkCacheDir(root)
	if e != nil {
		t.Fatal(e)
	}
	p := filepath.Join(dir, id)
	if e = os.WriteFile(p, []byte("tamper"), 0400); e != nil {
		t.Fatal(e)
	}
	if e = cacheAPKBlob(ctx, root, id, strings.NewReader("test bytes"), 100); e == nil {
		t.Fatal("corruption adopted")
	}
	b, _ := os.ReadFile(p)
	if string(b) != "tamper" {
		t.Fatal("corruption overwritten")
	}
	other := hashAPK("other")
	if e = os.Symlink(p, filepath.Join(dir, other)); e != nil {
		t.Fatal(e)
	}
	if e = cacheAPKBlob(ctx, root, other, strings.NewReader("other"), 100); e == nil {
		t.Fatal("symlink accepted")
	}
}
func TestAPKStageExactInputs(t *testing.T) {
	root := cacheFixture(t)
	ctx := context.Background()
	p := planFixture()
	cache := func(s string) string {
		t.Helper()
		id := hashAPK(s)
		if e := cacheAPKBlob(ctx, root, id, strings.NewReader(s), 100); e != nil {
			t.Fatal(e)
		}
		return id
	}
	p.Repositories[0].IndexDigest = cache("index")
	p.Repositories[0].Keys[0].Digest = cache("key")
	p.Packages[0].Digest = cache("musl")
	p.Packages[1].Digest = cache("busybox")
	job := "session-" + strings.Repeat("a", 24)
	dir, e := stageAPKInputs(ctx, root, job, p, 100)
	if e != nil {
		t.Fatal(e)
	}
	for path, want := range map[string]string{"input/repos/main/aarch64/APKINDEX.tar.gz": "index", "input/keys/alpine.rsa.pub": "key", "input/repository-keys/main/alpine.rsa.pub": "key", "input/repos/main/aarch64/musl-1.2.5-r13.apk": "musl", "input/repos/main/aarch64/busybox-1.37.0-r20.apk": "busybox", "input/repositories": "/install/input/repos/main\n"} {
		b, e := os.ReadFile(filepath.Join(dir, path))
		if e != nil || string(b) != want {
			t.Fatal(path, e)
		}
	}
	if _, e = stageAPKInputs(ctx, root, job, p, 100); e == nil {
		t.Fatal("existing job adopted")
	}
	if _, e = stageAPKInputs(ctx, root, "session-"+strings.Repeat("b", 24), p, 1); e == nil {
		t.Fatal("stage budget ignored")
	}
	p.Packages[0].Digest = hashAPK("missing")
	if _, e = stageAPKInputs(ctx, root, "session-"+strings.Repeat("c", 24), p, 100); e == nil {
		t.Fatal("missing object accepted")
	}
	for _, name := range []string{"session-" + strings.Repeat("b", 24), "session-" + strings.Repeat("c", 24)} {
		if _, e := os.Lstat(filepath.Join(root, "cache", "apk-staging", name)); !os.IsNotExist(e) {
			t.Fatal("failed stage retained", name, e)
		}
	}
}
