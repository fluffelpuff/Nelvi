package sandbox

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"
	"unsafe"
)

// Local publication evidence, not a Core admission or wire contract. The
// resolution ID already binds the signed artifact, repositories and packages.
type apkPublication struct {
	Version              int
	Revision, RootDigest string
	Budget               apkWorkspaceBudget
}

// Persist the exact canonical resolution beside the existing root integrity
// receipt. The external install receipt stays unchanged; no second store.
type apkPublicationRecord struct {
	apkPublication
	Plan APKRevisionPlan
}

const apkPublicationMetadataMax = 1 << 20

type apkRootEntry struct {
	Path, Kind, Link, Digest string
	Mode                     uint32
	Size                     int64
}

// Reject extended metadata rather than silently publishing capabilities, ACLs,
// overlay whiteouts or other attributes with unverified semantics.
func noAPKXattrs(path string) error {
	p, err := syscall.BytePtrFromString(path)
	if err != nil {
		return err
	}
	n, _, errno := syscall.Syscall(syscall.SYS_LLISTXATTR, uintptr(unsafe.Pointer(p)), 0, 0)
	if errno != 0 {
		return errno
	}
	if n != 0 {
		return errors.New("P4_ROOT_EXTENDED_METADATA")
	}
	return nil
}

// With the installer stopped, copy its bounded tree without following links.
// A published lower is manager-owned, never owned by an individual mapping.
// File permissions are not broadened. Setuid/setgid on mapped regular files
// and directories are discarded only during the fresh copy. The immutable
// destination (including subsequent revalidation) must have neither bit.
// Hardlinks are materialized as independent files and charged to the budget.
func apkRootTree(ctx context.Context, src, dst string, mapping *Mapping, budget apkWorkspaceBudget) (string, error) {
	if budget.Bytes == 0 || budget.Inodes == 0 {
		return "", errors.New("P4_ROOT_BUDGET_REQUIRED")
	}
	h := sha256.New()
	enc := json.NewEncoder(h)
	var count, bytes uint64
	var dirs []struct {
		path string
		mode os.FileMode
	}
	err := filepath.WalkDir(src, func(path string, d os.DirEntry, walkErr error) (result error) {
		// Local publication diagnostics identify the entry without forwarding
		// package-controlled paths over the fixed-code manager API.
		defer func() {
			if result != nil {
				if rel, e := filepath.Rel(src, path); e == nil {
					result = fmt.Errorf("%w: entry=%q", result, rel)
				}
			}
		}()
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil || !utf8.ValidString(rel) {
			return errors.New("P4_ROOT_PATH")
		}
		st, err := d.Info()
		if err != nil {
			return err
		}
		s, ok := st.Sys().(*syscall.Stat_t)
		if !ok {
			return errors.New("P4_ROOT_STAT")
		}
		if mapping != nil {
			within := func(n uint32) bool { return n >= mapping.Base && uint64(n) < uint64(mapping.Base)+mappingSize }
			if !within(s.Uid) || !within(s.Gid) {
				return errors.New("P4_ROOT_FOREIGN_OWNER")
			}
		} else if s.Uid != 0 || s.Gid != 0 {
			return errors.New("P4_ROOT_OWNER")
		}
		if st.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 &&
			(mapping == nil || dst == "" || !(st.Mode().IsRegular() || st.IsDir())) {
			return errors.New("P4_ROOT_PRIVILEGE_BITS")
		}
		if mapping != nil {
			if dst == "" {
				return errors.New("P4_ROOT_EXTENDED_METADATA")
			}
			err = apkStagingXattrs(path, st.Mode(), *mapping)
		} else {
			err = noAPKXattrs(path)
		}
		if err != nil {
			return err
		}
		if count >= budget.Inodes {
			return errors.New("P4_ROOT_INODE_BUDGET")
		}
		count++
		// Perm excludes all special bits. Only the existing directory sticky
		// bit rule below is retained; never inherit setuid/setgid on the copy.
		mode := st.Mode().Perm() &^ 0222
		if rel == "." {
			if !st.IsDir() {
				return errors.New("P4_ROOT_NOT_DIRECTORY")
			}
			mode = 0555
		}
		if st.IsDir() {
			mode |= st.Mode() & os.ModeSticky
		}
		e := apkRootEntry{Path: rel, Mode: uint32(mode)}
		out := filepath.Join(dst, rel)
		switch {
		case st.IsDir():
			e.Kind = "directory"
			if dst != "" {
				if err = os.Mkdir(out, 0700); err != nil {
					return err
				}
				dirs = append(dirs, struct {
					path string
					mode os.FileMode
				}{out, mode})
			}
		case st.Mode().IsRegular():
			e.Kind = "file"
			e.Size = st.Size()
			if st.Size() < 0 || uint64(st.Size()) > budget.Bytes-bytes {
				return errors.New("P4_ROOT_BYTE_BUDGET")
			}
			bytes += uint64(st.Size())
			if mapping == nil && s.Nlink != 1 {
				return errors.New("P4_ROOT_EXTERNAL_LINK")
			}
			fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
			if err != nil {
				return err
			}
			f := os.NewFile(uintptr(fd), path)
			defer f.Close()
			actual, err := f.Stat()
			if err != nil || !os.SameFile(st, actual) || actual.Size() != st.Size() {
				return errors.New("P4_ROOT_FILE_CHANGED")
			}
			fh := sha256.New()
			var writer io.Writer = fh
			var target *os.File
			if dst != "" {
				target, err = os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
				if err != nil {
					return err
				}
				defer target.Close()
				writer = io.MultiWriter(fh, target)
			}
			n, err := io.Copy(writer, io.LimitReader(apkContextReader{ctx, f}, st.Size()+1))
			if err != nil {
				return err
			}
			if n != st.Size() {
				return errors.New("P4_ROOT_FILE_CHANGED")
			}
			if target != nil {
				if err = target.Chmod(mode); err != nil {
					return err
				}
				if err = target.Sync(); err != nil {
					return err
				}
				if err = target.Close(); err != nil {
					return err
				}
			}
			e.Digest = fmt.Sprintf("%x", fh.Sum(nil))
		case st.Mode()&os.ModeSymlink != 0:
			e.Kind = "symlink"
			e.Mode = 0777
			e.Link, err = os.Readlink(path)
			if err != nil {
				return err
			}
			if !utf8.ValidString(e.Link) {
				return errors.New("P4_ROOT_LINK_ENCODING")
			}
			if uint64(len(e.Link)) > budget.Bytes-bytes {
				return errors.New("P4_ROOT_BYTE_BUDGET")
			}
			bytes += uint64(len(e.Link))
			if dst != "" {
				if err = os.Symlink(e.Link, out); err != nil {
					return err
				}
			}
		default:
			return errors.New("P4_ROOT_SPECIAL_FILE")
		}
		if mapping == nil && st.Mode()&os.ModeSymlink == 0 && st.Mode() != mode|st.Mode().Type() {
			return errors.New("P4_ROOT_WRITABLE_OR_UNSUPPORTED_MODE")
		}
		return enc.Encode(e)
	})
	if err != nil {
		return "", err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		d := dirs[i]
		if err = os.Chmod(d.path, d.mode); err != nil {
			return "", err
		}
		if err = syncAPKDir(d.path); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)), ctx.Err()
}

