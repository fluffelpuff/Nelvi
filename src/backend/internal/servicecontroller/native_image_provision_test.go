package servicecontroller

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type provisionRunner struct {
	*installedRunner
	pulls     int
	pullFails bool
}

func (f *provisionRunner) Run(ctx context.Context, dir string, args ...string) ([]byte, error) {
	if len(args) == 3 && args[0] == "image" && args[1] == "pull" {
		f.pulls++
		if args[2] != nativeTestRef || f.pullFails {
			return nil, errors.New("pull failed")
		}
		f.missing = false
		return nil, nil
	}
	return f.installedRunner.Run(ctx, dir, args...)
}
func TestNativeImageProvisioning(t *testing.T) {
	for _, tc := range []struct {
		name                                            string
		missing, badID, unapproved, badDaemon, failPull bool
		wantPull                                        int
		wantErr                                         bool
	}{
		{name: "cached"},
		{name: "missing", missing: true, wantPull: 1},
		{name: "unapproved", missing: true, unapproved: true, wantErr: true},
		{name: "wrong daemon", missing: true, badDaemon: true, wantErr: true},
		{name: "wrong local ID", badID: true, wantErr: true},
		{name: "wrong downloaded ID", missing: true, badID: true, wantPull: 1, wantErr: true},
		{name: "failed pull", missing: true, failPull: true, wantPull: 1, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, r := installedTestController(t)
			c.cfg.ManagedNativeEgress = true
			f := &provisionRunner{installedRunner: r, pullFails: tc.failPull}
			f.missing = tc.missing
			c.runner = f
			if tc.badID {
				f.image.ID = "sha256:" + strings.Repeat("e", 64)
			}
			if tc.unapproved {
				c.cfg.NativeImageApprovals = nil
			}
			if tc.badDaemon {
				c.cfg.ExpectedDaemonID = "other"
			}
			id, err := c.PrepareNativeImage(context.Background(), installedTestSession().Native.Spec)
			if (err != nil) != tc.wantErr || f.pulls != tc.wantPull || (err == nil && id != fixtureImage) {
				t.Fatalf("id=%q err=%v pulls=%d", id, err, f.pulls)
			}
			if err == nil {
				if _, err = c.PrepareNativeImage(context.Background(), installedTestSession().Native.Spec); err != nil || f.pulls != tc.wantPull {
					t.Fatal("cache not reused", err)
				}
			}
			for _, args := range f.calls {
				if args[0] == "create" || args[0] == "start" || args[0] == "rm" {
					t.Fatal("provisioning mutated container", args)
				}
			}
		})
	}
}
func TestNativeImageProvisioningHTTP(t *testing.T) {
	c, r := installedTestController(t)
	c.cfg.ManagedNativeEgress = true
	r.missing = true
	f := &provisionRunner{installedRunner: r}
	c.runner = f
	token := strings.Repeat("p", 32)
	h, err := NewHTTPHandler(c, HTTPConfig{Token: token})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	bad, _ := NewClient(srv.URL, strings.Repeat("x", 32), srv.Client())
	if _, err = bad.PrepareNativeImage(context.Background(), installedTestSession().Native.Spec); err == nil || f.pulls != 0 {
		t.Fatal("unauthorized preparation accepted")
	}
	client, _ := NewClient(srv.URL, token, srv.Client())
	if id, err := client.PrepareNativeImage(context.Background(), installedTestSession().Native.Spec); err != nil || id != fixtureImage || f.pulls != 1 {
		t.Fatal(id, err, f.pulls)
	}
	req, _ := http.NewRequest("POST", srv.URL+"/v1/native-images/prepare", strings.NewReader(`{"image":"--privileged"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 400 || f.pulls != 1 {
		t.Fatal("invalid declaration accepted", resp.StatusCode)
	}
}

func TestNativeImagePublisherApprovalAuthority(t *testing.T) {
	c, r := installedTestController(t)
	c.cfg.ManagedNativeEgress = true
	c.cfg.NativeImageApprovals = nil
	r.missing = true
	f := &provisionRunner{installedRunner: r}
	c.runner = f
	spec := installedTestSession().Native.Spec
	spec.ImageID = fixtureImage
	if _, err := c.PrepareNativeImage(context.Background(), spec); err == nil || f.pulls != 0 {
		t.Fatal("signed declaration alone accepted")
	}
	c.cfg.NativeImageApproval = func(_ context.Context, ref string) (string, error) {
		if ref != nativeTestRef {
			return "", errors.New("denied")
		}
		return fixtureImage, nil
	}
	if id, err := c.PrepareNativeImage(context.Background(), spec); err != nil || id != fixtureImage || f.pulls != 1 {
		t.Fatal(id, err, f.pulls)
	}
	spec.ImageID = "sha256:" + strings.Repeat("e", 64)
	if _, err := c.PrepareNativeImage(context.Background(), spec); err == nil {
		t.Fatal("different signed image ID accepted")
	}
	c.cfg.NativeImageApproval = func(context.Context, string) (string, error) { return "", errors.New("unavailable") }
	spec.ImageID = fixtureImage
	if _, err := c.resolveNativeImage(context.Background(), spec); err == nil {
		t.Fatal("approval authority outage accepted")
	}
}
