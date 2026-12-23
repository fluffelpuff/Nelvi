package update

import (
	"context"
	"encoding/json"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/instances"
	"nelvi.host/internal/services/native-runtime/sandbox"
	"strings"
	"testing"
)

func TestNativeV2StageVolumeProof(t *testing.T) {
	v := nativeV2StageVolume{Name: "vol", Driver: "local", Scope: "local", Mountpoint: "/var/lib/docker/volumes/vol/_data", Labels: nativeV2VolumeLabels("testhost", "native-runtime-control")}
	verify := func(v nativeV2StageVolume) error {
		raw, _ := json.Marshal([]nativeV2StageVolume{v})
		_, e := nativeV2StageVolumeProof(string(raw), "testhost", "vol", "native-runtime-control")
		return e
	}
	if e := verify(v); e != nil {
		t.Fatal(e)
	}
	for _, mutate := range []func(*nativeV2StageVolume){func(v *nativeV2StageVolume) { v.Labels = nativeV2VolumeLabels("other", "native-runtime-control") }, func(v *nativeV2StageVolume) { v.Options = map[string]string{"device": "/host"} }, func(v *nativeV2StageVolume) { v.Mountpoint = "/host" }, func(v *nativeV2StageVolume) { v.Driver = "foreign" }, func(v *nativeV2StageVolume) { v.Labels = nativeV2VolumeLabels("testhost", "native-gateway-control") }} {
		c := v
		mutate(&c)
		if verify(c) == nil {
			t.Fatal("untrusted volume accepted")
		}
	}
}
func TestNativeV2GatewayStaging(t *testing.T) {
	image := "sha256:" + strings.Repeat("b", 64)
	id := strings.Repeat("a", 64)
	env := []string{"PATH=/usr/bin:/bin"}
	fixture := func() map[string]any {
		return map[string]any{"Id": id, "Name": "/gateway", "Image": image, "State": map[string]any{"Status": "created", "Running": false}, "Config": map[string]any{"Image": image, "User": "0:0", "Env": env, "Entrypoint": []string{"/usr/local/bin/nelvi-native-gateway"}, "Labels": nativeV2VolumeLabels("testhost", "native-gateway-system")}, "Mounts": []engine.Mount{{Type: "volume", Name: "gateway-volume", Destination: "/run/nelvi-native-gateway", RW: true}, {Type: "bind", Source: nativeEgressDir, Destination: nativeEgressDir, RW: false}}, "HostConfig": map[string]any{"NetworkMode": "none", "CgroupnsMode": "private", "IpcMode": "private", "ReadonlyRootfs": true, "CapDrop": []string{"ALL"}, "CapAdd": []string{"CHOWN"}, "GroupAdd": []string{"65532"}, "SecurityOpt": engine.SeccompOptions(sandbox.GatewaySeccomp()), "Memory": 128 << 20, "NanoCpus": 500000000, "PidsLimit": 64, "RestartPolicy": map[string]string{"Name": "no"}}}
	}
	verify := func(v map[string]any) error {
		raw, _ := json.Marshal([]any{v})
		got, e := verifyNativeV2Gateway(string(raw), "testhost", "gateway", "gateway-volume", image, env)
		if e == nil && got != id {
			t.Fatal("wrong container ID")
		}
		return e
	}
	if e := verify(fixture()); e != nil {
		t.Fatal(e)
	}
	for _, field := range []struct {
		k string
		v any
	}{{"NetworkMode", "host"}, {"Privileged", true}, {"CapAdd", []string{"SYS_ADMIN"}}, {"PublishAllPorts", true}, {"PidsLimit", 0}, {"SecurityOpt", []string{"seccomp=unconfined"}}, {"GroupAdd", []string{"0"}}, {"VolumesFrom", []string{"other"}}} {
		v := fixture()
		v["HostConfig"].(map[string]any)[field.k] = field.v
		if verify(v) == nil {
			t.Fatalf("accepted %s", field.k)
		}
	}
	v := fixture()
	v["Mounts"] = []engine.Mount{{Type: "volume", Name: "gateway-volume", Destination: "/run/nelvi-native-gateway", RW: true}, {Type: "bind", Source: nativeEgressDir, Destination: nativeEgressDir, RW: true}}
	if verify(v) == nil {
		t.Fatal("writable guard accepted")
	}
	v = fixture()
	v["State"] = map[string]any{"Status": "running", "Running": true}
	if verify(v) == nil {
		t.Fatal("running candidate accepted")
	}
	v = fixture()
	v["Config"].(map[string]any)["Env"] = []string{"LD_PRELOAD=evil"}
	if verify(v) == nil {
		t.Fatal("environment override accepted")
	}
	// Release-backed gateway must have exactly the two read-only release mounts.
	v = fixture()
	v["Config"].(map[string]any)["Entrypoint"] = []string{"/usr/local/bin/nelvi-native-gateway-start"}
	mounts := append(v["Mounts"].([]engine.Mount), nativeGatewayReleaseMounts("testhost")...)
	verifyArtifact := func(mounts []engine.Mount) error {
		v["Mounts"] = mounts
		raw, _ := json.Marshal([]any{v})
		_, e := verifyNativeV2Gateway(string(raw), "testhost", "gateway", "gateway-volume", image, env, true)
		return e
	}
	if e := verifyArtifact(mounts); e != nil {
		t.Fatal(e)
	}
	if verify(v) == nil {
		t.Fatal("artifact gateway accepted as legacy")
	}
	if verifyArtifact(mounts[:3]) == nil {
		t.Fatal("missing runtime mount accepted")
	}
	bad := append([]engine.Mount(nil), mounts...)
	bad[2].RW = true
	if verifyArtifact(bad) == nil {
		t.Fatal("writable release mount accepted")
	}
	bad = append([]engine.Mount(nil), mounts...)
	bad[3].Source = "/foreign/runtime"
	if verifyArtifact(bad) == nil {
		t.Fatal("foreign runtime mount accepted")
	}
	if verifyArtifact(append(mounts, mounts[2])) == nil {
		t.Fatal("duplicate mount accepted")
	}
	artifactArgs := strings.Join(nativeV2GatewayArgs("testhost", "gateway", "gateway-volume", image, true), " ")
	for _, m := range nativeGatewayReleaseMounts("testhost") {
		if !strings.Contains(artifactArgs, "source="+m.Source+",target="+m.Destination+",readonly") {
			t.Fatal("release mount missing")
		}
	}
	// The Lab uses its own source at the unchanged canonical Gateway target.
	labSource := "/run/nelvi-native-lab-0123456789abcdef01234567-egress"
	v = fixture()
	v["Mounts"] = []engine.Mount{{Type: "volume", Name: "gateway-volume", Destination: "/run/nelvi-native-gateway", RW: true}, {Type: "bind", Source: labSource, Destination: nativeEgressDir}}
	raw, _ := json.Marshal([]any{v})
	if _, e := verifyNativeV2GatewayPolicyAt(string(raw), "testhost", "gateway", "gateway-volume", image, env, false, false, labSource); e != nil {
		t.Fatal(e)
	}
	if verify(v) == nil {
		t.Fatal("production policy accepted Lab mount")
	}
	if _, e := verifyNativeV2GatewayPolicyAt(string(raw), "testhost", "gateway", "gateway-volume", image, env, false, false, labSource+"-foreign"); e == nil {
		t.Fatal("foreign Lab mount accepted")
	}
	labArgs := strings.Join(nativeV2GatewayArgsAt("testhost", "gateway", "gateway-volume", image, labSource), " ")
	if !strings.Contains(labArgs, "source="+labSource+",target="+nativeEgressDir+",readonly") {
		t.Fatal("Lab mount absent")
	}
	args := nativeV2GatewayArgs("testhost", "gateway", "gateway-volume", image)
	if args[0] != "create" || args[len(args)-1] != image || strings.Contains(strings.Join(args, " "), "--privileged") {
		t.Fatal("unsafe candidate command")
	}
}
func TestNativeV2TopologyRequiresConfirmation(t *testing.T) {
	out, e := PrepareNativeV2Topology(context.Background(), instances.Registry{}, engine.Client{}, instances.Instance{ID: "testhost"}, "", "", "", "", false)
	if e == nil || out.Staged || out.Active {
		t.Fatal("unconfirmed stage accepted")
	}
}
