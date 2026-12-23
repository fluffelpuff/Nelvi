package update

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestStageReleaseAndImmutableVerification(t *testing.T) {
	home := t.TempDir()
	writableOnCleanup(t, home)
	src := t.TempDir()
	core := filepath.Join(src, "core")
	header := make([]byte, 64)
	copy(header[:4], []byte{127, 'E', 'L', 'F'})
	header[4] = 2
	header[5] = 1
	binary.LittleEndian.PutUint16(header[18:20], 62)
	if err := os.WriteFile(core, header, 0700); err != nil {
		t.Fatal(err)
	}
	frontend := filepath.Join(src, "dist")
	if err := os.Mkdir(frontend, 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"index.html": "<main></main>", "app.js": "ok", "nelvi-frontend-version.json": `{"version":"26.11.0.26112021"}`} {
		if err := os.WriteFile(filepath.Join(frontend, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	meta, err := StageRelease(context.Background(), home, "26.11.0.26112021", core, frontend)
	if err != nil || meta.Architecture != "amd64" {
		t.Fatal(meta, err)
	}
	if _, err := VerifyRelease(home, meta.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := StageRelease(context.Background(), home, meta.Version, core, frontend); err == nil {
		t.Fatal("modified immutable release")
	}
}
func TestStageReleaseRejectsSymlinkSource(t *testing.T) {
	home := t.TempDir()
	dir := t.TempDir()
	source := filepath.Join(dir, "core")
	if err := os.Symlink("/dev/null", source); err != nil {
		t.Fatal(err)
	}
	if _, err := StageRelease(context.Background(), home, "26.11.0.26112021", source, dir); err == nil {
		t.Fatal("symlink accepted")
	}
}
