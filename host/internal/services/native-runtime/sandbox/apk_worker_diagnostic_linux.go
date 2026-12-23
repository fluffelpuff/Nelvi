package sandbox

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const apkWorkerDiagnosticLimit = 16 << 10

type apkWorkerDiagnostic struct {
	read, write *os.File
	sink        *os.File
	done        chan struct{}
	mu          sync.Mutex
	tail        []byte
	retained    int
	overflow    bool
	storageErr  error
	finishOnce  sync.Once
	code        string
}

// A direct guest can inherit the pipe. Drain independently of the guest
// command completion, and never expose its output over the provider transport.
func newAPKWorkerDiagnostic(sink ...*os.File) (*apkWorkerDiagnostic, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	d := &apkWorkerDiagnostic{read: r, write: w, done: make(chan struct{})}
	if len(sink) > 0 {
		d.sink = sink[0]
	}
	go func() {
		defer close(d.done)
		if _, e := io.Copy(d, r); e != nil {
			d.mu.Lock()
			d.storageErr = errors.Join(d.storageErr, e)
			d.mu.Unlock()
		}
	}()
	return d, nil
}
func (d *apkWorkerDiagnostic) Write(p []byte) (int, error) {
	n := len(p)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.sink != nil && n > rawDiagnosticLimit-d.retained {
		d.overflow = true
	}
	if d.sink != nil && d.storageErr == nil && d.retained < rawDiagnosticLimit {
		count := min(n, rawDiagnosticLimit-d.retained)
		written, e := d.sink.Write(p[:count])
		d.retained += written
		if e != nil {
			d.storageErr = e
		} else if written != count {
			d.storageErr = io.ErrShortWrite
		}
	}
	if n >= apkWorkerDiagnosticLimit {
		d.tail = append(d.tail[:0], p[n-apkWorkerDiagnosticLimit:]...)
		return n, nil
	}
	if overflow := len(d.tail) + n - apkWorkerDiagnosticLimit; overflow > 0 {
		copy(d.tail, d.tail[overflow:])
		d.tail = d.tail[:len(d.tail)-overflow]
	}
	d.tail = append(d.tail, p...)
	return n, nil
}

// Keep the exact spec (or bounded head/tail with full identity for large
// dependency sets) in the existing local create record, not the classifier
// tail or the transport. Never limit valid APK arguments to the log budget.
// This is called before spawning the direct worker.
func (d *apkWorkerDiagnostic) recordOCIContext(raw []byte, evidence, filesystem string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.sink == nil || d.retained != 0 {
		return errors.New("P4_WORKER_DIAGNOSTIC_UNAVAILABLE")
	}
	const specLimit = rawDiagnosticLimit / 2
	context := raw
	if len(raw) > specLimit {
		marker := []byte("\n[nelvi: OCI spec middle omitted; hash covers complete config]\n")
		head := (specLimit - len(marker)) / 2
		context = append(append(append([]byte(nil), raw[:head]...), marker...), raw[len(raw)-(specLimit-len(marker)-head):]...)
	}
	const filesystemLimit = 4096
	if len(filesystem) > filesystemLimit {
		filesystem = filesystem[:filesystemLimit] + "\n[nelvi: filesystem evidence truncated]\n"
	}
	header := []byte(fmt.Sprintf("[nelvi: OCI context %s bytes=%d]\n%s\n[nelvi: root and mount evidence]\n%s\n[nelvi: direct bootstrap / execution output]\n", evidence, len(raw), context, filesystem))
	if len(header) > rawDiagnosticLimit-apkWorkerDiagnosticLimit-128 {
		return errors.New("P4_WORKER_DIAGNOSTIC_UNAVAILABLE")
	}
	n, err := d.sink.Write(header)
	d.retained = n
	if err == nil && n != len(header) {
		err = io.ErrShortWrite
	}
	d.storageErr = errors.Join(d.storageErr, err, d.sink.Sync())
	return d.storageErr
}
func (d *apkWorkerDiagnostic) finish() string {
	d.finishOnce.Do(func() {
		_ = d.write.Close()
		select {
		case <-d.done:
		case <-time.After(2 * time.Second):
			_ = d.read.Close()
			<-d.done
		}
		_ = d.read.Close()
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.sink != nil {
			// Preserve the original beginning and final error even when noisy output
			// exceeds the fixed cap. Never expand the protected file beyond 64 KiB.
			if d.overflow && d.storageErr == nil {
				marker := []byte("\n[nelvi: middle output omitted]\n")
				end := append(marker, d.tail...)
				_, e := d.sink.WriteAt(end, int64(rawDiagnosticLimit-len(end)))
				d.storageErr = errors.Join(d.storageErr, e)
			}
			d.storageErr = errors.Join(d.storageErr, d.sink.Sync(), d.sink.Close())
		}
		d.code = classifyAPKWorkerDiagnostic(string(d.tail))
	})
	return d.code
}

