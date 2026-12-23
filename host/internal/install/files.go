package install

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"nelvi.host/internal/update"
	"os"
	"path/filepath"
	"time"
)

func prepareInstanceFiles(home, base, final, release string, envRaw []byte, egressGID uint32, engineName string, nativeDisabled, terminalDisabled bool) error {
	releaseDir := filepath.Join(home, "shared", "releases", release)
	distribution := filepath.Join(releaseDir, "distribution")
	if st, err := os.Lstat(distribution); err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return errors.New("STAGED_DISTRIBUTION_MISSING")
	}
	active := filepath.Join(base, "artifacts", "distributions", "active")
	if err := copyTree(distribution, active); err != nil {
		return err
	}
	runtimeDir := filepath.Join(base, "runtime")
	if err := os.WriteFile(filepath.Join(runtimeDir, "active-release"), []byte(release+"\n"), 0444); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(runtimeDir, update.FrontendLocationFile), []byte(update.FrontendLocation), 0444); err != nil {
		return err
	}
	link := filepath.Join(runtimeDir, "live-frontend")
	_ = os.Remove(link)
	if err := os.Symlink("/nelvi/releases/"+release+"/frontend", link); err != nil {
		return err
	}
	runtimeEnv := fmt.Sprintf("NELVI_ENGINE_RELEASE_DIR=\"%s\"\nNELVI_ENGINE_SHARED_RELEASES_DIR=\"%s\"\nNELVI_ENGINE_INSTANCE_DIR=\"%s\"\n",
		releaseDir, filepath.Join(home, "shared", "releases"), final)
	if err := os.WriteFile(filepath.Join(runtimeDir, "runtime-host.env"), []byte(runtimeEnv), 0444); err != nil {
		return err
	}
	h := sha256.Sum256([]byte(update.FrontendLocation))
	plan := map[string]any{
		"schema": "nelvi.host-runtime-plan/v1", "instance": filepath.Base(final), "engine": engineName, "release": release,
		"workerConfigSha256": hex.EncodeToString(h[:]), "createdAt": time.Now().UTC().Format(time.RFC3339Nano),
	}
	plan["nativeRuntimeDisabled"] = nativeDisabled
	plan["terminalRuntimeDisabled"] = terminalDisabled
	if !nativeDisabled {
		plan["managedNativeProvider"] = true
		plan["nativeRuntimeContract"] = "nelvi.native-runtime/v2"
	}
	if egressGID != 0 && !nativeDisabled {
		plan["managedNativeEgress"] = true
	}
	if err := writeJSON(filepath.Join(runtimeDir, "host-plan.json"), plan, 0444); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(base, "config", "deployment.env"), envRaw, 0600)
}

func copyTree(src, dst string) error {
	if err := os.Mkdir(dst, 0700); err != nil {
		return err
	}
	count := 0
	var total int64
	dirs := []string{dst}
	err := filepath.WalkDir(src, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == src {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return errors.New("DISTRIBUTION_SYMLINK_REJECTED")
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if entry.IsDir() {
			dirs = append(dirs, target)
			return os.Mkdir(target, 0700)
		}
		if !entry.Type().IsRegular() {
			return errors.New("UNSAFE_DISTRIBUTION_ASSET")
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		count++
		total += info.Size()
		if count > 10000 || total > 2<<30 {
			return errors.New("DISTRIBUTION_TOO_LARGE")
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0444)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(out, in)
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := os.Chmod(dirs[i], 0555); err != nil {
			return err
		}
	}
	return nil
}

func writeJSON(path string, value any, mode os.FileMode) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(path, raw, mode); err != nil {
		return err
	}
	return os.Chmod(path, mode)
}

// persistInstallLaunch uses the existing launch record as the durable evidence
// for the shared first-install maintenance. A failed operation retains it.
func persistInstallLaunch(path string, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".launch-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err = f.Write(append(raw, '\n')); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(tmp, path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
