//go:build linux

package networkgateway

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"
	"time"
)

// Same DEV retention horizon and record count as protected runtime logs.
// Only the latest claim per canonical scope is retained. The gateway is the
// only writer; the Controller receives the existing volume read-only.
const gatewayEvidenceLimit = 1024
const gatewayEvidenceBytes = 2048
const gatewayEvidenceRetention = 7 * 24 * time.Hour
const gatewayEvidenceDir = ".diagnostics"

var gatewayEvidenceName = regexp.MustCompile(`^[a-f0-9]{64}\.json$`)
var gatewayEvidenceTemp = regexp.MustCompile(`^\.pending-[0-9]+$`)

func gatewayEvidenceFile(kind, id string) string {
	hash := sha256.Sum256([]byte(kind + "\x00" + id))
	return hex.EncodeToString(hash[:]) + ".json"
}

type gatewayEvidenceStore struct {
	mu       sync.Mutex
	dir      string
	identity os.FileInfo
	active   map[string]bool
}

func openGatewayEvidenceStore(root string) (*gatewayEvidenceStore, error) {
	if _, err := gatewayDirIdentity(root); err != nil {
		return nil, err
	}
	dir := filepath.Join(root, gatewayEvidenceDir)
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return nil, err
	}
	st, err := gatewayDirIdentity(dir)
	if err != nil {
		return nil, err
	}
	s := &gatewayEvidenceStore{dir: dir, identity: st, active: map[string]bool{}}
	if err = s.prune(time.Now().UTC(), true); err != nil {
		return nil, err
	}
	if err = syncGatewayEvidenceDir(root); err != nil {
		return nil, err
	}
	return s, nil
}

func syncGatewayEvidenceDir(dir string) error {
	fd, err := syscall.Open(dir, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), dir)
	defer f.Close()
	return f.Sync()
}

func safeGatewayEvidenceFile(st os.FileInfo) bool {
	v, ok := st.Sys().(*syscall.Stat_t)
	return ok && st.Mode().IsRegular() && st.Mode().Perm() == 0600 && v.Uid == 0 && v.Gid == 0 && v.Nlink == 1 && st.Size() <= gatewayEvidenceBytes
}

func readGatewayEvidenceFile(path string) (*NativeGatewayEvidence, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !safeGatewayEvidenceFile(st) {
		return nil, errors.New("P10_GATEWAY_EVIDENCE_UNSAFE")
	}
	raw, err := io.ReadAll(io.LimitReader(f, gatewayEvidenceBytes+1))
	if err != nil || len(raw) > gatewayEvidenceBytes {
		return nil, errors.New("P10_GATEWAY_EVIDENCE_BOUND")
	}
	var e NativeGatewayEvidence
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&e) != nil || d.Decode(new(any)) != io.EOF || e.ValidateFor(e.Kind, e.ID) != nil || filepath.Base(path) != gatewayEvidenceFile(e.Kind, e.ID) {
		return nil, errors.New("P10_GATEWAY_EVIDENCE_INVALID")
	}
	return &e, nil
}

func (s *gatewayEvidenceStore) check() error {
	st, err := gatewayDirIdentity(s.dir)
	if err != nil || !os.SameFile(s.identity, st) {
		return errors.New("P10_GATEWAY_EVIDENCE_DIRECTORY_CHANGED")
	}
	return nil
}

// Prune only verified records and owned crash leftovers, never arbitrary
// names or active claims. Do not silently overwrite evidence on corruption.
func (s *gatewayEvidenceStore) prune(now time.Time, startup bool) error {
	if err := s.check(); err != nil {
		return err
	}
	f, err := os.Open(s.dir)
	if err != nil {
		return err
	}
	defer f.Close()
	entries, err := f.ReadDir(gatewayEvidenceLimit + 2)
	if err != nil && err != io.EOF {
		return err
	}
	if len(entries) > gatewayEvidenceLimit+1 {
		return errors.New("P10_GATEWAY_EVIDENCE_CAPACITY")
	}
	count := 0
	for _, entry := range entries {
		name := entry.Name()
		p := filepath.Join(s.dir, name)
		if startup && gatewayEvidenceTemp.MatchString(name) {
			st, err := os.Lstat(p)
			if err != nil || !safeGatewayEvidenceFile(st) {
				return errors.New("P10_GATEWAY_EVIDENCE_UNSAFE")
			}
			if err = os.Remove(p); err != nil {
				return err
			}
			continue
		}
		if !gatewayEvidenceName.MatchString(name) {
			return errors.New("P10_GATEWAY_EVIDENCE_UNSAFE")
		}
		e, err := readGatewayEvidenceFile(p)
		if err != nil {
			return err
		}
		if !s.active[name] && now.Sub(e.ObservedAt) >= gatewayEvidenceRetention {
			if err = os.Remove(p); err != nil {
				return err
			}
			continue
		}
		count++
	}
	if count > gatewayEvidenceLimit {
		return errors.New("P10_GATEWAY_EVIDENCE_CAPACITY")
	}
	return syncGatewayEvidenceDir(s.dir)
}

