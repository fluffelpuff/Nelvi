//go:build linux

package servicecontroller

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"nelvi/internal/nar"
	"nelvi/internal/runtimeprovider"
)

func nativeV2PolicyFixture() (NativeV2DeploymentPolicy, runtimeprovider.NativeAPKInstallProof, nar.NativeInstallDeclaration) {
	key := NativeV2RepositoryKey{Name: "alpine-test.rsa.pub", Digest: fmt.Sprintf("%x", sha256.Sum256([]byte("fixture-public-key"))), data: "fixture-public-key"}
	p := NativeV2DeploymentPolicy{RuntimeImageID: "sha256:" + strings.Repeat("b", 64), Repositories: []NativeV2RepositoryAuthority{{ID: "main", BaseURL: "https://dl-cdn.alpinelinux.org/alpine/v3.22/main", Keys: []NativeV2RepositoryKey{key}}, {ID: "community", BaseURL: "https://dl-cdn.alpinelinux.org/alpine/v3.22/community", Keys: []NativeV2RepositoryKey{key}}}, InstallLimits: NativeV2InstallLimits{Memory: 128 << 20, CPUQuota: 50000, CPUPeriod: 100000, Tasks: 16, ReadBPS: 1 << 20, WriteBPS: 1 << 20}, MaxInput: 1 << 20, MaxDB: 1 << 20, StorageBytes: 1 << 20, StorageInodes: 1024, SessionReadBPS: 1024, SessionWriteBPS: 2048}
	proof := runtimeprovider.NativeAPKInstallProof{JobID: "job-" + strings.Repeat("c", 32), Attempt: 1, LeaseOwner: "test", ProviderID: "provider", Generation: runtimeprovider.NativeLifecycle{BootID: "11111111-1111-1111-1111-111111111111", ControllerID: "controller-" + strings.Repeat("1", 24)}, AppID: "app.test", ArtifactSHA256: strings.Repeat("d", 64)}
	d := nar.NativeInstallDeclaration{AppID: proof.AppID, ArtifactSHA256: proof.ArtifactSHA256, Runtime: nar.NativeAppSpec{CPUMilli: 100, MemoryMiB: 64, PIDs: 8, Network: "none", Persistence: "none"}, Install: nar.NativeInstallSpec{BaseContract: nar.NativeRuntimeContractV2, Distribution: "alpine:3.22", Repositories: []string{"main"}, Packages: []string{"busybox"}, Launcher: []string{"/usr/bin/busybox"}}}
	return p, proof, d
}
func TestNativeV2DeploymentPolicy(t *testing.T) {
	p, proof, d := nativeV2PolicyFixture()
	denied := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	got, e := p.derive(proof, d, "aarch64", denied)
	if e != nil {
		t.Fatal(e)
	}
	if len(got.Repositories) != 1 || got.Repositories[0].ID != "main" || len(got.Scope.Repositories) != 1 || got.Request.Base != strings.Repeat("b", 64) || got.Request.Job != proof.JobID || got.Request.Limits != p.InstallLimits || got.Request.Budget.Bytes != p.StorageBytes || got.Request.Architecture != "aarch64" {
		t.Fatalf("wrong policy: %+v", got)
	}
	got.Repositories[0].Keys[0].Digest = "bad"
	if p.Repositories[0].Keys[0].Digest == "bad" {
		t.Fatal("aliased key authority")
	}
	for _, mutate := range []func(*NativeV2DeploymentPolicy, *runtimeprovider.NativeAPKInstallProof, *nar.NativeInstallDeclaration){
		func(p *NativeV2DeploymentPolicy, _ *runtimeprovider.NativeAPKInstallProof, _ *nar.NativeInstallDeclaration) {
			p.RuntimeImageID = "tag"
		},
		func(p *NativeV2DeploymentPolicy, _ *runtimeprovider.NativeAPKInstallProof, _ *nar.NativeInstallDeclaration) {
			p.InstallLimits.Memory = 0
		},
		func(p *NativeV2DeploymentPolicy, _ *runtimeprovider.NativeAPKInstallProof, _ *nar.NativeInstallDeclaration) {
			p.Repositories[0].BaseURL = "http://keys.alpinelinux.org/key"
		},
		func(p *NativeV2DeploymentPolicy, _ *runtimeprovider.NativeAPKInstallProof, _ *nar.NativeInstallDeclaration) {
			p.Repositories[0].BaseURL = "https://127.0.0.1/key"
		},
		func(p *NativeV2DeploymentPolicy, _ *runtimeprovider.NativeAPKInstallProof, _ *nar.NativeInstallDeclaration) {
			p.Repositories[0].Keys[0].Digest = "bad"
		},
		func(_ *NativeV2DeploymentPolicy, _ *runtimeprovider.NativeAPKInstallProof, d *nar.NativeInstallDeclaration) {
			d.Install.Repositories = []string{"foreign"}
		},
		func(_ *NativeV2DeploymentPolicy, p *runtimeprovider.NativeAPKInstallProof, _ *nar.NativeInstallDeclaration) {
			p.ArtifactSHA256 = strings.Repeat("e", 64)
		},
	} {
		p, proof, d := nativeV2PolicyFixture()
		mutate(&p, &proof, &d)
		if _, e = p.derive(proof, d, "aarch64", denied); e == nil {
			t.Fatal("invalid policy accepted")
		}
	}
	if _, e = p.derive(proof, d, "aarch64", nil); e == nil {
		t.Fatal("missing guard inventory accepted")
	}
	if _, e = p.derive(proof, d, "unknown", denied); e == nil {
		t.Fatal("unknown architecture accepted")
	}
}
func TestNativeV2AdapterRequiresDeploymentPolicy(t *testing.T) {
	verify := func(context.Context) error { return nil }
	if _, e := NewNativeV2Adapter(verify, nil); e == nil {
		t.Fatal("missing policy accepted")
	}
	a, e := newNativeV2Adapter(verify, func(context.Context) (NativeV2DeploymentPolicy, error) {
		p, _, _ := nativeV2PolicyFixture()
		return p, nil
	})
	if e != nil || a.apkPolicy == nil || a.resolve == nil {
		t.Fatalf("missing adapter: %v", e)
	}
}