// Failed publication evidence survives the disposable workspace cleanup.
// Use the existing private, bounded, per-attempt diagnostic store. Do not
// transmit raw paths or errors to the Controller and never change a receipt.
func recordAPKPublicationFailure(root, session string, cause error) error {
	if cause == nil {
		return nil
	}
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	f, err := openRawDiagnostic(root, fmt.Sprintf("%s-apk-publish-%x-create", session, nonce))
	if err != nil {
		return err
	}
	line := fmt.Sprintf("[nelvi: immutable APK publication failed]\nerror=%q\n", cause.Error())
	if len(line) > rawDiagnosticLimit {
		const suffix = "\n[nelvi: diagnostic truncated]\n"
		line = line[:rawDiagnosticLimit-len(suffix)] + suffix
	}
	_, err = io.WriteString(f, line)
	return errors.Join(err, f.Sync(), f.Close())
}
func syncAPKDir(path string) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}

func apkRevisionDir(root string, r Request, makeDirs bool) (string, error) {
	if !appID.MatchString(r.App) || !digest.MatchString(r.Revision) {
		return "", errors.New("P4_ROOT_ID")
	}
	if err := privateDir(root); err != nil {
		return "", err
	}
	p := root
	for _, part := range []string{"apps", r.App, "revisions"} {
		p = filepath.Join(p, part)
		if makeDirs {
			if err := os.Mkdir(p, 0700); err != nil && !os.IsExist(err) {
				return "", err
			}
		}
		if err := privateDir(p); err != nil {
			return "", err
		}
	}
	return filepath.Join(p, r.Revision), nil
}

