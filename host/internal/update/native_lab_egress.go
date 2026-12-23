//go:build nelvi_native_lab

package update

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"nelvi.host/internal/hostpath"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func (l *nativeLab) guardPath() string { return "/run/" + l.name + "-egress" }

func (l *nativeLab) guardCommand(op, digest string, detached bool) error {
	if e := l.check(); e != nil {
		return e
	}
	script, e := hostpath.SafeFile(filepath.Join(l.root, "host/tools/native-lab-egress.sh"))
	if e != nil {
		return e
	}
	args := []string{"exec"}
	if detached {
		args = append(args, "-d")
	}
	args = append(args, l.outer, "bash", "-c", string(script), "nelvi-lab-egress", op, l.guardPath(), labDigest([]byte(l.daemon)), digest)
	_, e = l.cli.RunHost(l.ctx, args...)
	return e
}

func (l *nativeLab) setupGuard() error {
	stage, e := os.MkdirTemp("", "nelvi-lab-egress-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(stage)
	path := filepath.Join(stage, "agent")
	if e = l.prepareAgentBinary(path); e != nil {
		return e
	}
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	h := sha256.New()
	_, e = io.Copy(h, f)
	f.Close()
	if e != nil {
		return e
	}
	digest := fmt.Sprintf("%x", h.Sum(nil))
	if e = l.guardCommand("prepare", digest, false); e != nil {
		return fmt.Errorf("lab Egress prepare: %w", e)
	}
	if e = l.check(); e != nil {
		return e
	}
	if _, e = l.cli.RunHost(l.ctx, "cp", path, l.outer+":"+l.guardPath()+"/incoming"); e != nil {
		return fmt.Errorf("lab Egress copy: %w", e)
	}
	if e = l.guardCommand("install", digest, false); e != nil {
		return fmt.Errorf("lab Egress install: %w", e)
	}
	if e = l.guardCommand("run", digest, true); e != nil {
		return fmt.Errorf("lab Egress launch: %w", e)
	}
	if e = l.guardCommand("wait", digest, false); e != nil {
		return errors.New("lab Egress agent not ready; existing guard may be unavailable")
	}
	fmt.Println("NATIVE_LAB_EGRESS_AGENT_READY sha256=" + digest)
	return l.check()
}

func (l *nativeLab) stopGuard() error { return l.guardCommand("stop", strings.Repeat("0", 64), false) }

func (l *nativeLab) verifyGatewayMount(c labContainer) error {
	if !c.labGuard {
		return errors.New("lab Gateway still uses production agent; rebuild")
	}
	if e := l.check(); e != nil {
		return e
	}
	return verifyDinDEgressMountAt(l.ctx, l.cli, c.ID, l.guardPath())
}

// A distributed, source-matched binary is also the production Docker build
// input. A modified DEV tree uses the same canonical compiler recipe.
func (l *nativeLab) prepareAgentBinary(dst string) error {
	if l.arch != "amd64" && l.arch != "arm64" {
		return errors.New("unsupported Egress architecture")
	}
	source, err := exec.CommandContext(l.ctx, "bash", filepath.Join(l.root, "host/tools/source-digest.sh")).Output()
	if err != nil {
		return err
	}
	proof, err := hostpath.SafeFile(filepath.Join(l.root, "bin/nelvi-source.sha256"))
	if err == nil && strings.TrimSpace(string(proof)) == strings.TrimSpace(string(source)) {
		name := "nelvi-native-egress-linux-" + l.arch
		manifest, err := hostpath.SafeFile(filepath.Join(l.root, "bin/nelvi-native-egress.sha256"))
		if err != nil {
			return err
		}
		expected := ""
		for _, line := range strings.Split(string(manifest), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 && fields[1] == name {
				if expected != "" {
					return errors.New("duplicate Egress binary proof")
				}
				expected = fields[0]
			}
		}
		path := filepath.Join(l.root, "bin", name)
		// NoSymlinkPath validates directory paths, not regular files.
		if err = hostpath.NoSymlinkPath(filepath.Dir(path)); err != nil {
			return err
		}
		const maxAgentSize = 16 << 20 // same bound as the managed Egress inputs
		st, err := os.Lstat(path)
		if err != nil {
			return err
		}
		valid := func(info os.FileInfo) bool {
			return info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 && info.Size() > 0 && info.Size() <= maxAgentSize
		}
		if !valid(st) {
			return errors.New("unsafe Egress binary file")
		}
		fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		f := os.NewFile(uintptr(fd), path)
		defer f.Close()
		opened, err := f.Stat()
		if err != nil || !valid(opened) || !os.SameFile(st, opened) {
			return errors.New("Egress binary changed during open")
		}
		data, err := io.ReadAll(io.LimitReader(f, maxAgentSize+1))
		if err != nil {
			return err
		}
		if int64(len(data)) != opened.Size() || len(data) > maxAgentSize {
			return errors.New("Egress binary changed during read")
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != expected {
			return errors.New("Egress binary checksum mismatch")
		}
		return os.WriteFile(dst, data, 0700)
	}
	cmd := exec.CommandContext(l.ctx, "sh", filepath.Join(l.root, "host/tools/build-egress.sh"), l.arch, dst)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}