func TestNativeV2PublishedResolution(t *testing.T) {
	p, _, _ := nativeV2PolicyFixture()
	p.SessionReadBPS, p.SessionWriteBPS = 1024, 2048
	s := v2TestSession()
	key := p.Repositories[0].Keys[0]
	plan := map[string]any{"App": s.AppID, "ArtifactDigest": s.Native.ArtifactSHA256, "Architecture": map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH], "Distribution": "alpine:3.22", "RuntimeBaseDigest": strings.TrimPrefix(p.RuntimeImageID, "sha256:"), "Repositories": []map[string]any{{"ID": "main", "Keys": []NativeV2RepositoryKey{key}}}, "RequestedPackages": []string{"firefox"}, "Launcher": []string{"/usr/bin/firefox", "about:blank"}}
	encode := func() nativeV2RevisionResolution {
		raw, err := json.Marshal(plan)
		if err != nil {
			t.Fatal(err)
		}
		return nativeV2RevisionResolution{Identity: nativeV2IdentityFor(s), Plan: raw}
	}
	evidence := encode()
	out, err := p.resolvePublished(s, evidence)
	if err != nil || out.Revision != s.Native.RevisionSHA256 || out.ReadBPS != 1024 || out.WriteBPS != 2048 || len(out.Args) != 2 || out.Args[1] != "about:blank" {
		t.Fatalf("resolution: %+v %v", out, err)
	}
	bad := evidence
	bad.Identity.UserID = "foreign"
	if _, err := p.resolvePublished(s, bad); err == nil {
		t.Fatal("foreign identity accepted")
	}
	old := p.RuntimeImageID
	p.RuntimeImageID = "sha256:" + strings.Repeat("e", 64)
	if _, err := p.resolvePublished(s, evidence); err == nil {
		t.Fatal("foreign base accepted")
	}
	p.RuntimeImageID = old
	p.Repositories[0].Keys[0].Digest = strings.Repeat("f", 64)
	if _, err := p.resolvePublished(s, evidence); err == nil {
		t.Fatal("revoked key accepted")
	}
	p.Repositories[0].Keys[0].Digest = key.Digest
	p.SessionReadBPS = 0
	if _, err := p.resolvePublished(s, evidence); err == nil {
		t.Fatal("missing session I/O policy accepted")
	}
	p.SessionReadBPS = 1024
	// Exercise the actual private HTTP-over-Unix protocol; only the manager
	// reply is synthetic. No network download or APK invocation occurs.
	if os.Geteuid() != 0 || os.Getegid() != 0 {
		t.Skip("root peer required")
	}
	dir, err := os.MkdirTemp("", "p8-resolve-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "manager.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err = os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var identity nativeV2Identity
		if r.URL.Path != nativeV2ControlRoot+"/revision" || json.NewDecoder(r.Body).Decode(&identity) != nil || identity != evidence.Identity {
			http.Error(w, "denied", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(evidence)
	})}
	go server.Serve(l)
	defer server.Close()
	checks := 0
	verify := func(context.Context) error { checks++; return nil }
	load := func(context.Context) (NativeV2DeploymentPolicy, error) { return p, nil }
	resolve := nativeV2PublishedResolver(unixNativeV2Runtime{dir: dir}, verify, load)
	if got, err := resolve(context.Background(), s); err != nil || got.Revision != out.Revision || checks != 2 {
		t.Fatalf("private resolve: %+v %v checks=%d", got, err, checks)
	}
	resolve = nativeV2PublishedResolver(unixNativeV2Runtime{dir: dir}, func(context.Context) error { return errors.New("topology changed") }, load)
	if _, err = resolve(context.Background(), s); err == nil {
		t.Fatal("unverified topology accepted")
	}
}