// Fixed diagnostic hints, not raw strings or assertions about kernel errno.
// Specific operations take precedence over generic permission/mount wording.
func classifyAPKWorkerDiagnostic(raw string) string {
	// Debug lines mention successful mount/cgroup/seccomp operations. Prefer
	// the final structured runc error, and otherwise ignore debug/info lines.
	// Only the fixed code crosses the transport.
	var terminal, other []string
	for _, line := range strings.Split(strings.ToLower(raw), "\n") {
		switch {
		case strings.Contains(line, "level=error "), strings.Contains(line, "level=fatal "):
			terminal = append(terminal, line)
		case apkInstallProgressLine(line):
		case strings.Contains(line, "level=debug "), strings.Contains(line, "level=info "), strings.Contains(line, "level=warning "):
		default:
			other = append(other, line)
		}
	}
	text := strings.Join(other, "\n")
	if len(terminal) != 0 {
		text = terminal[len(terminal)-1]
	}
	switch {
	case strings.Contains(text, "join container mntns") && strings.Contains(text, "setns") && strings.Contains(text, "invalid argument"):
		return "P4_WORKER_DIAG_MOUNT_SETNS_EINVAL"
	case strings.Contains(text, "mount source thread") || strings.Contains(text, "mount remapping thread"):
		return "P4_WORKER_DIAG_MOUNT_REMAP"
	case strings.Contains(text, "failed to set xattrs") || strings.Contains(text, "p4_worker_diag_xattr") || strings.Contains(text, "failed to set extended attributes"):
		return "P4_WORKER_DIAG_XATTR"
	case strings.Contains(text, "script exited with error"):
		return "P4_WORKER_DIAG_PACKAGE_SCRIPT"
	case strings.Contains(text, "no space left") || strings.Contains(text, "disk quota exceeded"):
		return "P4_WORKER_DIAG_NO_SPACE"
	case strings.Contains(text, "seccomp") || strings.Contains(text, "bad system call"):
		return "P4_WORKER_DIAG_SECCOMP"
	case strings.Contains(text, "untrusted signature") || strings.Contains(text, "bad signature") || strings.Contains(text, "signature verification"):
		return "P4_WORKER_DIAG_SIGNATURE"
	case strings.Contains(text, "unable to read database state") || strings.Contains(text, "failed to open apk database") || strings.Contains(text, "unable to create database") || strings.Contains(text, "unable to lock database"):
		return "P4_WORKER_DIAG_DATABASE"
	case strings.Contains(text, "unable to select packages") || strings.Contains(text, "unsatisfiable constraints") || strings.Contains(text, "no such package"):
		return "P4_WORKER_DIAG_DEPENDENCY"
	case strings.Contains(text, "pivot_root") || strings.Contains(text, "pivot root") || strings.Contains(text, "pivotroot"):
		return "P4_WORKER_DIAG_PIVOT_ROOT"
	case strings.Contains(text, "cgroup"):
		return "P4_WORKER_DIAG_CGROUP"
	case strings.Contains(text, "bind mount") || strings.Contains(text, "bind-mount") || strings.Contains(text, "bindmount") || strings.Contains(text, "/install/input") || strings.Contains(text, "/install/rootfs"):
		return "P4_WORKER_DIAG_BIND_MOUNT"
	case strings.Contains(text, "mounting rootfs") || strings.Contains(text, "mount rootfs") || strings.Contains(text, "rootfs mount") || strings.Contains(text, "rootfs propagation") || strings.Contains(text, "root filesystem"):
		return "P4_WORKER_DIAG_ROOTFS"
	case strings.Contains(text, "mount"):
		return "P4_WORKER_DIAG_MOUNT"
	case strings.Contains(text, "permission denied") || strings.Contains(text, "operation not permitted"):
		return "P4_WORKER_DIAG_PERMISSION"
	case strings.Contains(text, "exec format error") || strings.Contains(text, "executable file not found"):
		return "P4_WORKER_DIAG_EXEC"
	case text != "":
		return "P4_WORKER_DIAG_OTHER"
	default:
		return ""
	}
}

