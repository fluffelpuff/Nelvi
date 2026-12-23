package backup

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/instances"
	"os"
	"path/filepath"
	"testing"
)

func TestDatabaseSourceRejectsAmbiguousOrUnverifiedContainer(t *testing.T) {
	var c engine.Container
	c.ID = "1234567890abcdef1234567890abcdef"
	c.Config.Labels = map[string]string{"com.docker.compose.service": "postgres"}
	c.Config.Env = []string{"POSTGRES_USER=nelvi", "POSTGRES_DB=nelvi", "POSTGRES_PASSWORD=secret"}
	c.State.Running = true
	src, err := DatabaseSource([]engine.Container{c})
	if err != nil || src.Database != "nelvi" || src.User != "nelvi" {
		t.Fatal(src, err)
	}
	if _, err := DatabaseSource([]engine.Container{c, c}); err == nil {
		t.Fatal("multiple PostgreSQL containers accepted")
	}
	c.Config.Env = []string{"POSTGRES_USER=nelvi;cat /etc/passwd", "POSTGRES_DB=nelvi"}
	if _, err := DatabaseSource([]engine.Container{c}); err == nil {
		t.Fatal("unsafe SQL identifier accepted")
	}
}

func TestVerifyPostgresBackupRejectsTamperingAndEscapes(t *testing.T) {
	home := t.TempDir()
	id := "sample"
	dir := filepath.Join(home, "instances", id, "maintenance", "backups", "postgres-abc")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	doc := append([]byte("PGDMP"), bytes.Repeat([]byte{1}, 120)...)
	sum := sha256.Sum256(doc)
	m := Manifest{Schema: "nelvi.host-postgres-backup/v1", Instance: id, Directory: dir, DaemonID: "daemon", ContainerID: "abc", SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(doc)), VerifiedRestoreListing: true}
	b, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	dump := filepath.Join(dir, "postgres.dump")
	if err := os.WriteFile(dump, doc, 0600); err != nil {
		t.Fatal(err)
	}
	reg := instances.Registry{Home: home}
	if _, err := VerifyPostgresBackup(reg, id, dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dump, append(doc, 'x'), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyPostgresBackup(reg, id, dir); err == nil {
		t.Fatal("tampered dump accepted")
	}
	if _, err := VerifyPostgresBackup(reg, id, filepath.Dir(dir)); err == nil {
		t.Fatal("escaped backup scope")
	}
}
