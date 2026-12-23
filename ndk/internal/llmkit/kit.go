// Package llmkit embeds the canonical, version-pinned Nelvi app development
// reference kit in every standalone NDK executable. It never calls Nelvi OS.
package llmkit

import (
	"archive/zip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const ProductVersion = "1.0.0"
const DefaultFileName = "Nelvi-NDK-LLM-Kit-1.0.0.zip"

//go:embed all:content
var content embed.FS

type manifestFile struct {
	Path   string `json:"path"`
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256"`
}
type manifest struct {
	Product string         `json:"product"`
	Version string         `json:"version"`
	Status  string         `json:"status"`
	Files   []manifestFile `json:"files"`
}

// Declarations returns the Nexa declarations of Nelvi by file name.
func Declarations() (map[string][]byte, error) {
	const dir = "content/sdk/nexa"
	entries, err := content.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for _, entry := range entries {
		if files[entry.Name()], err = content.ReadFile(dir + "/" + entry.Name()); err != nil {
			return nil, err
		}
	}
	return files, nil
}

// Data returns reproducible ZIP bytes. Entries are sorted, use fixed timestamps,
// and carry SHA-256 checksums in a generated manifest. All docs are embedded in
// the CLI binary so the end-user does not need this monorepo to export them.
func Data() ([]byte, error) {
	var paths []string
	if err := fs.WalkDir(content, "content", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		rel := strings.TrimPrefix(path, "content/")
		if rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, "\\") {
			return fmt.Errorf("invalid embedded content path %q", rel)
		}
		paths = append(paths, path)
		return nil
	}); err != nil {
		return nil, err
	}
	sort.Strings(paths)
	if len(paths) < 15 {
		return nil, fmt.Errorf("incomplete embedded kit: %d files", len(paths))
	}

	entries := make([]manifestFile, 0, len(paths))
	files := make([]struct {
		path string
		data []byte
	}, 0, len(paths))
	for _, path := range paths {
		rel := strings.TrimPrefix(path, "content/")
		data, err := content.ReadFile(path)
		if err != nil {
			return nil, err
		}
		hash := sha256.Sum256(data)
		entries = append(entries, manifestFile{Path: rel, Bytes: len(data), SHA256: hex.EncodeToString(hash[:])})
		files = append(files, struct {
			path string
			data []byte
		}{rel, data})
	}
	manifestJSON, err := json.MarshalIndent(manifest{Product: "Nelvi NDK LLM Kit", Version: ProductVersion, Status: "documentation-draft", Files: entries}, "", "  ")
	if err != nil {
		return nil, err
	}
	manifestJSON = append(manifestJSON, '\n')
	return archive(files, manifestJSON)
}

func archive(files []struct {
	path string
	data []byte
}, manifestJSON []byte) ([]byte, error) {
	var buf byteBuffer
	writer := zip.NewWriter(&buf)
	const permissions = 0644
	write := func(name string, data []byte) error {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(permissions)
		header.Modified = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
		out, err := writer.CreateHeader(header)
		if err != nil {
			return err
		}
		_, err = out.Write(data)
		return err
	}
	for _, file := range files {
		if err := write(file.path, file.data); err != nil {
			_ = writer.Close()
			return nil, err
		}
	}
	if err := write("MANIFEST.json", manifestJSON); err != nil {
		_ = writer.Close()
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return buf.buf, nil
}

// byteBuffer avoids depending on an application-layer output file when building
// the archive; every invocation has exactly the same in-memory contents.
type byteBuffer struct{ buf []byte }

func (b *byteBuffer) Write(p []byte) (int, error) { b.buf = append(b.buf, p...); return len(p), nil }

// Export writes to a new path only; it refuses to overwrite a user's archive.
func Export(output string) (int, string, error) {
	if !strings.EqualFold(filepath.Ext(output), ".zip") {
		return 0, "", errors.New("LLM kit output must be a .zip file")
	}
	data, err := Data()
	if err != nil {
		return 0, "", err
	}
	file, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return 0, "", err
	}
	success := false
	defer func() {
		if !success {
			_ = os.Remove(output)
		}
	}()
	if _, err = file.Write(data); err != nil {
		_ = file.Close()
		return 0, "", err
	}
	if err = file.Close(); err != nil {
		return 0, "", err
	}
	success = true
	hash := sha256.Sum256(data)
	return len(data), hex.EncodeToString(hash[:]), nil
}
