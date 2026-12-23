// Package backup provides independently verifiable, private backup artifacts.
// Database backups are only one part of a complete instance backup:
// object storage and file volumes still require their own coordinated export.
package backup

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var dbIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_$]{0,62}$`)

// Source is identified from the original PostgreSQL container, never from
// guessed defaults. Password values are deliberately excluded from this type.
type Source struct {
	ID       string `json:"containerId"`
	User     string `json:"user"`
	Database string `json:"database"`
}

func DatabaseSource(rows []engine.Container) (Source, error) {
	var target *engine.Container
	for i := range rows {
		if rows[i].Config.Labels["com.docker.compose.service"] != "postgres" {
			continue
		}
		if target != nil {
			return Source{}, errors.New("AMBIGUOUS_POSTGRES_CONTAINER")
		}
		target = &rows[i]
	}
	if target == nil || !target.State.Running || !regexp.MustCompile(`^[a-f0-9]{12,64}$`).MatchString(target.ID) {
		return Source{}, errors.New("POSTGRES_NOT_RUNNING")
	}
	vars := map[string]string{}
	for _, item := range target.Config.Env {
		i := strings.IndexByte(item, '=')
		if i > 0 {
			key := item[:i]
			if key == "POSTGRES_USER" || key == "POSTGRES_DB" {
				vars[key] = item[i+1:]
			}
		}
	}
	user, db := vars["POSTGRES_USER"], vars["POSTGRES_DB"]
	if !dbIdentifier.MatchString(user) || !dbIdentifier.MatchString(db) {
		return Source{}, errors.New("POSTGRES_IDENTITY_NOT_VERIFIED")
	}
	return Source{ID: target.ID, User: user, Database: db}, nil
}

type Manifest struct {
	Directory              string `json:"directory,omitempty"`
	Schema                 string `json:"schema"`
	Instance               string `json:"instance"`
	DaemonID               string `json:"daemonId"`
	ContainerID            string `json:"containerId"`
	Database               string `json:"database"`
	User                   string `json:"user"`
	SHA256                 string `json:"sha256"`
	Bytes                  int64  `json:"bytes"`
	CreatedAt              string `json:"createdAt"`
	VerifiedRestoreListing bool   `json:"verifiedRestoreListing"`
	Scope                  string `json:"scope"`
}

// ExportPostgres produces a PostgreSQL consistent logical snapshot and checks
// pg_restore's real TOC parser, not merely the PGDMP signature. It does NOT
// claim to cover Redis, objects, file storage or Core writer quiescence.
func ExportPostgres(ctx context.Context, reg instances.Registry, cli engine.Client, id string) (Manifest, error) {
	inst, err := reg.Read(id)
	if err != nil {
		return Manifest{}, err
	}
	locked, err := reg.Locked(id)
	if err != nil {
		return Manifest{}, err
	}
	if locked {
		return Manifest{}, errors.New("UPGRADE_RECOVERY_REQUIRED")
	}
	before, err := cli.SnapshotProject(ctx, reg.Home, inst)
	if err != nil {
		return Manifest{}, err
	}
	rows, err := cli.Project(ctx, before.Project)
	if err != nil {
		return Manifest{}, err
	}
	src, err := DatabaseSource(rows)
	if err != nil {
		return Manifest{}, err
	}
	if daemon, e := cli.Daemon(ctx); e != nil || daemon != before.DaemonID {
		return Manifest{}, errors.New("DOCKER_ENGINE_CHANGED")
	}
	base, err := reg.Dir(id)
	if err != nil {
		return Manifest{}, err
	}
	root := filepath.Join(base, "maintenance", "backups")
	if err := hostpath.NoSymlinkPath(root); err != nil {
		return Manifest{}, err
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return Manifest{}, err
	}
	token := make([]byte, 12)
	if _, err := rand.Read(token); err != nil {
		return Manifest{}, err
	}
	dir := filepath.Join(root, "postgres-"+hex.EncodeToString(token))
	if err := os.Mkdir(dir, 0700); err != nil {
		return Manifest{}, err
	}
	success := false
	defer func() {
		if !success {
			_ = os.RemoveAll(dir)
		}
	}()
	filename := filepath.Join(dir, "postgres.dump")
	f, err := os.OpenFile(filename, os.O_EXCL|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return Manifest{}, err
	}
	// Docker local socket authentication runs as the postgres OS user. Never
	// put POSTGRES_PASSWORD or PGPASSWORD in host argv/process environments.
	args := []string{"exec", "--user", "postgres", src.ID, "pg_dump", "--username=" + src.User, "--dbname=" + src.Database, "--format=custom", "--no-owner", "--no-acl"}
	err = cli.Stream(ctx, 45*time.Minute, nil, f, 16<<30, args...)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return Manifest{}, err
	}
	if closeErr != nil {
		return Manifest{}, closeErr
	}
	probe, err := os.Open(filename)
	if err != nil {
		return Manifest{}, err
	}
	var header [5]byte
	_, err = io.ReadFull(probe, header[:])
	probe.Close()
	if err != nil || string(header[:]) != "PGDMP" {
		return Manifest{}, errors.New("INVALID_POSTGRES_DUMP_HEADER")
	}
	// Validation must include pg_restore list; an interrupted dump can still
	// contain the correct first five bytes.
	in, err := os.Open(filename)
	if err != nil {
		return Manifest{}, err
	}
	listing := &limitedOutput{limit: 2 << 20}
	err = cli.Stream(ctx, 15*time.Minute, in, listing, 2<<20, "exec", "-i", "--user", "postgres", src.ID, "pg_restore", "--list", "-")
	in.Close()
	if err != nil || len(listing.buffer) < 80 {
		return Manifest{}, errors.New("POSTGRES_DUMP_RESTORE_LIST_FAILED")
	}
	stat, err := os.Stat(filename)
	if err != nil {
		return Manifest{}, err
	}
	raw, err := os.Open(filename)
	if err != nil {
		return Manifest{}, err
	}
	hash := sha256.New()
	_, err = io.Copy(hash, raw)
	raw.Close()
	if err != nil {
		return Manifest{}, err
	}
	after, err := cli.SnapshotProject(ctx, reg.Home, inst)
	if err != nil {
		return Manifest{}, err
	}
	if err = before.SameIdentities(after); err != nil {
		return Manifest{}, err
	}
	m := Manifest{Schema: "nelvi.host-postgres-backup/v1", Instance: id, DaemonID: before.DaemonID, ContainerID: src.ID, Database: src.Database, User: src.User, SHA256: hex.EncodeToString(hash.Sum(nil)), Bytes: stat.Size(), CreatedAt: time.Now().UTC().Format(time.RFC3339Nano), VerifiedRestoreListing: true, Scope: "postgres-only; file/object/redis state not included", Directory: dir}
	content, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return Manifest{}, err
	}
	out, err := os.OpenFile(filepath.Join(dir, "manifest.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return Manifest{}, err
	}
	if _, err = out.Write(append(content, '\n')); err != nil {
		out.Close()
		return Manifest{}, err
	}
	if err = out.Sync(); err != nil {
		out.Close()
		return Manifest{}, err
	}
	if err = out.Close(); err != nil {
		return Manifest{}, err
	}
	if err = syncDirectory(dir); err != nil {
		return Manifest{}, err
	}
	if err = syncDirectory(root); err != nil {
		return Manifest{}, err
	}
	success = true
	return m, nil
}

type limitedOutput struct {
	buffer []byte
	limit  int
}

func (w *limitedOutput) Write(p []byte) (int, error) {
	if len(p) > w.limit {
		return 0, fmt.Errorf("POSTGRES_RESTORE_LIST_TOO_LARGE")
	}
	w.buffer = append(w.buffer, p...)
	w.limit -= len(p)
	return len(p), nil
}
func syncDirectory(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// VerifyPostgresBackup validates an existing local backup without Docker.
// The absolute directory must be inside the selected instance's private store.
func VerifyPostgresBackup(reg instances.Registry, id, directory string) (Manifest, error) {
	base, err := reg.Dir(id)
	if err != nil {
		return Manifest{}, err
	}
	root := filepath.Join(base, "maintenance", "backups")
	if !filepath.IsAbs(directory) || filepath.Dir(directory) != root {
		return Manifest{}, errors.New("BACKUP_PATH_OUTSIDE_INSTANCE")
	}
	if err := hostpath.NoSymlinkPath(directory); err != nil {
		return Manifest{}, err
	}
	b, err := hostpath.SafeFile(filepath.Join(directory, "manifest.json"))
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if json.Unmarshal(b, &m) != nil || m.Schema != "nelvi.host-postgres-backup/v1" || m.Instance != id || m.Directory != directory || !m.VerifiedRestoreListing || len(m.SHA256) != 64 || m.Bytes < 100 {
		return Manifest{}, errors.New("BACKUP_MANIFEST_INVALID")
	}
	dumpPath := filepath.Join(directory, "postgres.dump")
	fileType, err := os.Lstat(dumpPath)
	if err != nil || !fileType.Mode().IsRegular() {
		return Manifest{}, errors.New("UNSAFE_BACKUP_FILE")
	}
	file, err := os.Open(dumpPath)
	if err != nil {
		return Manifest{}, err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Size() != m.Bytes {
		return Manifest{}, errors.New("BACKUP_SIZE_MISMATCH")
	}
	hash := sha256.New()
	if _, err = io.Copy(hash, file); err != nil {
		return Manifest{}, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return Manifest{}, err
	}
	header := make([]byte, 5)
	if _, err := io.ReadFull(file, header); err != nil || string(header) != "PGDMP" {
		return Manifest{}, errors.New("INVALID_POSTGRES_DUMP_HEADER")
	}
	if hex.EncodeToString(hash.Sum(nil)) != m.SHA256 {
		return Manifest{}, errors.New("BACKUP_HASH_MISMATCH")
	}
	return m, nil
}