func noAPKRevisionMounts(root, dir string) error {
	raw, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return err
	}
	if err = checkAPKWorkspaceParent(string(raw), root, dir); err != nil {
		return err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) > 4 && (f[4] == dir || strings.HasPrefix(f[4], dir+"/")) {
			return errors.New("P4_ROOT_FOREIGN_MOUNT")
		}
	}
	return nil
}

// The exclusive temporary directory and metadata are on the managed volume.
// No active revision pointer is changed here. A duplicate is rejected rather
// than replacing an already installed root.
func publishAPKTree(ctx context.Context, root string, r Request, source string, budget apkWorkspaceBudget, plan APKRevisionPlan, beforeCommit func() error) (_ apkPublication, result error) {
	var out apkPublication
	canonical, err := plan.canonical()
	if err != nil {
		return out, err
	}
	id, err := canonical.RevisionID()
	if err != nil || id != r.Revision || canonical.App != r.App {
		return out, errors.New("P4_ROOT_PLAN_MISMATCH")
	}
	dest, err := apkRevisionDir(root, r, true)
	if err != nil {
		return out, err
	}
	if _, err = os.Lstat(dest); !os.IsNotExist(err) {
		return out, errors.New("P4_REVISION_EXISTS")
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dest), ".install-")
	if err != nil {
		return out, err
	}
	// This directory is exclusively created here; the stopped installer never
	// sees it. Remove only the exact owned uncommitted copy on failure.
	identity, err := ownedDirectory(tmp)
	if err != nil {
		return out, err
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		actual, e := ownedDirectory(tmp)
		if e != nil || actual != identity || (root == managedRoot && noAPKRevisionMounts(root, tmp) != nil) {
			result = errors.Join(result, errors.New("P4_WORKSPACE_RECOVERY_REQUIRED"))
			return
		}
		result = errors.Join(result, os.RemoveAll(tmp))
	}()
	sum, err := apkRootTree(ctx, source, filepath.Join(tmp, "rootfs"), &r.Mapping, budget)
	if err != nil {
		return out, err
	}
	got, err := apkRootTree(ctx, filepath.Join(tmp, "rootfs"), "", nil, budget)
	if err != nil {
		return out, fmt.Errorf("P4_ROOT_COPY_MISMATCH: %w", err)
	}
	if got != sum {
		return out, errors.New("P4_ROOT_COPY_MISMATCH")
	}
	if err = validateAPKLaunchRoot(filepath.Join(tmp, "rootfs"), canonical); err != nil {
		return out, err
	}
	out = apkPublication{Version: 1, Revision: r.Revision, RootDigest: sum, Budget: budget}
	metadata, err := json.Marshal(apkPublicationRecord{apkPublication: out, Plan: canonical})
	if err != nil || len(metadata) > apkPublicationMetadataMax {
		return apkPublication{}, errors.New("P4_ROOT_PUBLICATION_METADATA")
	}
	f, err := os.OpenFile(filepath.Join(tmp, "publication.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0400)
	if err != nil {
		return apkPublication{}, err
	}
	_, err = f.Write(metadata)
	if err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err == nil {
		err = ce
	}
	if err != nil {
		return apkPublication{}, err
	}
	if err = syncAPKDir(tmp); err != nil {
		return apkPublication{}, err
	}
	if err = ctx.Err(); err != nil {
		return apkPublication{}, err
	}
	if beforeCommit == nil {
		return apkPublication{}, errors.New("P4_ROOT_RELEASE_REQUIRED")
	}
	if err = beforeCommit(); err != nil {
		return apkPublication{}, err
	}
	if _, err = os.Lstat(dest); !os.IsNotExist(err) {
		return apkPublication{}, errors.New("P4_REVISION_EXISTS")
	}
	if err = os.Rename(tmp, dest); err != nil {
		return apkPublication{}, err
	}
	committed = true
	if err = syncAPKDir(filepath.Dir(dest)); err != nil {
		return apkPublication{}, err
	}
	return out, nil
}

func readAPKPublishedTree(ctx context.Context, dir, revision string) (apkPublication, error) {
	p, err := readAPKPublicationRecord(ctx, dir, revision)
	return p.apkPublication, err
}

func readAPKPublicationRecord(ctx context.Context, dir, revision string) (apkPublicationRecord, error) {
	var empty apkPublicationRecord
	if err := privateDir(dir); err != nil {
		return empty, err
	}
	fd, err := syscall.Open(filepath.Join(dir, "publication.json"), syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return empty, err
	}
	f := os.NewFile(uintptr(fd), "publication.json")
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return empty, err
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok || s.Uid != 0 || s.Gid != 0 || s.Nlink != 1 || !st.Mode().IsRegular() || st.Mode().Perm() != 0400 || st.Size() > apkPublicationMetadataMax {
		return empty, errors.New("P4_ROOT_PUBLICATION_METADATA")
	}
	raw, err := io.ReadAll(io.LimitReader(f, apkPublicationMetadataMax+1))
	if err != nil || len(raw) > apkPublicationMetadataMax {
		return empty, errors.New("P4_ROOT_PUBLICATION_METADATA")
	}
	var p apkPublicationRecord
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&p) != nil || dec.Decode(new(any)) != io.EOF || p.Version != 1 || p.Revision != revision || !digest.MatchString(p.RootDigest) || p.Budget.Bytes == 0 || p.Budget.Inodes == 0 || p.Budget.Bytes > 1<<63-1 || p.Budget.Inodes > 1<<63-1 {
		return empty, errors.New("P4_ROOT_PUBLICATION_METADATA")
	}
	id, err := p.Plan.RevisionID()
	if err != nil || id != revision {
		return empty, errors.New("P4_ROOT_PLAN_MISMATCH")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		return empty, errors.New("P4_ROOT_PUBLICATION_LAYOUT")
	}
	sum, err := apkRootTree(ctx, filepath.Join(dir, "rootfs"), "", nil, p.Budget)
	if err != nil {
		return empty, err
	}
	if sum != p.RootDigest {
		return empty, errors.New("P4_ROOT_INTEGRITY_MISMATCH")
	}
	return p, ctx.Err()
}
func verifyAPKPublishedTree(ctx context.Context, dir, revision string) error {
	_, err := readAPKPublishedTree(ctx, dir, revision)
	return err
}

func verifyAPKRevision(ctx context.Context, r Request) error {
	dir, err := apkRevisionDir(managedRoot, r, false)
	if err != nil {
		return err
	}
	if err = noAPKRevisionMounts(managedRoot, dir); err != nil {
		return err
	}
	record, err := readAPKPublicationRecord(ctx, dir, r.Revision)
	if err != nil {
		return err
	}
	if r.Graphical {
		if err = RequireAPKRuntimeClosure(record.Plan); err != nil {
			return err
		}
		return validateAPKLaunchRoot(filepath.Join(dir, "rootfs"), record.Plan)
	}
	return nil
}
