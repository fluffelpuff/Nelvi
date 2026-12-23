//go:build linux

package servicecontroller

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"nelvi/internal/nar"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNativeV2InstallPrivateTransport(t *testing.T) {
	if os.Geteuid() != 0 || os.Getegid() != 0 {
		t.Skip("root peer required")
	}
	dir, e := os.MkdirTemp("", "p4-")
	if e != nil {
		t.Fatal(e)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "manager.sock")
	l, e := net.Listen("unix", path)
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	if e = os.Chmod(path, 0600); e != nil {
		t.Fatal(e)
	}
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	p := nativeV2InstallRequest{Job: "job-" + strings.Repeat("c", 32), Artifact: a, Base: b, App: "app", Architecture: "x86_64", Distribution: "alpine:3.22", Revision: a, ApprovedKeys: json.RawMessage(`{"main":[]}`), MaxInput: 16, MaxDB: 16}
	p.Budget.Bytes = 4096
	p.Budget.Inodes = 32
	p.Plan = json.RawMessage(fmt.Sprintf(`{"App":"app","ArtifactDigest":"%s","RuntimeBaseDigest":"%s","Architecture":"x86_64","Distribution":"alpine:3.22","Repositories":[{"IndexDigest":"%s","Keys":[{"Digest":"%s"}]}],"Packages":[{"Name":"busybox","Digest":"%s"}],"RequestedPackages":["busybox"],"Launcher":["/usr/bin/busybox"]}`, a, b, b, a, a))
	for _, roots := range []string{`[]`, `["missing"]`, `["busybox","busybox"]`} {
		q := p
		q.Plan = json.RawMessage(strings.Replace(string(p.Plan), `["busybox"]`, roots, 1))
		if _, e := q.digests(); e == nil {
			t.Fatal("invalid roots accepted by transport", roots)
		}
	}
	var wrong atomic.Bool
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != nativeV2InstallPath {
			http.NotFound(w, r)
			return
		}
		m, e := r.MultipartReader()
		if e != nil {
			http.Error(w, "bad", 400)
			return
		}
		for _, name := range []string{"request", a, b} {
			part, e := m.NextRawPart()
			if e != nil || part.FormName() != name {
				http.Error(w, "bad part", 400)
				return
			}
			raw, e := io.ReadAll(part)
			if e != nil {
				http.Error(w, "bad body", 400)
				return
			}
			if name == "request" {
				var got nativeV2InstallRequest
				if json.Unmarshal(raw, &got) != nil || got.Job != p.Job {
					http.Error(w, "bad request", 400)
					return
				}
			} else if string(raw) != name[:1] {
				http.Error(w, "bad bytes", 400)
				return
			}
		}
		if _, e = m.NextRawPart(); e != io.EOF {
			http.Error(w, "extra", 400)
			return
		}
		out := nativeV2Publication{Version: 1, Revision: p.Revision, RootDigest: b, Budget: p.Budget}
		if wrong.Load() {
			out.Revision = b
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})}
	go server.Serve(l)
	defer server.Close()
	u := unixNativeV2Runtime{dir: dir}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	source := func(ctx context.Context, id string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(id[:1])), nil
	}
	if got, e := u.install(ctx, p, source); e != nil || got.RootDigest != b {
		t.Fatal(got, e)
	}
	wrong.Store(true)
	if _, e = u.install(ctx, p, source); e == nil {
		t.Fatal("wrong revision accepted")
	}
	p.MaxInput = 1
	if _, e = u.install(ctx, p, source); e == nil {
		t.Fatal("input budget exceeded")
	}
}

func TestNativeV2InstallMatchesSignedDeclaration(t *testing.T) {
	s := nar.NativeInstallSpec{BaseContract: nar.NativeRuntimeContractV2, Distribution: "alpine:3.22", Repositories: []string{"main", "community"}, Packages: []string{"firefox"}, Launcher: []string{"/usr/bin/firefox"}}
	p := nativeV2InstallRequest{Distribution: s.Distribution, Plan: json.RawMessage(`{"RequestedPackages":["firefox"],"Launcher":["/usr/bin/firefox"],"Repositories":[{"ID":"main"},{"ID":"community"}],"Packages":[{"Name":"musl","Repository":"main"},{"Name":"firefox","Repository":"community"}]}`)}
	if e := p.matchesManifest(s); e != nil {
		t.Fatal(e)
	}
	badLauncher := p
	badLauncher.Plan = json.RawMessage(strings.Replace(string(p.Plan), `/usr/bin/firefox`, `/usr/bin/foreign`, 1))
	if e := badLauncher.matchesManifest(s); e == nil {
		t.Fatal("unsigned launcher accepted")
	}
	for _, roots := range []string{`[]`, `["musl"]`, `["firefox","musl"]`, `["firefox","firefox"]`} {
		q := p
		q.Plan = json.RawMessage(strings.Replace(string(p.Plan), `["firefox"]`, roots, 1))
		if e := q.matchesManifest(s); e == nil {
			t.Fatal("unsigned root set accepted", roots)
		}
	}
	for _, raw := range []string{`{"RequestedPackages":["firefox"],"Launcher":["/usr/bin/firefox"],"Repositories":[{"ID":"main"},{"ID":"community"}],"Packages":[{"Name":"musl","Repository":"main"}]}`, `{"RequestedPackages":["firefox"],"Launcher":["/usr/bin/firefox"],"Repositories":[{"ID":"main"},{"ID":"unapproved"}],"Packages":[{"Name":"firefox","Repository":"unapproved"}]}`, `{"RequestedPackages":["firefox"],"Launcher":["/usr/bin/firefox"],"Repositories":[{"ID":"main"},{"ID":"community"}],"Packages":[{"Name":"firefox","Repository":"other"}]}`} {
		p.Plan = json.RawMessage(raw)
		if e := p.matchesManifest(s); e == nil {
			t.Fatal("wrong manifest resolution accepted")
		}
	}
}
