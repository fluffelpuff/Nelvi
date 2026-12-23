package hostpath

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateID(t *testing.T) {
	for _, bad := range []string{"../x", "x/y", "x_y", "", "1bad", "UPPER", "a\n"} {
		if ValidateID(bad) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for _, good := range []string{"legacy-nelvi-force-4", "one", "x-1"} {
		if err := ValidateID(good); err != nil {
			t.Fatal(err)
		}
	}
}
func TestSymlinkDenied(t *testing.T) {
	d := t.TempDir()
	if err := os.Symlink(d, filepath.Join(d, "escape")); err != nil {
		t.Skip(err)
	}
	if err := NoSymlinkPath(filepath.Join(d, "escape", "nested")); err == nil {
		t.Fatal("symlink accepted")
	}
}
