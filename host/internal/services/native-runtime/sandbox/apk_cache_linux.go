package sandbox

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// Cache objects are keyed by their expected SHA-256, not by package names or
// caller paths. They are bytes only, never independent authorization evidence.
// The caller supplies an explicit acquisition budget. No shared cache eviction
// or removal is performed here. The managed cache is inaccessible to guests.
func apkCacheDir(root string) (string, error) {
	if err := privateDir(root); err != nil {
		return "", err
	}
	cache := filepath.Join(root, "cache")
	if err := privateDir(cache); err != nil {
		return "", err
	}
	dir := filepath.Join(cache, "apk-sha256")
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return "", err
	}
	if err := privateDir(dir); err != nil {
		return "", err
	}
	return dir, nil
}

// readAPKBlob opens only a manager-owned regular, read-only object. A malicious
// or corrupted existing cache entry is rejected, never replaced or trusted.
func readAPKBlob(dir, id string) (*os.File, error) {
	if !digest.MatchString(id) {
		return nil, errors.New("P4_INVALID_BLOB_DIGEST")
	}
	fd, err := syscall.Open(filepath.Join(dir, id), syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), id)
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok || s.Uid != 0 || !st.Mode().IsRegular() || st.Mode().Perm() != 0400 || s.Nlink != 1 {
		f.Close()
		return nil, errors.New("P4_UNSAFE_CACHE_OBJECT")
	}
	return f, nil
}

type apkContextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r apkContextReader) Read(b []byte) (int, error) {
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	return r.r.Read(b)
}

func copyAPKBlob(ctx context.Context, dst io.Writer, src io.Reader, id string, max int64) error {
	if !digest.MatchString(id) || max <= 0 || max == int64(^uint64(0)>>1) {
		return errors.New("P4_INVALID_BLOB_BOUND")
	}
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(dst, h), io.LimitReader(apkContextReader{ctx, src}, max+1))
	if e != nil {
		return e
	}
	if n == 0 || n > max || fmt.Sprintf("%x", h.Sum(nil)) != id {
		return errors.New("P4_BLOB_DIGEST_OR_SIZE_MISMATCH")
	}
	return ctx.Err()
}

// cacheAPKBlob publishes only verified bytes, atomically and without replacing
// another object. Source is a trusted acquisition stream, not app input.
func cacheAPKBlob(ctx context.Context, root, id string, src io.Reader, max int64) error {
	if !digest.MatchString(id) || src == nil {
		return errors.New("P4_INVALID_BLOB")
	}
	dir, e := apkCacheDir(root)
	if e != nil {
		return e
	}
	check := func() error {
		f, e := readAPKBlob(dir, id)
		if e != nil {
			return e
		}
		defer f.Close()
		return copyAPKBlob(ctx, io.Discard, f, id, max)
	}
	if e = check(); e == nil {
		return nil
	} else if !os.IsNotExist(e) {
		return e
	}
	f, e := os.CreateTemp(dir, ".staging-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if e = copyAPKBlob(ctx, f, src, id, max); e != nil {
		return e
	}
	if e = f.Chmod(0400); e != nil {
		return e
	}
	if e = f.Sync(); e != nil {
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	// Link is exclusive (no rename over existing data). Remove the temporary
	// link before validating the published object; caller holds manager lock.
	if e = os.Link(f.Name(), filepath.Join(dir, id)); e != nil {
		return e
	}
	if e = os.Remove(f.Name()); e != nil {
		return e
	}
	d, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer d.Close()
	if e = d.Sync(); e != nil {
		return e
	}
	return check()
}

// stageAPKInputs copies and re-hashes the exact pinned objects into an exclusive
// job directory. The caller must own the job and hold the manager lock. This
// does not validate APK signatures or mark a revision available. Partial staging
// is retained for owned recovery; existing jobs are not adopted or overwritten.
// A future isolated executor mounts only input read-only at /install/input.
func stageAPKInputs(ctx context.Context, root, job string, p APKRevisionPlan, maxBytes int64) (string, error) {
	return stageAPKInputPlan(ctx, root, job, p, maxBytes, true)
}

func stageAPKInputPlan(ctx context.Context, root, job string, p APKRevisionPlan, maxBytes int64, resolved bool) (_ string, result error) {
	c, e := p.canonicalInput(resolved)
	if e != nil {
		return "", e
	}
	if !sessionID.MatchString(job) || maxBytes <= 0 {
		return "", errors.New("P4_INVALID_STAGE_JOB")
	}
	cache, e := apkCacheDir(root)
	if e != nil {
		return "", e
	}
	stages := filepath.Join(root, "cache", "apk-staging")
	if e = os.Mkdir(stages, 0700); e != nil && !os.IsExist(e) {
		return "", e
	}
	if e = privateDir(stages); e != nil {
		return "", e
	}
	dir := filepath.Join(stages, job)
	if e = os.Mkdir(dir, 0700); e != nil {
		return "", e
	}
	identity, e := ownedDirectory(dir)
	if e != nil {
		return "", e
	}
	defer func() {
		if result == nil {
			return
		}
		actual, err := ownedDirectory(dir)
		if err != nil || actual != identity || (root == managedRoot && noAPKRevisionMounts(root, dir) != nil) {
			result = errors.Join(result, errors.New("P4_WORKSPACE_RECOVERY_REQUIRED"))
			return
		}
		result = errors.Join(result, os.RemoveAll(dir))
	}()
	for _, name := range []string{"input", "input/keys", "input/repository-keys", "input/repos", "rootfs"} {
		if e = os.Mkdir(filepath.Join(dir, name), 0700); e != nil {
			return "", e
		}
	}
	input := filepath.Join(dir, "input")
	remaining := maxBytes
	copyOne := func(id, name string) error {
		f, e := readAPKBlob(cache, id)
		if e != nil {
			return e
		}
		defer f.Close()
		st, e := f.Stat()
		if e != nil {
			return e
		}
		if st.Size() <= 0 || st.Size() > remaining {
			return errors.New("P4_STAGE_BUDGET_EXCEEDED")
		}
		out, e := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0400)
		if e != nil {
			return e
		}
		defer out.Close()
		if e = copyAPKBlob(ctx, out, f, id, st.Size()); e != nil {
			return e
		}
		if e = out.Sync(); e != nil {
			return e
		}
		if e = out.Close(); e != nil {
			return e
		}
		remaining -= st.Size()
		return nil
	}
	keys := map[string]string{}
	var repositories string
	for _, r := range c.Repositories {
		repo := filepath.Join(input, "repos", r.ID, c.Architecture)
		if e = os.MkdirAll(repo, 0700); e != nil {
			return "", e
		}
		if e = copyOne(r.IndexDigest, filepath.Join(repo, "APKINDEX.tar.gz")); e != nil {
			return "", e
		}
		repositories += "/install/input/repos/" + r.ID + "\n"
		keyDir := filepath.Join(input, "repository-keys", r.ID)
		if e = os.Mkdir(keyDir, 0700); e != nil {
			return "", e
		}
		for _, k := range r.Keys {
			if e = copyOne(k.Digest, filepath.Join(keyDir, k.Name)); e != nil {
				return "", e
			}
			if prior, ok := keys[k.Name]; ok {
				if prior != k.Digest {
					return "", errors.New("P4_CONFLICTING_REPOSITORY_KEY")
				}
				continue
			}
			if e = copyOne(k.Digest, filepath.Join(input, "keys", k.Name)); e != nil {
				return "", e
			}
			keys[k.Name] = k.Digest
		}
	}
	for _, pkg := range c.Packages {
		if e = copyOne(pkg.Digest, filepath.Join(input, "repos", pkg.Repository, c.Architecture, pkg.Name+"-"+pkg.Version+".apk")); e != nil {
			return "", e
		}
	}
	if int64(len(repositories)) > remaining {
		return "", errors.New("P4_STAGE_BUDGET_EXCEEDED")
	}
	if e = os.WriteFile(filepath.Join(input, "repositories"), []byte(repositories), 0400); e != nil {
		return "", e
	}
	return dir, nil
}

