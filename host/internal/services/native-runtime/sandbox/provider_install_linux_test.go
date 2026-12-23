package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"runtime"
	"strings"
	"testing"
)

func providerInstallFixture(t *testing.T) providerInstallRequest {
	t.Helper()
	p := planFixture()
	p.Architecture = map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	revision, e := p.RevisionID()
	if e != nil {
		t.Fatal(e)
	}
	return providerInstallRequest{Job: "job-" + strings.Repeat("a", 32), Plan: p, Revision: revision, Artifact: p.ArtifactDigest, Base: p.RuntimeBaseDigest, App: p.App, Architecture: p.Architecture, Distribution: p.Distribution, ApprovedKeys: map[string][]APKKey{"main": p.Repositories[0].Keys}, Limits: fixture().Limits, MaxInput: 1024, MaxDB: 1024, Budget: apkWorkspaceBudget{Bytes: 4096, Inodes: 32}}
}
func multipartFixture(t *testing.T, fields ...[2]string) *multipart.Reader {
	t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for _, f := range fields {
		if e := w.WriteField(f[0], f[1]); e != nil {
			t.Fatal(e)
		}
	}
	if e := w.Close(); e != nil {
		t.Fatal(e)
	}
	return multipart.NewReader(&b, w.Boundary())
}
func TestProviderInstallTrustedIdentity(t *testing.T) {
	p := providerInstallFixture(t)
	r, _, ids, e := p.validate()
	if e != nil || !sessionID.MatchString(r.Session) || r.Revision != p.Revision || len(ids) != 1 {
		t.Fatal(r, ids, e)
	}
	for _, mutate := range []func(*providerInstallRequest){func(p *providerInstallRequest) { p.Job = "session-" + strings.Repeat("a", 24) }, func(p *providerInstallRequest) { p.Artifact = strings.Repeat("b", 64) }, func(p *providerInstallRequest) { p.Revision = strings.Repeat("b", 64) }, func(p *providerInstallRequest) { p.Base = strings.Repeat("b", 64) }, func(p *providerInstallRequest) { p.ApprovedKeys = nil }, func(p *providerInstallRequest) { p.MaxInput = 0 }, func(p *providerInstallRequest) { p.Architecture = "invalid" }} {
		q := providerInstallFixture(t)
		mutate(&q)
		if _, _, _, e = q.validate(); e == nil {
			t.Fatal("untrusted request accepted")
		}
	}
	raw, e := json.Marshal(p)
	if e != nil {
		t.Fatal(e)
	}
	got, e := readProviderInstall(multipartFixture(t, [2]string{"request", string(raw)}))
	if e != nil || got.Job != p.Job {
		t.Fatal(got, e)
	}
	if _, e = readProviderInstall(multipartFixture(t, [2]string{"request", `{"Unknown":true}`})); e == nil {
		t.Fatal("unknown metadata accepted")
	}
}
func TestProviderInstallBlobTransfer(t *testing.T) {
	root := cacheFixture(t)
	ctx := context.Background()
	a, b := hashAPK("first"), hashAPK("second")
	if e := receiveProviderAPK(ctx, root, multipartFixture(t, [2]string{a, "first"}, [2]string{b, "second"}), []string{a, b}, 11); e != nil {
		t.Fatal(e)
	}
	// The second transfer is a cache hit for both objects, but must consume and
	// verify both bodies. Wrong bytes, extra fields or short budgets fail closed.
	if e := receiveProviderAPK(ctx, root, multipartFixture(t, [2]string{a, "first"}, [2]string{b, "second"}), []string{a, b}, 11); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		fields [][2]string
		budget int64
	}{
		{[][2]string{{a, "wrong"}, {b, "second"}}, 11},
		{[][2]string{{a, "first"}}, 11},
		{[][2]string{{b, "second"}, {a, "first"}}, 11},
		{[][2]string{{a, "first"}, {b, "second"}, {a, "first"}}, 20},
		{[][2]string{{a, "first"}, {b, "second"}}, 10},
	} {
		if e := receiveProviderAPK(ctx, root, multipartFixture(t, tc.fields...), []string{a, b}, tc.budget); e == nil {
			t.Fatal("invalid transfer accepted", tc)
		}
	}
}

func TestProviderInstallUnverifiedCleanupBlocksAllocation(t *testing.T) {
	m := &Manager{installBlocked: true}
	if _, err := m.sessionReservations("session-"+strings.Repeat("a", 24), nil); err == nil {
		t.Fatal("new mapping allowed after unverified installer cleanup")
	}
}
