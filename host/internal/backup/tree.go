package backup

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// archiveDirectory writes root with its modes, owners and symbolic links.
// Sockets and other special files are runtime state and are left out.
func archiveDirectory(output io.Writer, root string, skip []string) error {
	writer := tar.NewWriter(output)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if slices.Contains(skip, rel) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		link := ""
		if info.Mode()&os.ModeSymlink != 0 {
			if link, err = os.Readlink(path); err != nil {
				return err
			}
		} else if !info.Mode().IsRegular() && !info.IsDir() {
			return nil
		}
		header, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return err
		}
		header.Name, header.Uname, header.Gname = rel, "", ""
		header.Format = tar.FormatPAX
		if err = writer.WriteHeader(header); err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()
		_, err = io.Copy(writer, file)
		return err
	})
	if err != nil {
		return err
	}
	return writer.Close()
}

func ownerOf(path string) (Owner, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return Owner{}, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return Owner{}, errors.New("BACKUP_OWNER_UNKNOWN")
	}
	return Owner{UID: int(stat.Uid), GID: int(stat.Gid)}, nil
}

// foreign returns id, or -1 (unchanged) when it is the backing up operator's.
func foreign(id, operator int) int {
	if id == operator {
		return -1
	}
	return id
}

// extractDirectory restores an archive into the existing directory target.
// All access goes through os.Root, so no entry can leave that directory.
// skip receives the content of the named entries instead of writing them.
func extractDirectory(input io.Reader, target string, operator Owner, skip map[string]*[]byte) error {
	root, err := os.OpenRoot(target)
	if err != nil {
		return err
	}
	defer root.Close()
	reader := tar.NewReader(input)
	type owned struct {
		name string
		mode fs.FileMode
		uid  int
		gid  int
	}
	// Directory modes apply last: a sealed directory could not be filled.
	var directories []owned
	own := func(name string, uid, gid int) error {
		uid, gid = foreign(uid, operator.UID), foreign(gid, operator.GID)
		info, err := root.Lstat(name)
		if err != nil {
			return err
		}
		if stat, ok := info.Sys().(*syscall.Stat_t); ok && (uid >= 0 && int(stat.Uid) != uid || gid >= 0 && int(stat.Gid) != gid) {
			if err = root.Lchown(name, uid, gid); err != nil {
				return fmt.Errorf("RESTORE_OWNER_NOT_PERMITTED: %s needs owner %d:%d: %w", name, uid, gid, err)
			}
		}
		return nil
	}
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := filepath.FromSlash(strings.TrimSuffix(header.Name, "/"))
		if !filepath.IsLocal(name) {
			return errors.New("RESTORE_ARCHIVE_PATH_INVALID")
		}
		mode := header.FileInfo().Mode() & (fs.ModePerm | fs.ModeSetgid | fs.ModeSticky)
		if content, ok := skip[header.Name]; ok {
			if *content, err = io.ReadAll(io.LimitReader(reader, 1<<20)); err != nil {
				return err
			}
			continue
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err = root.Mkdir(name, 0700); name != "." && err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
			directories = append(directories, owned{name, mode, header.Uid, header.Gid})
		case tar.TypeSymlink:
			if err = root.Symlink(header.Linkname, name); err != nil {
				return err
			}
			// A link's own owner has no effect on access.
		case tar.TypeReg:
			file, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			_, err = io.Copy(file, reader)
			if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
				return err
			}
			if err = own(name, header.Uid, header.Gid); err != nil {
				return err
			}
			if err = root.Chmod(name, mode); err != nil {
				return err
			}
		default:
			return errors.New("RESTORE_ARCHIVE_ENTRY_UNSUPPORTED")
		}
	}
	for i := len(directories) - 1; i >= 0; i-- {
		d := directories[i]
		if err = own(d.name, d.uid, d.gid); err != nil {
			return err
		}
		if err = root.Chmod(d.name, d.mode); err != nil {
			return err
		}
	}
	return nil
}
