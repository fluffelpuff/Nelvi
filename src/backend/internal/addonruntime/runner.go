package addonruntime

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nelvi/internal/coremodel"
)

const Protocol = "nelvi.addon/1"

const (
	maxProtocolLine = 2 * 1024 * 1024
	maxAddonFiles   = 512
	maxAddonBytes   = int64(32 * 1024 * 1024)
	maxHostCalls    = 64
)

type Config struct {
	PHPBinary      string
	TempDir        string
	DefaultTimeout time.Duration
	DefaultMemory  int
	MaxConcurrent  int
}

type Invocation struct {
	BundleRoot string
	Addon      coremodel.AddonDefinition
	CommandID  string
	RequestID  string
	Input      map[string]any
	Context    map[string]any
}

type HostCall func(context.Context, string, map[string]any) (any, error)

type Result struct {
	Value    any
	Duration time.Duration
	Stderr   string
}

type Status struct {
	Protocol        string `json:"protocol"`
	PHPBinary       string `json:"phpBinary"`
	PHPAvailable    bool   `json:"phpAvailable"`
	DefaultTimeout  int64  `json:"defaultTimeoutMs"`
	DefaultMemoryMB int    `json:"defaultMemoryMb"`
	MaxConcurrent   int    `json:"maxConcurrent"`
	Active          int64  `json:"active"`
	Completed       uint64 `json:"completed"`
	Failed          uint64 `json:"failed"`
}

type Runner struct {
	cfg       Config
	semaphore chan struct{}
	active    atomic.Int64
	completed atomic.Uint64
	failed    atomic.Uint64
	mu        sync.Mutex
}

func New(cfg Config) *Runner {
	if strings.TrimSpace(cfg.PHPBinary) == "" {
		cfg.PHPBinary = "php"
	}
	if cfg.DefaultTimeout <= 0 {
		cfg.DefaultTimeout = 30 * time.Second
	}
	if cfg.DefaultMemory <= 0 {
		cfg.DefaultMemory = 128
	}
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 4
	}
	return &Runner{cfg: cfg, semaphore: make(chan struct{}, cfg.MaxConcurrent)}
}

func (r *Runner) Status() Status {
	_, err := exec.LookPath(r.cfg.PHPBinary)
	return Status{Protocol: Protocol, PHPBinary: r.cfg.PHPBinary, PHPAvailable: err == nil, DefaultTimeout: r.cfg.DefaultTimeout.Milliseconds(), DefaultMemoryMB: r.cfg.DefaultMemory, MaxConcurrent: r.cfg.MaxConcurrent, Active: r.active.Load(), Completed: r.completed.Load(), Failed: r.failed.Load()}
}

func (r *Runner) Health(ctx context.Context) error {
	path, err := exec.LookPath(r.cfg.PHPBinary)
	if err != nil {
		return fmt.Errorf("php runtime unavailable: %w", err)
	}
	cmd := exec.CommandContext(ctx, path, "-n", "-r", `echo PHP_VERSION;`)
	cmd.Env = minimalEnv("")
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("php runtime healthcheck failed: %w", err)
	}
	if strings.TrimSpace(string(out)) == "" {
		return errors.New("php runtime returned no version")
	}
	return nil
}

