package update

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nelvi.host/internal/engine"
)

func TestNativeEgressHostFingerprint(t *testing.T) {
	root := t.TempDir()
	paths := []string{"VERSION", "host/tools/native-host-egress-install.sh", "host/tools/native-host-egress-dev.sh", "host/tools/native-host-egress.service", "bin/nelvi-native-egress.sha256", "bin/nelvi-native-egress-linux-amd64", "arguments"}
	for _, name := range paths {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	args := filepath.Join(root, "arguments")
	original, err := nativeEgressHostFingerprint(root, args, "amd64")
	if err != nil || len(original) != 64 {
		t.Fatal(original, err)
	}
	again, err := nativeEgressHostFingerprint(root, args, "amd64")
	if err != nil || original != again {
		t.Fatal("unstable fingerprint", err)
	}
	for _, name := range paths {
		p := filepath.Join(root, name)
		if err = os.WriteFile(p, []byte("changed"), 0600); err != nil {
			t.Fatal(err)
		}
		changed, e := nativeEgressHostFingerprint(root, args, "amd64")
		if e != nil || changed == original {
			t.Fatalf("changed input not detected: %s (%v)", name, e)
		}
		if err = os.WriteFile(p, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	script := filepath.Join(root, paths[1])
	if err = os.Remove(script); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(args, script); err != nil {
		t.Fatal(err)
	}
	if _, err = nativeEgressHostFingerprint(root, args, "amd64"); err == nil {
		t.Fatal("symlink accepted")
	}
	if d, e := plannedNativeEgressHostDigest("/not-a-release", false); d != "" || e != nil {
		t.Fatal("offline path touched host inputs")
	}
	if e := verifyNativeEgressHostDigest(DurableJournal{}); e != nil {
		t.Fatal(e)
	}
	if e := verifyNativeEgressHostDigest(DurableJournal{NativeEgressMount: true}); e == nil {
		t.Fatal("missing managed proof accepted")
	}
}

func TestNativeEgressSharedConsumerCheck(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "docker")
	const id = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	body := `#!/bin/sh
case "$1" in
 ps) printf '%s\n' ` + id + ` ;;
 inspect) printf '%s\n' "$NELVI_TEST_CONTAINER" ;;
 *) exit 99;;
esac
`
	if err := os.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("NELVI_TEST_CONTAINER", `[{"Id":"`+id+`","Name":"/nelvi-dind-test","Mounts":[{"Type":"bind","Source":"/run/nelvi-native-egress","Destination":"/run/nelvi-native-egress"}]}]`)
	ctx := context.Background()
	cli := engine.Client{InnerContainer: "nelvi-dind-test"}
	if err := checkNativeEgressConsumers(ctx, cli, "nelvi-dind-test"); err != nil {
		t.Fatal(err)
	}
	if err := checkNativeEgressConsumers(ctx, cli, id); err != nil {
		t.Fatal(err)
	}
	if err := checkNativeEgressConsumers(ctx, cli, "other"); err == nil || !strings.Contains(err.Error(), "SHARED_HOST_MAINTENANCE_REQUIRED") {
		t.Fatal(err)
	}
	t.Setenv("NELVI_TEST_CONTAINER", `[{"Id":"`+id+`","Name":"/unrelated","Mounts":[{"Type":"volume","Source":"/different","Destination":"/run/nelvi-native-egress"}]}]`)
	if err := checkNativeEgressConsumers(ctx, cli, ""); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NELVI_TEST_CONTAINER", `invalid`)
	if err := checkNativeEgressConsumers(ctx, cli, ""); err == nil {
		t.Fatal("unknown Docker inventory accepted")
	}
}