func apkWorkerPhase(p apkInstallPreparation, args []string) string {
	for _, stage := range []struct {
		name string
		args []string
	}{{"resolve", p.resolveArgs}, {"verify", p.verifyArgs}, {"initdb", p.initArgs}, {"solve", p.solveArgs}, {"install", p.installArgs}} {
		if len(stage.args) > 0 && equalAPKArgs(stage.args, args) {
			return stage.name
		}
	}
	return ""
}

// One unique pair per worker attempt. Successful attempts are removed; failed
// attempts survive workspace cleanup in the canonical private diagnostic store.
func openAPKWorkerDiagnostics(root, id, phase string) (create, cleanup *apkWorkerDiagnostic, err error) {
	var nonce [8]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return nil, nil, err
	}
	prefix := fmt.Sprintf("%s-apk-%s-%x-", id, phase, nonce)
	open := func(stage string) (*apkWorkerDiagnostic, error) {
		f, e := openRawDiagnostic(root, prefix+stage)
		if e != nil {
			return nil, e
		}
		d, e := newAPKWorkerDiagnostic(f)
		if e != nil {
			_ = f.Close()
			return nil, e
		}
		return d, nil
	}
	create, err = open("create")
	if err != nil {
		return nil, nil, err
	}
	cleanup, err = open("cleanup")
	if err != nil {
		create.finish()
		_ = create.discard()
		return nil, nil, err
	}
	return create, cleanup, nil
}
func (d *apkWorkerDiagnostic) discard() error {
	if d.sink == nil {
		return nil
	}
	path := d.sink.Name()
	if err := checkRawDiagnostic(path); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	return syncAPKDir(filepath.Dir(path))
}
func finishAPKWorkerDiagnostics(create, cleanup *apkWorkerDiagnostic, primaryFailed bool, cleanupErr error, result *error) {
	primaryCode, cleanupCode := create.finish(), cleanup.finish()
	if create.storageErr != nil || cleanup.storageErr != nil {
		*result = errors.Join(*result, errors.New("P4_WORKER_DIAGNOSTIC_UNAVAILABLE"))
	}
	if primaryFailed && primaryCode != "" {
		*result = errors.Join(*result, errors.New(primaryCode))
	}
	if cleanupErr != nil {
		*result = errors.Join(*result, fmt.Errorf("P4_WORKER_RECOVERY_REQUIRED: %w", cleanupErr))
	}
	if cleanupErr != nil && cleanupCode != "" {
		*result = errors.Join(*result, errors.New(strings.Replace(cleanupCode, "P4_WORKER_DIAG_", "P4_WORKER_CLEANUP_DIAG_", 1)))
	}
	if *result == nil {
		if e := errors.Join(create.discard(), cleanup.discard()); e != nil {
			*result = errors.New("P4_WORKER_DIAGNOSTIC_UNAVAILABLE")
		}
	}
}
