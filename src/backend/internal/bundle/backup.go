package bundle

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ExportBackup writes the authoritative bundle installation state plus all
// installed bundle assets. Transient upload/staging data is intentionally
// excluded.
func (m *Manager) ExportBackup(ctx context.Context, w io.Writer) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	tw := tar.NewWriter(w)
	defer tw.Close()
	stateRaw, err := os.ReadFile(m.statePath)
	if errors.Is(err, os.ErrNotExist) {
		stateRaw = []byte("{\"version\":1,\"installations\":[]}")
	} else if err != nil {
		return err
	}
	if err := writeTarBytes(tw, "data/"+installationStateFile, stateRaw, 0600); err != nil {
		return err
	}
	return filepath.WalkDir(m.root, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(m.root, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if rel == ".staging" || strings.HasPrefix(rel, ".staging/") || rel == ".uploads" || strings.HasPrefix(rel, ".uploads/") {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		h := &tar.Header{Name: "bundles/" + rel, Mode: 0600, Size: info.Size(), ModTime: info.ModTime()}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		_, err = io.Copy(tw, f)
		return err
	})
}

func writeTarBytes(tw *tar.Writer, name string, raw []byte, mode int64) error {
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(raw))}); err != nil {
		return err
	}
	_, err := tw.Write(raw)
	return err
}

// RestoreBackup replaces installed bundle assets and installation metadata.
// It is deliberately an offline recovery primitive.
func (m *Manager) RestoreBackup(ctx context.Context, r io.Reader) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	parent := filepath.Dir(m.root)
	tmp, err := os.MkdirTemp(parent, ".nelvi-bundle-restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	tmpRoot := filepath.Join(tmp, "bundles")
	tmpData := filepath.Join(tmp, "data")
	if err := os.MkdirAll(tmpRoot, 0700); err != nil {
		return err
	}
	if err := os.MkdirAll(tmpData, 0700); err != nil {
		return err
	}
	tr := tar.NewReader(r)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		clean := filepath.Clean(filepath.FromSlash(h.Name))
		if clean == "." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) || clean == ".." {
			return fmt.Errorf("invalid bundle backup path %q", h.Name)
		}
		var target string
		switch {
		case strings.HasPrefix(filepath.ToSlash(clean), "bundles/"):
			target = filepath.Join(tmpRoot, strings.TrimPrefix(filepath.ToSlash(clean), "bundles/"))
		case filepath.ToSlash(clean) == "data/"+installationStateFile:
			target = filepath.Join(tmpData, installationStateFile)
		default:
			return fmt.Errorf("unexpected bundle backup entry %q", h.Name)
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeRegA {
			return fmt.Errorf("unsupported bundle backup entry %q", h.Name)
		}
		if h.Size < 0 || h.Size > maxExpandedBytes {
			return fmt.Errorf("bundle backup entry too large: %q", h.Name)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		f, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, copyErr := io.CopyN(f, tr, h.Size)
		syncErr := f.Sync()
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		if syncErr != nil {
			return syncErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	candidate, err := NewManager(tmpRoot, tmpData)
	if err != nil {
		return fmt.Errorf("validate restored bundle state: %w", err)
	}
	if _, err := candidate.ActiveManifests(); err != nil {
		return fmt.Errorf("validate restored bundles: %w", err)
	}
	backupRoot := m.root + ".restore-old"
	_ = os.RemoveAll(backupRoot)
	if err := os.Rename(m.root, backupRoot); err != nil {
		return err
	}
	if err := os.Rename(tmpRoot, m.root); err != nil {
		_ = os.Rename(backupRoot, m.root)
		return err
	}
	oldState := m.statePath + ".restore-old"
	_ = os.Remove(oldState)
	if _, err := os.Stat(m.statePath); err == nil {
		if err := os.Rename(m.statePath, oldState); err != nil {
			return err
		}
	}
	if err := os.Rename(filepath.Join(tmpData, installationStateFile), m.statePath); err != nil {
		return err
	}
	_ = os.RemoveAll(backupRoot)
	_ = os.Remove(oldState)
	return nil
}
