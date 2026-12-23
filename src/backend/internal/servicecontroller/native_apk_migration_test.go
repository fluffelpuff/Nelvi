package servicecontroller

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"nelvi/internal/nar"
	"nelvi/internal/runtimeprovider"
)

type migrationTestController struct {
	fakeController
	calls   int
	fail    bool
	receipt nar.NativeAPKPublication
}

func (c *migrationTestController) MigrateNativeAPK(_ context.Context, p runtimeprovider.NativeAPKInstallProof) (nar.NativeAPKPublication, error) {
	c.calls++
	if c.fail {
		return nar.NativeAPKPublication{}, errors.New("failed")
	}
	return c.receipt, nil
}
func TestNativeAPKMigrationPrivateClient(t *testing.T) {
	r := nar.NativeAPKPublication{AppID: "org.example.app", ArtifactSHA256: strings.Repeat("a", 64), RevisionSHA256: strings.Repeat("b", 64), RootSHA256: strings.Repeat("c", 64), ProviderID: "native-managed-test"}
	// Match the canonical provider generation used by ordinary install proofs.
	proof := runtimeprovider.NativeAPKInstallProof{JobID: "job-" + strings.Repeat("a", 32), Attempt: 1, LeaseOwner: "worker", ProviderID: r.ProviderID, Generation: runtimeprovider.NativeLifecycle{BootID: "11111111-1111-1111-1111-111111111111", ControllerID: "controller-" + strings.Repeat("c", 24)}, AppID: r.AppID, ArtifactSHA256: r.ArtifactSHA256, Migration: &r}
	next := r
	next.RevisionSHA256 = strings.Repeat("d", 64)
	next.RootSHA256 = strings.Repeat("e", 64)
	controller := &migrationTestController{receipt: next}
	const token = "0123456789abcdef0123456789abcdef"
	handler, err := NewHTTPHandler(controller, HTTPConfig{Token: token})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	client, err := NewClient(server.URL, token, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := client.MigrateNativeAPK(context.Background(), proof)
	if err != nil || got != next || controller.calls != 1 {
		t.Fatal(got, err, controller.calls)
	}
	controller.receipt.ProviderID = "foreign"
	if _, err = client.MigrateNativeAPK(context.Background(), proof); err == nil {
		t.Fatal("foreign receipt accepted")
	}
	controller.fail = true
	if _, err = client.MigrateNativeAPK(context.Background(), proof); err == nil {
		t.Fatal("failed manager accepted")
	}
	bad := proof
	bad.Migration = nil
	if _, err = client.MigrateNativeAPK(context.Background(), bad); err == nil {
		t.Fatal("missing migration proof accepted")
	}
	if _, err = client.PrepareNativeAPK(context.Background(), proof); err == nil {
		t.Fatal("migration accepted by ordinary install")
	}
	wrong, err := NewClient(server.URL, strings.Repeat("x", 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = wrong.MigrateNativeAPK(context.Background(), proof); err == nil {
		t.Fatal("wrong token accepted")
	}
}