func (r *Runner) Invoke(parent context.Context, inv Invocation, host HostCall) (result Result, err error) {
	select {
	case r.semaphore <- struct{}{}:
	case <-parent.Done():
		return Result{}, parent.Err()
	}
	defer func() { <-r.semaphore }()
	r.active.Add(1)
	defer r.active.Add(-1)
	defer func() {
		if err != nil {
			r.failed.Add(1)
		} else {
			r.completed.Add(1)
		}
	}()

	if inv.Addon.Runtime != "php" || inv.Addon.Protocol != Protocol {
		return Result{}, errors.New("unsupported addon runtime/protocol")
	}
	php, err := exec.LookPath(r.cfg.PHPBinary)
	if err != nil {
		return Result{}, fmt.Errorf("php runtime unavailable: %w", err)
	}
	timeout := r.cfg.DefaultTimeout
	if inv.Addon.TimeoutMs > 0 {
		timeout = time.Duration(inv.Addon.TimeoutMs) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	sandbox, entry, err := r.prepareSandbox(inv.BundleRoot, inv.Addon.Entry)
	if err != nil {
		return Result{}, err
	}
	defer removeSandbox(sandbox)

	memory := r.cfg.DefaultMemory
	if inv.Addon.MemoryMB > 0 {
		memory = inv.Addon.MemoryMB
	}
	disabled := strings.Join([]string{
		"exec", "passthru", "shell_exec", "system", "proc_open", "popen", "pcntl_exec",
		"fsockopen", "pfsockopen", "stream_socket_client", "stream_socket_server", "socket_create", "socket_connect",
		"curl_exec", "curl_multi_exec", "mail", "file_get_contents", "file_put_contents", "fopen", "unlink", "rename", "mkdir", "rmdir", "chmod", "chown", "chgrp", "copy", "touch", "link", "symlink", "glob", "scandir", "opendir",
	}, ",")
	args := []string{
		"-n",
		"-d", "display_errors=stderr",
		"-d", "html_errors=0",
		"-d", "log_errors=1",
		"-d", "allow_url_fopen=0",
		"-d", "open_basedir=" + sandbox,
		"-d", "memory_limit=" + strconv.Itoa(memory) + "M",
		"-d", "max_execution_time=" + strconv.Itoa(max(1, int(timeout.Seconds()))) + "",
		"-d", "disable_functions=" + disabled,
		entry,
	}
	cmd := exec.CommandContext(ctx, php, args...)
	cmd.Dir = filepath.Dir(entry)
	cmd.Env = minimalEnv(filepath.Join(sandbox, "tmp"))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return Result{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, err
	}
	var stderr limitedBuffer
	stderr.max = 64 * 1024
	cmd.Stderr = &stderr

	started := time.Now()
	if err := cmd.Start(); err != nil {
		return Result{}, fmt.Errorf("start addon: %w", err)
	}
	encoder := json.NewEncoder(stdin)
	invoke := map[string]any{"protocol": Protocol, "type": "invoke", "requestId": inv.RequestID, "command": inv.CommandID, "input": inv.Input, "context": inv.Context}
	if err := encoder.Encode(invoke); err != nil {
		_ = stdin.Close()
		_ = cmd.Wait()
		return Result{}, fmt.Errorf("send addon invocation: %w", err)
	}

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), maxProtocolLine)
	hostCalls := 0
	gotResult := false
	var value any
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		if gotResult {
			_ = stdin.Close()
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return Result{}, errors.New("addon emitted protocol data after final result")
		}
		var msg struct {
			Protocol string         `json:"protocol"`
			Type     string         `json:"type"`
			ID       string         `json:"id"`
			Method   string         `json:"method"`
			Params   map[string]any `json:"params"`
			Result   any            `json:"result"`
			Error    *struct {
				Code      string `json:"code"`
				Message   string `json:"message"`
				Retryable bool   `json:"retryable,omitempty"`
			} `json:"error"`
		}
		if err := json.Unmarshal(line, &msg); err != nil {
			_ = stdin.Close()
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return Result{}, fmt.Errorf("addon emitted invalid JSONL: %w", err)
		}
		if msg.Protocol != Protocol {
			_ = stdin.Close()
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return Result{}, fmt.Errorf("addon protocol mismatch: %q", msg.Protocol)
		}
		switch msg.Type {
		case "host.call":
			hostCalls++
			if hostCalls > maxHostCalls {
				_ = stdin.Close()
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				return Result{}, errors.New("addon exceeded host call limit")
			}
			if strings.TrimSpace(msg.ID) == "" || strings.TrimSpace(msg.Method) == "" {
				return Result{}, errors.New("addon host.call requires id and method")
			}
			var response map[string]any
			if host == nil {
				response = map[string]any{"protocol": Protocol, "type": "host.result", "id": msg.ID, "error": map[string]any{"code": "HOST_CALL_UNAVAILABLE", "message": "host calls are unavailable", "retryable": false}}
			} else {
				callResult, callErr := host(ctx, msg.Method, msg.Params)
				if callErr != nil {
					response = map[string]any{"protocol": Protocol, "type": "host.result", "id": msg.ID, "error": map[string]any{"code": "HOST_CALL_FAILED", "message": callErr.Error(), "retryable": false}}
				} else {
					response = map[string]any{"protocol": Protocol, "type": "host.result", "id": msg.ID, "result": callResult}
				}
			}
			if err := encoder.Encode(response); err != nil {
				return Result{}, fmt.Errorf("send host result: %w", err)
			}
		case "result":
			if msg.Error != nil {
				_ = stdin.Close()
				_ = cmd.Wait()
				return Result{}, fmt.Errorf("addon error %s: %s", msg.Error.Code, msg.Error.Message)
			}
			value = msg.Result
			gotResult = true
		case "log":
			// Structured addon logs are intentionally not forwarded to protocol
			// clients in v1. stderr is retained only for bounded diagnostics.
		default:
			return Result{}, fmt.Errorf("unsupported addon message type %q", msg.Type)
		}
	}

	_ = stdin.Close()
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return Result{}, fmt.Errorf("addon timeout/cancelled: %w", ctx.Err())
	}
	if scanErr := scanner.Err(); scanErr != nil {
		return Result{}, fmt.Errorf("read addon output: %w", scanErr)
	}
	if waitErr != nil {
		return Result{}, fmt.Errorf("addon process failed: %w; stderr=%s", waitErr, strings.TrimSpace(stderr.String()))
	}
	if !gotResult {
		return Result{}, fmt.Errorf("addon exited without result; stderr=%s", strings.TrimSpace(stderr.String()))
	}
	return Result{Value: value, Duration: time.Since(started), Stderr: stderr.String()}, nil
}