func (s *gatewayEvidenceStore) write(e NativeGatewayEvidence) error {
	if err := s.check(); err != nil {
		return err
	}
	if err := e.ValidateFor(e.Kind, e.ID); err != nil {
		return err
	}
	name := gatewayEvidenceFile(e.Kind, e.ID)
	p := filepath.Join(s.dir, name)
	if _, err := readGatewayEvidenceFile(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	raw, err := json.Marshal(e)
	if err != nil || len(raw) > gatewayEvidenceBytes {
		return errors.New("P10_GATEWAY_EVIDENCE_BOUND")
	}
	f, err := os.CreateTemp(s.dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err = f.Write(raw); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = s.check(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), p); err != nil {
		return err
	}
	return syncGatewayEvidenceDir(s.dir)
}

func (s *gatewayEvidenceStore) begin(e NativeGatewayEvidence) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.prune(e.ObservedAt, false); err != nil {
		return err
	}
	name := gatewayEvidenceFile(e.Kind, e.ID)
	if s.active[name] {
		return errors.New("P10_GATEWAY_EVIDENCE_ALREADY_ACTIVE")
	}
	if _, err := os.Lstat(filepath.Join(s.dir, name)); os.IsNotExist(err) {
		entries, err := os.ReadDir(s.dir)
		if err != nil {
			return err
		}
		if len(entries) >= gatewayEvidenceLimit {
			return errors.New("P10_GATEWAY_EVIDENCE_CAPACITY")
		}
	} else if err != nil {
		return err
	}
	if err := s.write(e); err != nil {
		return err
	}
	s.active[name] = true
	return nil
}

func (s *gatewayEvidenceStore) update(e NativeGatewayEvidence) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	name := gatewayEvidenceFile(e.Kind, e.ID)
	if !s.active[name] {
		return errors.New("P10_GATEWAY_EVIDENCE_NOT_ACTIVE")
	}
	if e.Final {
		defer delete(s.active, name)
	}
	return s.write(e)
}

func (s *gatewayEvidenceStore) pruneRetained(now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prune(now, false)
}

// Read from the private existing control volume, never from a guest socket or
// caller path. No directory is created by the read-only Controller.
func ReadNativeGatewayEvidence(kind, id string) (*NativeGatewayEvidence, error) {
	return readNativeGatewayEvidence(NativeGatewayDir, kind, id)
}
func readNativeGatewayEvidence(root, kind, id string) (*NativeGatewayEvidence, error) {
	if !validGatewayEvidenceID(kind, id) {
		return nil, errors.New("P10_GATEWAY_EVIDENCE_INVALID")
	}
	rootInfo, err := gatewayDirIdentity(root)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(root, gatewayEvidenceDir)
	dirInfo, err := gatewayDirIdentity(dir)
	if err != nil {
		return nil, err
	}
	e, err := readGatewayEvidenceFile(filepath.Join(dir, gatewayEvidenceFile(kind, id)))
	currentRoot, rootErr := gatewayDirIdentity(root)
	currentDir, dirErr := gatewayDirIdentity(dir)
	if rootErr != nil || dirErr != nil || !os.SameFile(rootInfo, currentRoot) || !os.SameFile(dirInfo, currentDir) {
		return nil, errors.New("P10_GATEWAY_EVIDENCE_DIRECTORY_CHANGED")
	}
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if e.ValidateFor(kind, id) != nil {
		return nil, errors.New("P10_GATEWAY_EVIDENCE_INVALID")
	}
	if time.Since(e.ObservedAt) >= gatewayEvidenceRetention {
		return nil, nil
	}
	return e, nil
}
