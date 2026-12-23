package instances

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func makeInstance(t *testing.T, home, id string, release string) {
	t.Helper()
	dir := filepath.Join(home, "instances", id, "config")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{"schema": "nelvi.host-instance/v1", "id": id, "engine": "dind", "status": "running", "activeRelease": release}
	b, _ := json.Marshal(payload)
	if err := os.WriteFile(filepath.Join(dir, "instance.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
}
func TestReadAndListOldRegistry(t *testing.T) {
	h := t.TempDir()
	makeInstance(t, h, "legacy-nelvi-force-4", "26.11.0.26112013")
	r := Registry{Home: h}
	xs, err := r.List()
	if err != nil || len(xs) != 1 {
		t.Fatalf("%+v %v", xs, err)
	}
	p, e := xs[0].Project()
	if e != nil || p != "nelvi-legacy-nelvi-force-4" {
		t.Fatal(p, e)
	}
	if *xs[0].ActiveRelease != "26.11.0.26112013" {
		t.Fatal("release mismatch")
	}
}
func TestLockedJournalConserved(t *testing.T) {
	h := t.TempDir()
	id := "legacy-nelvi-force-4"
	makeInstance(t, h, id, "26.11.0.26112013")
	r := Registry{Home: h}
	dir := filepath.Join(h, "instances", id, "maintenance", "host-upgrade.lock")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if locked, err := r.Locked(id); !locked || err == nil {
		t.Fatal("missing journal must block", locked, err)
	}
	data := `{"schema":"nelvi.host-upgrade-journal/v1","instance":"legacy-nelvi-force-4","engine":"dind","maintenanceId":"maintenance-1795192334626253471","phase":"recovery-required:core-restarted","from":"26.11.0.26112011","to":"26.11.0.26112013"}`
	if err := os.WriteFile(filepath.Join(dir, "journal.json"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	j, e := r.Journal(id)
	if e != nil || j["phase"] != "recovery-required:core-restarted" {
		t.Fatal(j, e)
	}
	locked, e := r.Locked(id)
	if !locked || e != nil {
		t.Fatal(e)
	}
}
