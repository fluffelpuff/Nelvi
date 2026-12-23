//go:build linux

package networkgateway

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const ManagedEgressDir = "/run/nelvi-native-egress"
const managedEgressSocket = ManagedEgressDir + "/private/egress.sock"
const managedEgressState = ManagedEgressDir + "/guard-state"

// The root-owned supervisor publishes this only after installing its guard and
// refreshes it only after each full verification. The lease pins the generation
// and still independently pins the Unix socket. This is a DEV polling contract,
// not an atomic kernel attestation.
func ReadManagedEgressState(path string, now time.Time) (os.FileInfo, string, error) {
	bad := errors.New("managed native egress guard unavailable or stale")
	valid := func(info os.FileInfo) bool {
		if info == nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() <= 0 || info.Size() >= 256<<10 || now.Sub(info.ModTime()) > 3*time.Second || info.ModTime().After(now.Add(time.Second)) {
			return false
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		return ok && st.Uid == 0
	}
	info, err := os.Lstat(path)
	if err != nil || !valid(info) {
		return nil, "", bad
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, "", bad
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !valid(opened) || !os.SameFile(info, opened) {
		return nil, "", bad
	}
	raw, err := io.ReadAll(io.LimitReader(f, 256<<10))
	if err != nil || int64(len(raw)) != opened.Size() {
		return nil, "", bad
	}
	current, err := os.Lstat(path)
	if err != nil || !valid(current) || !os.SameFile(opened, current) || current.Size() != opened.Size() {
		return nil, "", bad
	}
	// The supervisor may refresh mtime concurrently without changing the
	// generation; the caller separately pins the inode and entire contents.
	return current, string(raw), nil
}

func ParseManagedEgressState(raw string) (netip.AddrPort, []netip.Prefix, error) {
	bad := errors.New("invalid managed native egress guard state")
	fields := strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
	if len(fields) < 3 || len(fields) > 4098 || fields[0] != "nelvi.native-egress-guard/v1" {
		return netip.AddrPort{}, nil, bad
	}
	dns, err := netip.ParseAddr(fields[1])
	if err != nil || !dns.Is4() {
		return netip.AddrPort{}, nil, bad
	}
	denied := make([]netip.Prefix, 0, len(fields)-2)
	for _, field := range fields[2:] {
		p, err := netip.ParsePrefix(field)
		if err != nil || !p.Addr().Is4() || p != p.Masked() || p.Bits() == 0 {
			return netip.AddrPort{}, nil, bad
		}
		denied = append(denied, p)
	}
	return netip.AddrPortFrom(dns, 53), denied, nil
}

func LoadManagedEgress(ctx context.Context) (netip.AddrPort, []netip.Prefix, string, func(context.Context) error, error) {
	return LoadManagedEgressAt(ctx, ManagedEgressDir)
}

// The production entry point always uses the canonical read-only mount. The
// directory parameter is private so the guard lifecycle can be tested against
// real filesystem objects without touching a running installation.
func LoadManagedEgressAt(ctx context.Context, runtimeDir string) (netip.AddrPort, []netip.Prefix, string, func(context.Context) error, error) {
	bad := errors.New("managed native egress runtime directory or socket missing")
	socketPath := filepath.Join(runtimeDir, "private", "egress.sock")
	statePath := filepath.Join(runtimeDir, "guard-state")
	dir, err := os.Lstat(runtimeDir)
	if err != nil || !dir.IsDir() || dir.Mode().Perm() != 0750 {
		return netip.AddrPort{}, nil, "", nil, bad
	}
	st, ok := dir.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != 0 {
		return netip.AddrPort{}, nil, "", nil, bad
	}
	socket, err := os.Lstat(socketPath)
	if err != nil || socket.Mode()&os.ModeSocket == 0 {
		return netip.AddrPort{}, nil, "", nil, bad
	}
	generation, raw, err := ReadManagedEgressState(statePath, time.Now())
	if err != nil {
		return netip.AddrPort{}, nil, "", nil, err
	}
	dns, denied, err := ParseManagedEgressState(raw)
	if err != nil {
		return netip.AddrPort{}, nil, "", nil, err
	}
	verify := func(check context.Context) error {
		if err := check.Err(); err != nil {
			return err
		}
		currentDir, e := os.Lstat(runtimeDir)
		if e != nil || !os.SameFile(dir, currentDir) || dir.Mode() != currentDir.Mode() {
			return bad
		}
		current, text, e := ReadManagedEgressState(statePath, time.Now())
		if e != nil || !os.SameFile(generation, current) || text != raw {
			return errors.New("managed native egress guard generation changed")
		}
		return nil
	}
	if err := verify(ctx); err != nil {
		return netip.AddrPort{}, nil, "", nil, err
	}
	return dns, denied, socketPath, verify, nil
}
