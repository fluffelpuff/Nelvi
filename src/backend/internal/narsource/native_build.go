package narsource

import (
	"errors"
	"io"
	"nelvi/internal/nar"
	"os"
	"path/filepath"
	"strings"
)

// Source paths are replaced by exact, bounded signed resource bytes.
type NativeBuildSource struct {
	BaseContract string            `json:"baseContract"`
	Snapshot     string            `json:"snapshot"`
	Packages     []string          `json:"packages"`
	Launcher     string            `json:"launcher"`
	Files        map[string]string `json:"files,omitempty"`
}

func readNativeBuildFile(root, name string) ([]byte, error) {
	p, err := appResourcePath(root, name)
	if err != nil {
		return nil, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	p, err = filepath.EvalSymlinks(p)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return nil, errors.New("native build file escapes source directory")
	}
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 128<<10 {
		return nil, errors.New("native build source file must be a bounded regular file")
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, (128<<10)+1))
	if err != nil || len(raw) > 128<<10 {
		return nil, errors.New("native build source file exceeds bound")
	}
	return raw, nil
}
func (b NativeBuildSource) resource(root string) (nar.Resource, string, error) {
	recipe := nar.NativeBuildRecipe{BaseContract: b.BaseContract, Snapshot: b.Snapshot, Packages: b.Packages}
	var err error
	recipe.Launcher, err = readNativeBuildFile(root, b.Launcher)
	if err != nil {
		return nar.Resource{}, "", err
	}
	if len(b.Files) > 16 {
		return nar.Resource{}, "", errors.New("too many native build files")
	}
	recipe.Files = map[string][]byte{}
	for name, path := range b.Files {
		raw, err := readNativeBuildFile(root, path)
		if err != nil {
			return nar.Resource{}, "", err
		}
		recipe.Files[name] = raw
	}
	return nar.NativeBuildResource(recipe)
}
