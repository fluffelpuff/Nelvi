//go:build linux

package sandbox

import (
	"strings"
	"testing"
)

func TestPrivateReadOnlyMount(t *testing.T) {
	const source = "/run/private-control"
	good := "31 20 8:1 /data " + source + " ro,nosuid,nodev - ext4 /dev/sda rw\n"
	if id, e := verifyPrivateReadOnlyMount(good, source); e != nil || id != "31" {
		t.Fatal(id, e)
	}
	for _, raw := range []string{"", strings.Replace(good, " ro,", " rw,", 1), good + good, strings.Replace(good, " - ", " shared:1 - ", 1), good + strings.Replace(good, source, source+"/nested", 1)} {
		if _, e := verifyPrivateReadOnlyMount(raw, source); e == nil {
			t.Fatal("invalid mount accepted")
		}
	}
}

func TestOfflineInventoryDinDPropagation(t *testing.T) {
	const target = "/var/lib/nelvi/native"
	const reported = "193 181 254:1 /docker/volumes/nelvi-dind-test-engine-data/_data/volumes/nelvi-native-runtime-v2-test/_data /var/lib/nelvi/native ro,relatime master:17 - ext4 /dev/vda1 rw,discard,noauto_da_alloc\n"
	if _, err := verifyPrivateReadOnlyMount(reported, target); err == nil || err.Error() != "NATIVE_PRIVATE_MOUNT_PROPAGATION" {
		t.Fatalf("reported slave mount must remain rejected: %v", err)
	}
	private := strings.Replace(reported, " master:17", "", 1)
	if id, err := verifyPrivateReadOnlyMount(private, target); err != nil || id != "193" {
		t.Fatal(id, err)
	}
	if _, err := verifyPrivateReadOnlyMount(private+strings.Replace(private, target, target+"/nested", 1), target); err == nil {
		t.Fatal("nested mount accepted")
	}
}
