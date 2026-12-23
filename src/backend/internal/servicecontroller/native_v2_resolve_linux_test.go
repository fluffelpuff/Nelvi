//go:build linux

package servicecontroller

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"nelvi/internal/nar"
	"strings"
	"testing"
)

func TestNativeV2ResolutionAuthority(t *testing.T) {
	s := nar.NativeInstallSpec{BaseContract: nar.NativeRuntimeContractV2, Distribution: "alpine:3.22", Repositories: []string{"main"}, Packages: []string{"firefox"}, Launcher: []string{"/usr/bin/firefox"}}
	repo := nativeV2RepositoryAuthority{ID: "main", BaseURL: "https://repo.example/alpine/v3.22/main", Keys: []nativeV2RepositoryKey{{Name: "alpine.rsa.pub", Digest: fmt.Sprintf("%x", sha256.Sum256([]byte("fixture-public-key"))), data: "fixture-public-key"}}}
	_, urls, e := nativeV2RepositoryInputs(s, "aarch64", []nativeV2RepositoryAuthority{repo})
	if e != nil || urls["main:index"] != "https://repo.example/alpine/v3.22/main/aarch64/APKINDEX.tar.gz" {
		t.Fatal(urls, e)
	}
	for _, raw := range []string{"http://repo.example/main", "https://u@repo.example/main", "https://repo.example/main?", "https://repo.example/a/../main", "https://repo.example/%2fmain"} {
		q := repo
		q.BaseURL = raw
		if _, _, e = nativeV2RepositoryInputs(s, "aarch64", []nativeV2RepositoryAuthority{q}); e == nil {
			t.Fatal(raw)
		}
	}
	if _, _, e = nativeV2RepositoryInputs(s, "aarch64", []nativeV2RepositoryAuthority{repo, repo}); e == nil {
		t.Fatal("extra repo accepted")
	}
	check := "Q1" + base64.StdEncoding.EncodeToString(make([]byte, 20))
	selected := nativeV2Selection{Snapshot: strings.Repeat("a", 64), Packages: []nativeV2SelectedPackage{{"main", "firefox", "1-r0", "aarch64", check, 42}}}
	if e = selected.validate(s, "aarch64", 42); e != nil {
		t.Fatal(e)
	}
	if e = selected.validate(s, "aarch64", 41); e == nil {
		t.Fatal("budget ignored")
	}
	selected.Packages[0].Name = "musl"
	if e = selected.validate(s, "aarch64", 42); e == nil {
		t.Fatal("root missing")
	}
	selected.Packages[0].Name = "../firefox"
	if e = selected.validate(s, "aarch64", 42); e == nil {
		t.Fatal("unsafe name accepted")
	}
}
func TestNativeV2ResolutionDownload(t *testing.T) {
	ctx := context.Background()
	d := nativeV2APKDownloads{dir: t.TempDir(), remaining: 12, files: map[string]string{}}
	source := func(context.Context, string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("bytes")), nil
	}
	id := fmt.Sprintf("%x", sha256.Sum256([]byte("bytes")))
	for _, tc := range []struct {
		digest string
		size   int64
	}{{strings.Repeat("a", 64), 5}, {id, 4}, {id, 6}} {
		if _, e := d.fetch(ctx, source, "pkg", tc.digest, tc.size); e == nil {
			t.Fatal("bad input accepted", tc)
		}
	}
	if d.remaining != 12 || len(d.files) != 0 {
		t.Fatal("invalid bytes retained")
	}
	got, e := d.fetch(ctx, source, "pkg", id, 5)
	if e != nil || got != id || d.remaining != 7 {
		t.Fatal(got, e, d.remaining)
	}
	f, e := d.source(ctx, id)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	b, e := io.ReadAll(f)
	if e != nil || string(b) != "bytes" {
		t.Fatal(string(b), e)
	}
}
