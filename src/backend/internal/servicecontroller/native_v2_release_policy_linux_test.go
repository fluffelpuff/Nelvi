//go:build linux

package servicecontroller

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
)

func TestNativeV2ReleasePolicy(t *testing.T) {
	image := "sha256:" + strings.Repeat("a", 64)
	name := "alpine-test.rsa.pub"
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	fixture := pem.EncodeToMemory(&pem.Block{Type: "RSA PUBLIC KEY", Bytes: x509.MarshalPKCS1PublicKey(&private.PublicKey)})
	for _, arch := range []string{"x86_64", "aarch64"} {
		bundle := fstest.MapFS{"architecture": {Data: []byte(arch + "\n")}, name: {Data: fixture}}
		p, err := nativeV2ReleasePolicy(bundle, image, arch)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Repositories) != 2 || p.Repositories[0].ID != "main" || p.Repositories[1].ID != "community" || p.Repositories[0].BaseURL != nativeV2AlpineBase+"main" || p.Repositories[1].BaseURL != nativeV2AlpineBase+"community" {
			t.Fatalf("unexpected authority: %+v", p.Repositories)
		}
		k := p.Repositories[0].Keys[0]
		if k.Digest != fmt.Sprintf("%x", sha256.Sum256(bundle[name].Data)) || !nativeV2LocalKeyValid(k) {
			t.Fatal("incorrect pin")
		}
		_, proof, d := nativeV2PolicyFixture()
		scoped, err := p.derive(proof, d, arch, []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")})
		if err != nil || len(scoped.Scope.Repositories) != 1 || scoped.Scope.Repositories[0] != "dl-cdn.alpinelinux.org" || scoped.Request.Limits != p.InstallLimits || scoped.Request.Budget.Bytes != p.StorageBytes {
			t.Fatalf("incorrect scoped policy: %v", err)
		}
		_, urls, err := nativeV2RepositoryInputs(d.Install, arch, scoped.Repositories)
		if err != nil || len(urls) != 1 || urls["main:index"] != nativeV2AlpineBase+"main/"+arch+"/APKINDEX.tar.gz" {
			t.Fatal(urls, err)
		}
		scoped.Repositories[0].Keys[0].data = "modified"
		if _, _, err = nativeV2RepositoryInputs(d.Install, arch, scoped.Repositories); err == nil {
			t.Fatal("modified key accepted")
		}
		d.Install.Repositories = []string{"edge"}
		if _, err = p.derive(proof, d, arch, []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}); err == nil {
			t.Fatal("foreign repository accepted")
		}
		if _, err = nativeV2ReleasePolicy(bundle, "alpine:3.22", arch); err == nil {
			t.Fatal("mutable image accepted")
		}
		if _, err = nativeV2ReleasePolicy(bundle, image, "wrong"); err == nil {
			t.Fatal("wrong architecture accepted")
		}
		bundle["extra.pem"] = &fstest.MapFile{Data: []byte("foreign")}
		if _, err = nativeV2ReleasePolicy(bundle, image, arch); err == nil {
			t.Fatal("foreign file accepted")
		}
		delete(bundle, "extra.pem")
		bundle[name] = &fstest.MapFile{Data: []byte("not a public key")}
		if _, err = nativeV2ReleasePolicy(bundle, image, arch); err == nil {
			t.Fatal("invalid RSA key accepted")
		}
		delete(bundle, name)
		if _, err = nativeV2ReleasePolicy(bundle, image, arch); err == nil {
			t.Fatal("empty trust accepted")
		}
	}
}

// Docker builds must contain valid actual upstream RSA public keys; ordinary
// source-only tests do not pretend to contain the Docker-provisioned bundle.
func TestNativeV2ReleaseTrustBundle(t *testing.T) {
	bundle, err := fs.Sub(nativeV2ReleaseTrust, "native_apk_trust")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fs.Stat(bundle, "architecture"); os.IsNotExist(err) && os.Getenv("NELVI_VERIFY_EMBEDDED_APK_TRUST") != "1" {
		t.Skip("release trust is provisioned in the controller image build")
	}
	if err := VerifyNativeV2ReleaseTrust(); err != nil {
		t.Fatal(err)
	}
	image := "sha256:" + strings.Repeat("a", 64)
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	p, err := nativeV2ReleasePolicy(bundle, image, arch)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range p.Repositories[0].Keys {
		block, rest := pem.Decode([]byte(k.data))
		if block == nil || strings.TrimSpace(string(rest)) != "" || len(block.Headers) != 0 {
			t.Fatal("invalid public key", k.Name)
		}
		var key *rsa.PublicKey
		switch block.Type {
		case "PUBLIC KEY":
			public, e := x509.ParsePKIXPublicKey(block.Bytes)
			if e != nil {
				t.Fatal(e)
			}
			key, _ = public.(*rsa.PublicKey)
		case "RSA PUBLIC KEY":
			key, err = x509.ParsePKCS1PublicKey(block.Bytes)
			if err != nil {
				t.Fatal(err)
			}
		}
		if key == nil || key.N.BitLen() < 2048 {
			t.Fatal("invalid RSA key", k.Name)
		}
	}
	verified := 0
	a, err := NewNativeV2Adapter(func(context.Context) error { verified++; return nil }, func(context.Context) (string, error) { return image, nil })
	if err != nil {
		t.Fatal(err)
	}
	if err = a.verifyPolicy(context.Background()); err != nil || verified != 0 {
		t.Fatalf("adapter did not load provisioned trust: %v", err)
	}
}
