package filestore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type LocalBlobStore struct {
	root     string
	gcMu     sync.Mutex
	gcCursor string
}

type BlobReader interface {
	io.Reader
	io.Seeker
	io.Closer
	Stat() (os.FileInfo, error)
}

// BlobStore is Nelvi's content-addressed binary storage port. Implementations
// must preserve SHA-256 blob keys and seekable reads so the File Service can
// keep one data-plane contract for local disks and object storage.
type BlobStore interface {
	Put(r io.Reader, maxBytes int64) (PutResult, error)
	Open(key string) (BlobReader, error)
	Delete(key string) error
	Health(context.Context) error
	GarbageCollect(context.Context, BlobDeletionGuard, GCOptions) (GCResult, error)
	Backend() string
}

type PutResult struct {
	SHA256  string
	BlobKey string
	Size    int64
	Prefix  []byte
}

type GCOptions struct {
	Before time.Time
	Limit  int
}

// BlobDeletionGuard authorizes and executes a deletion while its reference
// authority remains locked. A false result means the object was preserved.
type BlobDeletionGuard func(key string, remove func() error) (deleted bool, err error)

type GCResult struct {
	Scanned int
	Deleted int
	HasMore bool
}

func NewLocalBlobStore(root string) (*LocalBlobStore, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, errors.New("blob root is required")
	}
	if err := os.MkdirAll(filepath.Join(root, "sha256"), 0700); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(root, "tmp"), 0700); err != nil {
		return nil, err
	}
	return &LocalBlobStore{root: root}, nil
}

func (b *LocalBlobStore) Backend() string { return "local" }

func (b *LocalBlobStore) Put(r io.Reader, maxBytes int64) (PutResult, error) {
	if maxBytes <= 0 {
		return PutResult{}, errors.New("maxBytes must be positive")
	}
	temp, err := os.CreateTemp(filepath.Join(b.root, "tmp"), "upload-*")
	if err != nil {
		return PutResult{}, err
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	h := sha256.New()
	prefix := make([]byte, 0, 512)
	writer := io.MultiWriter(temp, h)
	buf := make([]byte, 64*1024)
	var total int64
	for {
		n, readErr := r.Read(buf)
		if n > 0 {
			if total+int64(n) > maxBytes {
				temp.Close()
				return PutResult{}, fmt.Errorf("file exceeds %d bytes", maxBytes)
			}
			if len(prefix) < 512 {
				take := n
				if take > 512-len(prefix) {
					take = 512 - len(prefix)
				}
				prefix = append(prefix, buf[:take]...)
			}
			if _, err := writer.Write(buf[:n]); err != nil {
				temp.Close()
				return PutResult{}, err
			}
			total += int64(n)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			temp.Close()
			return PutResult{}, readErr
		}
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return PutResult{}, err
	}
	if err := temp.Close(); err != nil {
		return PutResult{}, err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	final := b.pathFor(sum)
	if _, err := os.Stat(final); err == nil {
		return PutResult{SHA256: sum, BlobKey: sum, Size: total, Prefix: prefix}, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return PutResult{}, err
	}
	if err := os.MkdirAll(filepath.Dir(final), 0700); err != nil {
		return PutResult{}, err
	}
	if err := os.Rename(tempName, final); err != nil {
		if _, statErr := os.Stat(final); statErr == nil {
			return PutResult{SHA256: sum, BlobKey: sum, Size: total, Prefix: prefix}, nil
		}
		return PutResult{}, err
	}
	if err := os.Chmod(final, 0600); err != nil {
		return PutResult{}, err
	}
	return PutResult{SHA256: sum, BlobKey: sum, Size: total, Prefix: prefix}, nil
}

func (b *LocalBlobStore) Open(key string) (BlobReader, error) {
	if !validKey(key) {
		return nil, errors.New("invalid blob key")
	}
	return os.Open(b.pathFor(key))
}
func (b *LocalBlobStore) Delete(key string) error {
	if !validKey(key) {
		return errors.New("invalid blob key")
	}
	err := os.Remove(b.pathFor(key))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
func (b *LocalBlobStore) Root() string { return b.root }
func (b *LocalBlobStore) pathFor(key string) string {
	return filepath.Join(b.root, "sha256", key[:2], key[2:])
}
func validKey(key string) bool {
	if len(key) != 64 {
		return false
	}
	_, err := hex.DecodeString(key)
	return err == nil
}

// Health verifies that the local blob backend root is available.
func (b *LocalBlobStore) Health(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Stat(b.root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("blob root is not a directory")
	}
	return nil
}

func (b *LocalBlobStore) GarbageCollect(ctx context.Context, guardedDelete BlobDeletionGuard, opts GCOptions) (GCResult, error) {
	if guardedDelete == nil {
		return GCResult{}, errors.New("blob garbage collection requires reference resolver")
	}
	if opts.Limit <= 0 {
		opts.Limit = 256
	}
	b.gcMu.Lock()
	defer b.gcMu.Unlock()
	root := filepath.Join(b.root, "sha256")
	result := GCResult{}
	stop := errors.New("gc limit reached")
	lastCursor := b.gcCursor
	err := filepath.WalkDir(root, func(p string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if lastCursor != "" && rel <= lastCursor {
			return nil
		}
		parts := strings.Split(rel, "/")
		if len(parts) != 2 {
			return nil
		}
		key := parts[0] + parts[1]
		if !validKey(key) {
			return nil
		}
		result.Scanned++
		b.gcCursor = rel
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if opts.Before.IsZero() || info.ModTime().Before(opts.Before) {
			deleted, err := guardedDelete(key, func() error {
				if err := ctx.Err(); err != nil {
					return err
				}
				return b.Delete(key)
			})
			if err != nil {
				return err
			}
			if deleted {
				result.Deleted++
			}
		}
		if result.Scanned >= opts.Limit {
			result.HasMore = true
			return stop
		}
		return nil
	})
	if errors.Is(err, stop) {
		return result, nil
	}
	if err == nil {
		b.gcCursor = ""
		result.HasMore = false
	}
	return result, err
}
