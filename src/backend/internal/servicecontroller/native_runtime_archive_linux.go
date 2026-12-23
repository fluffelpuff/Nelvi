//go:build linux

package servicecontroller

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const nativeRuntimeRecoveryDirectory = "/run/nelvi-native-images/recovery"
const maxNativeRuntimeArchiveBytes int64 = 4 << 30

func nativeRecoveryOwned(info os.FileInfo, mode os.FileMode, dir bool) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Uid == 0 && info.Mode().Perm() == mode && ((dir && info.IsDir()) || (!dir && info.Mode().IsRegular()))
}

func openNativeRecoveryFile(path string) (*os.File, error) {
	// The existing coordination directory is already root-owned and locked;
	// the controller has only a readonly mount of the entire directory.
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !nativeRecoveryOwned(before, 0600, false) {
		return nil, errNativeRuntimeBaseIdentity
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) || !nativeRecoveryOwned(after, 0600, false) {
		f.Close()
		return nil, errNativeRuntimeBaseIdentity
	}
	return f, nil
}

// Validate the exact Docker save manifest and config digest in addition to
// the host's archive checksum, before allowing Docker to import any tags.
func verifyNativeRecoveryArchive(ctx context.Context, file io.ReadSeeker, expected, ref, proof string) error {
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(file, maxNativeRuntimeArchiveBytes+1))
	if err != nil || n <= 0 || n > maxNativeRuntimeArchiveBytes || hex.EncodeToString(h.Sum(nil)) != proof {
		return errNativeRuntimeBaseIdentity
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return errNativeRuntimeBaseIdentity
	}
	digest := strings.TrimPrefix(expected, "sha256:")
	tr := tar.NewReader(file)
	var manifest []byte
	configPath := ""
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return errNativeRuntimeBaseIdentity
		}
		name := strings.TrimPrefix(header.Name, "./")
		switch name {
		case "manifest.json":
			if manifest != nil || header.Typeflag != tar.TypeReg || header.Size <= 0 || header.Size > 1<<20 {
				return errNativeRuntimeBaseIdentity
			}
			manifest, err = io.ReadAll(io.LimitReader(tr, 1<<20))
			if err != nil {
				return errNativeRuntimeBaseIdentity
			}
		case "blobs/sha256/" + digest, digest + ".json":
			if configPath != "" || header.Typeflag != tar.TypeReg || header.Size <= 0 || header.Size > 4<<20 {
				return errNativeRuntimeBaseIdentity
			}
			ch := sha256.New()
			if _, err := io.Copy(ch, tr); err != nil || hex.EncodeToString(ch.Sum(nil)) != digest {
				return errNativeRuntimeBaseIdentity
			}
			configPath = name
		}
	}
	var records []struct {
		Config   string
		RepoTags []string
	}
	if json.Unmarshal(manifest, &records) != nil || len(records) != 1 || configPath == "" || strings.TrimPrefix(records[0].Config, "./") != configPath || len(records[0].RepoTags) != 1 || records[0].RepoTags[0] != ref {
		return errNativeRuntimeBaseIdentity
	}
	return nil
}

func (c *DockerController) loadNativeRuntimeRecovery(ctx context.Context, directory, ref string) error {
	if !validNativeImageID(c.cfg.NativeRuntimeImageID) {
		return errNativeRuntimeBaseIdentity
	}
	path := filepath.Join(directory, strings.TrimPrefix(c.cfg.NativeRuntimeImageID, "sha256:"))
	for _, p := range []string{directory, path} {
		info, err := os.Lstat(p)
		if os.IsNotExist(err) {
			return errNativeRuntimeBaseUnavailable
		}
		if err != nil || !nativeRecoveryOwned(info, 0700, true) {
			return errNativeRuntimeBaseIdentity
		}
	}
	proofFile, err := openNativeRecoveryFile(filepath.Join(path, "image.sha256"))
	if err != nil {
		if os.IsNotExist(err) {
			return errNativeRuntimeBaseUnavailable
		}
		return errNativeRuntimeBaseIdentity
	}
	proofBytes, err := io.ReadAll(io.LimitReader(proofFile, 66))
	proofFile.Close()
	proof := strings.TrimSuffix(string(proofBytes), "\n")
	if err != nil || !containerIDPattern.MatchString(proof) {
		return errNativeRuntimeBaseIdentity
	}
	archivePath := filepath.Join(path, "image.tar")
	archive, err := openNativeRecoveryFile(archivePath)
	if err != nil {
		if os.IsNotExist(err) {
			return errNativeRuntimeBaseUnavailable
		}
		return errNativeRuntimeBaseIdentity
	}
	defer archive.Close()
	if err = verifyNativeRecoveryArchive(ctx, archive, c.cfg.NativeRuntimeImageID, ref, proof); err != nil {
		return err
	}
	// Verify the exact same immutable file is still selected under the root-owned
	// readonly directory and same daemon-wide lock, then import through Docker.
	before, err := archive.Stat()
	if err != nil {
		return errNativeRuntimeBaseIdentity
	}
	after, err := os.Lstat(archivePath)
	if err != nil || !os.SameFile(before, after) || !nativeRecoveryOwned(after, 0600, false) {
		return errNativeRuntimeBaseIdentity
	}
	if _, err = c.RuntimeReadiness(ctx); err != nil {
		return errNativeRuntimeBaseUnavailable
	}
	if _, err = c.runner.Run(ctx, c.cfg.TempDir, "image", "load", "--input", archivePath); err != nil {
		return errNativeRuntimeBaseUnavailable
	}
	if _, err = c.RuntimeReadiness(ctx); err != nil {
		return errNativeRuntimeBaseUnavailable
	}
	return nil
}
