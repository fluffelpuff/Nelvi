package update

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"nelvi.host/internal/hostpath"
	"os"
	"path/filepath"
	"strings"
)

const maxStagedFiles = 10000
const maxStagedBytes int64 = 2 << 30

// StageRelease imports a Core/frontend-only diagnostic release. A managed
// deployment bundle must use StageReleaseBundle and contain every service.
// Neither path selects or activates a release.
func StageRelease(ctx context.Context, home, version, core, frontend string) (Manifest, error) {
	return stageRelease(ctx, home, version, core, frontend, "", "", "")
}

func StageReleaseBundle(ctx context.Context, home, version, core, frontend, distribution, deploymentRoot, composeFrontend string) (Manifest, error) {
	if deploymentRoot == "" {
		return Manifest{}, errors.New("RELEASE_DEPLOYMENT_ARTIFACTS_MISSING")
	}
	return stageRelease(ctx, home, version, core, frontend, distribution, deploymentRoot, composeFrontend)
}

func stageRelease(ctx context.Context, home, version, core, frontend, distribution, deploymentRoot, composeFrontend string) (Manifest, error) {
	if !hostpath.ProductReleasePattern.MatchString(version) {
		return Manifest{}, errors.New("INVALID_RELEASE_ID")
	}
	for _, p := range []string{core, frontend} {
		if !filepath.IsAbs(p) {
			return Manifest{}, errors.New("SOURCE_PATH_MUST_BE_ABSOLUTE")
		}
		if err := hostpath.NoSymlinkPath(filepath.Dir(p)); err != nil {
			return Manifest{}, err
		}
	}
	stat, err := os.Lstat(core)
	if err != nil || !stat.Mode().IsRegular() {
		return Manifest{}, errors.New("INVALID_CORE_SOURCE")
	}
	arch, err := coreArchitecture(core)
	if err != nil {
		return Manifest{}, err
	}
	st, err := os.Lstat(frontend)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return Manifest{}, errors.New("INVALID_FRONTEND_SOURCE")
	}
	descriptor, err := readReleaseContract(filepath.Join(frontend, "nelvi-frontend-version.json"), version, true)
	if err != nil {
		return Manifest{}, err
	}
	artifact, err := ReleaseArtifact(version, descriptor.BuildMode)
	if err != nil {
		return Manifest{}, err
	}
	base := filepath.Join(home, "shared", "releases")
	if err := hostpath.NoSymlinkPath(base); err != nil {
		return Manifest{}, err
	}
	if err := os.MkdirAll(base, 0700); err != nil {
		return Manifest{}, err
	}
	final := filepath.Join(base, artifact)
	if _, err := os.Lstat(final); err == nil {
		return Manifest{}, errors.New("IMMUTABLE_RELEASE_EXISTS")
	} else if !os.IsNotExist(err) {
		return Manifest{}, err
	}
	token := make([]byte, 12)
	if _, err := rand.Read(token); err != nil {
		return Manifest{}, err
	}
	temp := filepath.Join(base, ".stage-"+artifact+"-"+hex.EncodeToString(token))
	if err := os.Mkdir(temp, 0700); err != nil {
		return Manifest{}, err
	}
	success := false
	defer func() {
		if !success {
			_ = filepath.Walk(temp, func(p string, info os.FileInfo, err error) error {
				if err == nil && info.IsDir() {
					_ = os.Chmod(p, 0700)
				}
				return nil
			})
			_ = os.RemoveAll(temp)
		}
	}()
	meta := Manifest{Schema: "nelvi.host-release/v1", Version: version, Platform: "linux", Architecture: arch, Deployment: deploymentRoot != "", Files: map[string]string{}}
	if meta.Deployment {
		meta.Schema = serviceReleaseSchema
		controller, e := controllerArtifactEnabled(deploymentRoot)
		if e != nil {
			return Manifest{}, e
		}
		gateway, e := nativeGatewayArtifactEnabled(deploymentRoot)
		if e != nil {
			return Manifest{}, e
		}
		runtime, e := nativeRuntimeArtifactEnabled(deploymentRoot)
		if e != nil {
			return Manifest{}, e
		}
		meta.Services = serviceArtifacts(controller, gateway, runtime)
		meta.RuntimeContract = serviceRuntimeContract
		meta.RuntimeLauncher, err = releaseRuntimeLauncher(deploymentRoot)
		if err != nil {
			return Manifest{}, err
		}
	}
	count := 0
	var total int64
	copyChecked := func(src, rel string, perm os.FileMode) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		st, err := os.Lstat(src)
		if err != nil || !st.Mode().IsRegular() {
			return errors.New("NON_REGULAR_RELEASE_SOURCE")
		}
		if st.Size() > maxStagedBytes-total {
			return errors.New("RELEASE_EXCEEDS_SIZE_LIMIT")
		}
		total += st.Size()
		count++
		if count > maxStagedFiles {
			return errors.New("RELEASE_EXCEEDS_FILE_LIMIT")
		}
		dst := filepath.Join(temp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			return err
		}
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		opened, err := in.Stat()
		if err != nil || !os.SameFile(st, opened) {
			return errors.New("SOURCE_CHANGED_DURING_STAGE")
		}
		out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		h := sha256.New()
		n, e := io.Copy(io.MultiWriter(out, h), io.LimitReader(in, st.Size()+1))
		if e == nil && (n != st.Size() || n > maxStagedBytes) {
			e = errors.New("SOURCE_CHANGED_DURING_STAGE")
		}
		if e == nil {
			e = out.Chmod(perm)
		}
		if e == nil {
			e = out.Sync()
		}
		closeErr := out.Close()
		if e != nil {
			return e
		}
		if closeErr != nil {
			return closeErr
		}
		meta.Files[rel] = hex.EncodeToString(h.Sum(nil))
		return nil
	}
	if err := copyChecked(core, "bin/nelvi-core", 0555); err != nil {
		return Manifest{}, err
	}
	if meta.Deployment {
		if err := stageServiceArtifacts(ctx, filepath.Dir(core), composeFrontend, meta.Services, copyChecked); err != nil {
			return Manifest{}, err
		}
	}
	hasIndex, hasJS, hasDescriptor := false, false, false
	err = filepath.WalkDir(frontend, func(path string, e os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == frontend {
			return nil
		}
		if e.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("FRONTEND_SYMLINK_REJECTED: %s", e.Name())
		}
		if e.IsDir() {
			return nil
		}
		if !e.Type().IsRegular() {
			return errors.New("UNSAFE_FRONTEND_ASSET")
		}
		rel, err := filepath.Rel(frontend, path)
		if err != nil {
			return err
		}
		slash := filepath.ToSlash(rel)
		if slash == "index.html" {
			hasIndex = true
		}
		if strings.HasSuffix(slash, ".js") {
			hasJS = true
		}
		if slash == "nelvi-frontend-version.json" {
			doc, err := readReleaseContract(path, version, true)
			if err != nil {
				return err
			}
			if doc != descriptor {
				return errors.New("RELEASE_DESCRIPTOR_CHANGED_DURING_STAGE")
			}
			meta.ReleaseType, meta.BuildMode, meta.Implementation = doc.ReleaseType, doc.BuildMode, doc.Implementation
			if doc.BuildMode != "" {
				meta.ArtifactID = artifact
			}
			hasDescriptor = true
		}
		return copyChecked(path, "frontend/"+slash, 0444)
	})
	if err != nil {
		return Manifest{}, err
	}
	if !hasIndex || !hasJS || !hasDescriptor {
		return Manifest{}, errors.New("FRONTEND_MISSING_ENTRYPOINT_JS_OR_VERSION")
	}
	if distribution != "" {
		if !filepath.IsAbs(distribution) {
			return Manifest{}, errors.New("DISTRIBUTION_PATH_MUST_BE_ABSOLUTE")
		}
		if err := hostpath.NoSymlinkPath(distribution); err != nil {
			return Manifest{}, err
		}
		ds, err := os.Lstat(distribution)
		if err != nil || !ds.IsDir() || ds.Mode()&os.ModeSymlink != 0 {
			return Manifest{}, errors.New("INVALID_DISTRIBUTION_SOURCE")
		}
		hasManifest := false
		err = filepath.WalkDir(distribution, func(path string, e os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if path == distribution {
				return nil
			}
			if e.Type()&os.ModeSymlink != 0 {
				return errors.New("DISTRIBUTION_SYMLINK_REJECTED")
			}
			if e.IsDir() {
				return nil
			}
			if !e.Type().IsRegular() {
				return errors.New("UNSAFE_DISTRIBUTION_ASSET")
			}
			rel, err := filepath.Rel(distribution, path)
			if err != nil {
				return err
			}
			slash := filepath.ToSlash(rel)
			if slash == "distribution.json" {
				hasManifest = true
			}
			return copyChecked(path, "distribution/"+slash, 0444)
		})
		if err != nil {
			return Manifest{}, err
		}
		if !hasManifest {
			return Manifest{}, errors.New("DISTRIBUTION_MANIFEST_MISSING")
		}
	}
	if deploymentRoot != "" {
		if err := stageDeployment(ctx, deploymentRoot, copyChecked); err != nil {
			return Manifest{}, err
		}
	}
	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return Manifest{}, err
	}
	f, err := os.OpenFile(filepath.Join(temp, "release.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return Manifest{}, err
	}
	if _, err = f.Write(append(raw, '\n')); err != nil {
		f.Close()
		return Manifest{}, err
	}
	if err = f.Chmod(0400); err != nil {
		f.Close()
		return Manifest{}, err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return Manifest{}, err
	}
	if err = f.Close(); err != nil {
		return Manifest{}, err
	}
	if _, err = VerifyReleaseAt(temp, artifact); err != nil {
		return Manifest{}, err
	}
	// Lock directory trees down after staging. Never follow a symlink here.
	err = filepath.Walk(temp, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if err := os.Chmod(p, 0555); err != nil {
				return err
			}
			return syncDirectory(p)
		}
		return nil
	})
	if err != nil {
		return Manifest{}, err
	}
	if _, err = os.Lstat(final); err == nil {
		return Manifest{}, errors.New("IMMUTABLE_RELEASE_EXISTS")
	} else if !os.IsNotExist(err) {
		return Manifest{}, err
	}
	if err = os.Rename(temp, final); err != nil {
		return Manifest{}, err
	}
	if err = syncDirectory(base); err != nil {
		return Manifest{}, err
	}
	success = true
	return meta, nil
}

func coreArchitecture(file string) (string, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer f.Close()
	header := make([]byte, 64)
	if _, err = io.ReadFull(f, header); err != nil {
		return "", errors.New("CORE_NOT_ELF64")
	}
	if string(header[:4]) != "\x7fELF" || header[4] != 2 || header[5] != 1 {
		return "", errors.New("CORE_NOT_LINUX_ELF64")
	}
	// ELF e_machine values 62=x86_64, 183=AArch64.
	switch binary.LittleEndian.Uint16(header[18:20]) {
	case 62:
		return "amd64", nil
	case 183:
		return "arm64", nil
	default:
		return "", errors.New("UNSUPPORTED_CORE_ARCHITECTURE")
	}
}
