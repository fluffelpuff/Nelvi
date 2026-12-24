// Package nexarelease reads src/nexa-release.json and installs the pinned Nexa
// compiler (nexac) for the image build. The same file pins the npm packages
// (@nexa/web, @nexa/angular); tools/nexa-release.mjs checks that side.
package nexarelease

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type File struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
}

type Release struct {
	Schema     int    `json:"schema"`
	Repository string `json:"repository"`
	Tag        string `json:"tag"`
	Version    string `json:"version"`
	Files      []File `json:"files"`
}

var (
	repositoryPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*/[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	versionPattern    = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)
	fileNamePattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	digestPattern     = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// CompilerEnv names the nexac binary. Without it nexac is looked up in PATH.
const CompilerEnv = "NELVI_NEXAC"

// Compiler returns the path of the installed Nexa compiler.
func Compiler() (string, error) {
	if configured := os.Getenv(CompilerEnv); configured != "" {
		return configured, nil
	}
	found, err := exec.LookPath("nexac")
	if err != nil {
		return "", fmt.Errorf("nexac not found: install it from nexa-release.json or set %s", CompilerEnv)
	}
	return filepath.Abs(found)
}

const maxArchiveBytes = 256 << 20

// tagMatches reports whether a release tag belongs to the version in the file names:
// v<version>, or v<version>-<label> for a version without a label of its own. Nexa
// keeps 1.0.0 during its beta, so v1.0.0-beta.2 publishes nexa-1.0.0-… files.
func tagMatches(tag, version string) bool {
	if !versionPattern.MatchString(version) {
		return false
	}
	if tag == "v"+version {
		return true
	}
	label, ok := strings.CutPrefix(tag, "v"+version+"-")
	return ok && !strings.Contains(version, "-") && versionPattern.MatchString(version+"-"+label)
}

// Load reads and validates the release file.
func Load(file string) (Release, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return Release{}, err
	}
	var release Release
	if err := json.Unmarshal(raw, &release); err != nil {
		return Release{}, fmt.Errorf("parse %s: %w", file, err)
	}
	if release.Schema != 1 {
		return Release{}, errors.New("nexa release: unknown schema")
	}
	if !repositoryPattern.MatchString(release.Repository) {
		return Release{}, errors.New("nexa release: invalid repository")
	}
	if !tagMatches(release.Tag, release.Version) {
		return Release{}, errors.New("nexa release: tag and version disagree")
	}
	seen := map[string]bool{}
	for _, f := range release.Files {
		if !fileNamePattern.MatchString(f.Name) || !digestPattern.MatchString(f.SHA256) || seen[f.Name] {
			return Release{}, fmt.Errorf("nexa release: invalid entry %q", f.Name)
		}
		seen[f.Name] = true
	}
	return release, nil
}

// CompilerArchive names the release file with nexac for a Go architecture (amd64, arm64).
func (r Release) CompilerArchive(goarch string) (File, error) {
	triple := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[goarch]
	if triple == "" {
		return File{}, fmt.Errorf("nexa release: no compiler for architecture %q", goarch)
	}
	name := fmt.Sprintf("nexa-%s-%s-unknown-linux-gnu.tar.gz", r.Version, triple)
	for _, f := range r.Files {
		if f.Name == name {
			return f, nil
		}
	}
	return File{}, fmt.Errorf("nexa release: %s is not listed", name)
}

func (r Release) url(name string) string {
	return "https://github.com/" + r.Repository + "/releases/download/" + r.Tag + "/" + name
}

// Install downloads the compiler archive, verifies its pinned SHA-256 and unpacks
// nexac into dir. baseURL replaces the GitHub release URL (tests only).
func (r Release) Install(ctx context.Context, goarch, dir, baseURL string) (string, error) {
	file, err := r.CompilerArchive(goarch)
	if err != nil {
		return "", err
	}
	url := r.url(file.Name)
	if baseURL != "" {
		url = strings.TrimRight(baseURL, "/") + "/" + file.Name
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: %s", file.Name, response.Status)
	}
	archive, err := io.ReadAll(io.LimitReader(response.Body, maxArchiveBytes+1))
	if err != nil {
		return "", err
	}
	if len(archive) > maxArchiveBytes {
		return "", fmt.Errorf("download %s: larger than %d bytes", file.Name, maxArchiveBytes)
	}
	sum := sha256.Sum256(archive)
	if actual := hex.EncodeToString(sum[:]); actual != file.SHA256 {
		return "", fmt.Errorf("%s: SHA-256 is %s, expected %s", file.Name, actual, file.SHA256)
	}
	return extractCompiler(archive, dir)
}

// extractCompiler writes the file named nexac from the archive; nothing else is unpacked.
func extractCompiler(archive []byte, dir string) (string, error) {
	gz, err := gzip.NewReader(strings.NewReader(string(archive)))
	if err != nil {
		return "", err
	}
	reader := tar.NewReader(gz)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return "", errors.New("nexac is not in the archive")
		}
		if err != nil {
			return "", err
		}
		if header.Typeflag != tar.TypeReg || path.Base(header.Name) != "nexac" {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
		target := filepath.Join(dir, "nexac")
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return "", err
		}
		if _, err := io.Copy(out, io.LimitReader(reader, maxArchiveBytes)); err != nil {
			out.Close()
			return "", err
		}
		return target, out.Close()
	}
}