func (r *Runner) prepareSandbox(bundleRoot, relativeEntry string) (string, string, error) {
	bundleRoot, err := filepath.Abs(bundleRoot)
	if err != nil {
		return "", "", err
	}
	entrySource, err := securePath(bundleRoot, relativeEntry)
	if err != nil {
		return "", "", err
	}
	info, err := os.Lstat(entrySource)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return "", "", errors.New("addon entry is not a regular file")
	}
	sourceRoot := filepath.Dir(entrySource)
	if strings.TrimSpace(r.cfg.TempDir) != "" {
		if err := os.MkdirAll(r.cfg.TempDir, 0o700); err != nil {
			return "", "", fmt.Errorf("create addon temp root: %w", err)
		}
	}
	root, err := os.MkdirTemp(r.cfg.TempDir, "nelvi-addon-")
	if err != nil {
		return "", "", err
	}
	cleanup := func(e error) (string, string, error) { _ = os.RemoveAll(root); return "", "", e }
	codeRoot := filepath.Join(root, "code")
	tmpRoot := filepath.Join(root, "tmp")
	if err := os.MkdirAll(codeRoot, 0o700); err != nil {
		return cleanup(err)
	}
	if err := os.MkdirAll(tmpRoot, 0o700); err != nil {
		return cleanup(err)
	}
	files := 0
	var total int64
	err = filepath.WalkDir(sourceRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			return errors.New("symlinks are not allowed in addon code")
		}
		rel, err := filepath.Rel(sourceRoot, path)
		if err != nil {
			return err
		}
		dest := filepath.Join(codeRoot, rel)
		if d.IsDir() {
			return os.MkdirAll(dest, 0o700)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("addon code contains non-regular file")
		}
		files++
		total += info.Size()
		if files > maxAddonFiles || total > maxAddonBytes {
			return errors.New("addon code exceeds sandbox limits")
		}
		src, err := os.Open(path)
		if err != nil {
			return err
		}
		defer src.Close()
		dst, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o400)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(dst, io.LimitReader(src, maxAddonBytes+1))
		closeErr := dst.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
	if err != nil {
		return cleanup(err)
	}
	_ = filepath.WalkDir(codeRoot, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(path, 0o500)
		}
		return nil
	})
	entry := filepath.Join(codeRoot, filepath.Base(entrySource))
	return root, entry, nil
}

// removeSandbox deletes a sandbox. prepareSandbox makes the code directories
// read-only (0500); without write permission on them, a process that is not
// root could not delete the files inside and would leave the sandbox behind.
func removeSandbox(root string) {
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(path, 0o700)
		}
		return nil
	})
	_ = os.RemoveAll(root)
}

func securePath(root, relative string) (string, error) {
	relative = strings.TrimSpace(relative)
	if relative == "" || filepath.IsAbs(relative) || strings.Contains(relative, "..") || strings.Contains(relative, "\\") {
		return "", errors.New("invalid addon entry path")
	}
	candidate := filepath.Join(root, filepath.Clean(relative))
	abs, err := filepath.Abs(candidate)
	if err != nil {
		return "", err
	}
	if abs != root && !strings.HasPrefix(abs, root+string(filepath.Separator)) {
		return "", errors.New("addon entry escapes bundle root")
	}
	return abs, nil
}

func minimalEnv(tmp string) []string {
	env := []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "LC_ALL=C.UTF-8", "NELVI_ADDON_PROTOCOL=" + Protocol}
	if tmp != "" {
		env = append(env, "TMPDIR="+tmp)
	}
	return env
}

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	original := len(p)
	if b.max <= 0 || b.buf.Len() >= b.max {
		return original, nil
	}
	remaining := b.max - b.buf.Len()
	if len(p) > remaining {
		p = p[:remaining]
	}
	_, _ = b.buf.Write(p)
	return original, nil
}
func (b *limitedBuffer) String() string { return b.buf.String() }
