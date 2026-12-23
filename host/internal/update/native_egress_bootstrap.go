package update

import (
	"context"
	"errors"
	"io"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// The bootstrap inventory uses the exact existing supervisor argument format.
// It is explicit outer-host operator authority, not inferred from DinD routes.
// After installation the canonical installed arguments remain authoritative.
const nativeEgressBootstrapInventory = "/etc/nelvi/native-egress.arguments"
const nativeEgressAuthorityDirectory = "/etc/nelvi/native-egress.authority"
const nativeEgressSystemdUnit = "/etc/systemd/system/nelvi-native-egress.service"

func readNativeEgressBootstrap(path string, owner uint32) ([]string, error) {
	if err := hostpath.NoSymlinkPath(filepath.Dir(path)); err != nil {
		return nil, err
	}
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// The immediate inventory directory and file must be controlled by the
	// outer host operator. No file from a release or app can opt in.
	parent, err := os.Lstat(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	p, ok := parent.Sys().(*syscall.Stat_t)
	if !ok || p.Uid != owner || !parent.IsDir() || parent.Mode().Perm()&0022 != 0 {
		return nil, errors.New("NATIVE_EGRESS_BOOTSTRAP_DIRECTORY_UNTRUSTED")
	}
	valid := func(info os.FileInfo) bool {
		raw, ok := info.Sys().(*syscall.Stat_t)
		return ok && raw.Uid == owner && info.Mode().IsRegular() && info.Mode().Perm() == 0600 && info.Size() > 0 && info.Size() <= 256<<10
	}
	if !valid(st) {
		return nil, errors.New("NATIVE_EGRESS_BOOTSTRAP_INVENTORY_UNTRUSTED")
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !valid(opened) || !os.SameFile(st, opened) {
		return nil, errors.New("NATIVE_EGRESS_BOOTSTRAP_INVENTORY_CHANGED")
	}
	data, err := io.ReadAll(io.LimitReader(f, (256<<10)+1))
	if err != nil || int64(len(data)) != opened.Size() {
		return nil, errors.New("NATIVE_EGRESS_BOOTSTRAP_INVENTORY_CHANGED")
	}
	current, err := os.Lstat(path)
	if err != nil || !valid(current) || !os.SameFile(opened, current) || !opened.ModTime().Equal(current.ModTime()) {
		return nil, errors.New("NATIVE_EGRESS_BOOTSTRAP_INVENTORY_CHANGED")
	}
	args := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(args) < 4 || len(args) > 4099 {
		return nil, errors.New("NATIVE_EGRESS_BOOTSTRAP_INVENTORY_INVALID")
	}
	for _, arg := range args {
		if arg == "" || len(arg) > 255 || strings.TrimSpace(arg) != arg || strings.ContainsAny(arg, "\x00\r\t ") {
			return nil, errors.New("NATIVE_EGRESS_BOOTSTRAP_INVENTORY_INVALID")
		}
	}
	return args, nil
}

// ProvisionNativeEgressHost is only a first-install adapter for the existing
// managed service. It never replaces an installed service, enters a remote
// daemon's namespace, synthesizes an inventory, or opens an inner-only gate.
// The existing installer owns its host lock and refuses foreign resources.
// Call before the existing managed mount planning, never during recovery.
func ProvisionNativeEgressHost(ctx context.Context, cli engine.Client, root, release string) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	if _, err := os.Lstat(nativeEgressSystemdUnit); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	// No explicit inventory: retain the ordinary image-only installation.
	// A remote selection must not consume or validate the local inventory.
	_, authorityErr := os.Lstat(nativeEgressAuthorityDirectory)
	_, inventoryErr := os.Lstat(nativeEgressBootstrapInventory)
	if os.IsNotExist(authorityErr) && os.IsNotExist(inventoryErr) {
		return nil
	}
	local, err := LocalNativeEgressEngine(ctx, cli)
	if err != nil || !local {
		return err
	}
	if authorityErr != nil && !os.IsNotExist(authorityErr) {
		return authorityErr
	}
	var args []string
	if os.IsNotExist(authorityErr) {
		if inventoryErr != nil {
			return inventoryErr
		}
		args, err = readNativeEgressBootstrap(nativeEgressBootstrapInventory, 0)
		if err != nil || len(args) == 0 {
			return err
		}
	}
	script, err := nativeEgressHostScript(root, release)
	if err != nil {
		return err
	}
	// A first guard must not disrupt an existing consumer. Existing managed
	// services still go through their normal shared maintenance/reconcile path.
	if err = checkNativeEgressConsumers(ctx, cli); err != nil {
		return err
	}
	if authorityErr == nil {
		daemon, e := cli.DaemonHost(ctx)
		if e != nil {
			return e
		}
		if e = runNativeEgressHostScript(ctx, script, "--install-authority", daemon); e != nil {
			return e
		}
		return managedHostCommand(ctx, root, release, "--verify-managed")
	}
	// The canonical script validates the packaged agent hash, CIDRs, DNS,
	// interface, root/systemd, tools and firewall prerequisites before install.
	if err = runNativeEgressHostScript(ctx, script, "--check", args...); err != nil {
		return err
	}
	if err = runNativeEgressHostScript(ctx, script, "--install", args...); err != nil {
		return err
	}
	return managedHostCommand(ctx, root, release, "--verify-managed")
}