// A trusted transport supplies bytes for the pinned digest only. The runtime
// does not open repository URLs or bypass the future scoped gateway. Existing
// cache entries are revalidated and missing entries require the supplied source.
type apkBlobSource func(context.Context, string) (io.ReadCloser, error)

func acquireAPKInputs(ctx context.Context, root string, plan APKRevisionPlan, trust apkTrust, maxBytes int64, source apkBlobSource) error {
	c, err := plan.canonical()
	if err != nil {
		return err
	}
	if err = trust.check(c); err != nil {
		return err
	}
	if maxBytes <= 0 || maxBytes == int64(^uint64(0)>>1) {
		return errors.New("P4_ACQUISITION_BUDGET")
	}
	dir, err := apkCacheDir(root)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	acquire := func(id string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if seen[id] {
			return nil
		}
		f, err := readAPKBlob(dir, id)
		if os.IsNotExist(err) {
			if source == nil || maxBytes <= 0 {
				return errors.New("P4_PINNED_INPUT_UNAVAILABLE")
			}
			stream, e := source(ctx, id)
			if e != nil {
				return e
			}
			if stream == nil {
				return errors.New("P4_PINNED_INPUT_UNAVAILABLE")
			}
			e = cacheAPKBlob(ctx, root, id, stream, maxBytes)
			ce := stream.Close()
			if e != nil {
				return e
			}
			if ce != nil {
				return ce
			}
			f, err = readAPKBlob(dir, id)
		}
		if err != nil {
			return err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return err
		}
		if st.Size() <= 0 || st.Size() > maxBytes {
			return errors.New("P4_ACQUISITION_BUDGET")
		}
		if err = copyAPKBlob(ctx, io.Discard, f, id, st.Size()); err != nil {
			return err
		}
		maxBytes -= st.Size()
		seen[id] = true
		return nil
	}
	for _, repo := range c.Repositories {
		for _, k := range repo.Keys {
			if err = acquire(k.Digest); err != nil {
				return err
			}
		}
		if err = acquire(repo.IndexDigest); err != nil {
			return err
		}
	}
	for _, p := range c.Packages {
		if err = acquire(p.Digest); err != nil {
			return err
		}
	}
	return nil
}
