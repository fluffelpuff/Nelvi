package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"nelvi.host/internal/engine"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestControllerArchiveDigestAndVerifiedStream(t *testing.T) {
	path := filepath.Join(t.TempDir(), "controller.tar")
	contents := []byte("the exact image archive bytes\x00\xff\n")
	if err := os.WriteFile(path, contents, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := controllerArchiveSHA256(path)
	sum := sha256.Sum256(contents)
	expected := hex.EncodeToString(sum[:])
	if err != nil || got != expected {
		t.Fatalf("archive digest = %s, expected %s: %v", got, expected, err)
	}
	// Exercise the exact remote shell script with a fake outer Docker CLI and
	// inner load. Only the staging directory is relocated for the test user.
	dir := t.TempDir()
	loaded := filepath.Join(dir, "loaded")
	t.Setenv("NELVI_TEST_DIR", dir)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	fake := `#!/bin/sh
set -eu
if [ "$1" = exec ]; then
  [ "$2" = -i ] && [ "$3" = nelvi-dind-test ] && [ "$4" = sh ] && [ "$5" = -c ] || exit 99
  script=$(printf '%s' "$6" | sed 's@/nelvi-image-@'"$NELVI_TEST_DIR"'/nelvi-image-@g')
  exec sh -c "$script" "$7" "$8"
fi
[ "$1" = load ] && [ "$2" = -i ] || exit 98
[ "${NELVI_TEST_LOAD_FAIL:-}" != yes ] || exit 1
cat "$3" > "$NELVI_TEST_DIR/loaded"
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	cli := engine.Client{}
	if err := importVerifiedArchive(ctx, cli, "nelvi-dind-test", path, expected); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(loaded)
	if err != nil || string(data) != string(contents) {
		t.Fatalf("binary import mismatch: %v", err)
	}
	if err := os.Remove(loaded); err != nil {
		t.Fatal(err)
	}
	if err := importVerifiedArchive(ctx, cli, "nelvi-dind-test", path, strings.Repeat("0", 64)); err == nil || err.Error() != "CONTROLLER_IMAGE_TRANSFER_ARCHIVE_MISMATCH" {
		t.Fatalf("wrong digest: %v", err)
	}
	if _, err := os.Stat(loaded); !os.IsNotExist(err) {
		t.Fatal("unverified archive imported")
	}
	t.Setenv("NELVI_TEST_LOAD_FAIL", "yes")
	if err := importVerifiedArchive(ctx, cli, "nelvi-dind-test", path, expected); err == nil || err.Error() != "CONTROLLER_IMAGE_IMPORT_FAILED" {
		t.Fatalf("load failure: %v", err)
	}
	if err := importVerifiedArchive(ctx, cli, "untrusted-container", path, expected); err == nil {
		t.Fatal("untrusted target accepted")
	}
	if matches, err := filepath.Glob(filepath.Join(dir, "nelvi-image-*")); err != nil || len(matches) != 0 {
		t.Fatalf("staging not cleaned: %v %v", matches, err)
	}
}
