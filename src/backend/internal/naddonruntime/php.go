package naddonruntime

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const maxProtocolLine = 2 * 1024 * 1024
const maxHostCalls = 128

type PHPConfig struct {
	Binary         string
	TempDir        string
	DefaultTimeout time.Duration
	DefaultMemory  int
	MaxConcurrent  int
}

type PHPStatus struct {
	Protocol        string `json:"protocol"`
	Binary          string `json:"binary"`
	Available       bool   `json:"available"`
	DefaultTimeout  int64  `json:"defaultTimeoutMs"`
	DefaultMemoryMB int    `json:"defaultMemoryMb"`
	MaxConcurrent   int    `json:"maxConcurrent"`
	Active          int64  `json:"active"`
	Completed       uint64 `json:"completed"`
	Failed          uint64 `json:"failed"`
}

type PHPExecutor struct {
	cfg       PHPConfig
	sem       chan struct{}
	active    atomic.Int64
	completed atomic.Uint64
	failed    atomic.Uint64
}

func NewPHPExecutor(cfg PHPConfig) *PHPExecutor {
	if strings.TrimSpace(cfg.Binary) == "" {
		cfg.Binary = "php"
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
	return &PHPExecutor{cfg: cfg, sem: make(chan struct{}, cfg.MaxConcurrent)}
}

func (e *PHPExecutor) Supports(runtime, protocol string) bool {
	return strings.EqualFold(strings.TrimSpace(runtime), "php") && strings.TrimSpace(protocol) == Protocol
}

func (e *PHPExecutor) Status() PHPStatus {
	_, err := exec.LookPath(e.cfg.Binary)
	return PHPStatus{Protocol: Protocol, Binary: e.cfg.Binary, Available: err == nil, DefaultTimeout: e.cfg.DefaultTimeout.Milliseconds(), DefaultMemoryMB: e.cfg.DefaultMemory, MaxConcurrent: e.cfg.MaxConcurrent, Active: e.active.Load(), Completed: e.completed.Load(), Failed: e.failed.Load()}
}

func (e *PHPExecutor) Invoke(parent context.Context, inv Invocation, host HostCall) (result any, execErr error) {
	if inv.Addon.Document == nil || inv.Addon.Document.Addon == nil {
		return nil, errors.New("NAR addon definition is missing")
	}
	spec := inv.Addon.Document.Addon
	if !e.Supports(spec.Runtime, spec.Protocol) {
		return nil, fmt.Errorf("unsupported NAR addon runtime/protocol %s/%s", spec.Runtime, spec.Protocol)
	}
	entry, ok := inv.Addon.Document.Resource(spec.Entry)
	if !ok || entry.Type != "php" {
		return nil, errors.New("NAR addon PHP entry resource is unavailable")
	}
	select {
	case e.sem <- struct{}{}:
	case <-parent.Done():
		return nil, parent.Err()
	}
	defer func() { <-e.sem }()
	e.active.Add(1)
	defer e.active.Add(-1)
	defer func() {
		if execErr != nil {
			e.failed.Add(1)
		} else {
			e.completed.Add(1)
		}
	}()

	php, err := exec.LookPath(e.cfg.Binary)
	if err != nil {
		return nil, fmt.Errorf("php runtime unavailable: %w", err)
	}
	timeout := e.cfg.DefaultTimeout
	if spec.TimeoutMs > 0 {
		timeout = time.Duration(spec.TimeoutMs) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	if strings.TrimSpace(e.cfg.TempDir) != "" {
		if err := os.MkdirAll(e.cfg.TempDir, 0o700); err != nil {
			return nil, err
		}
	}
	sandbox, err := os.MkdirTemp(e.cfg.TempDir, "nelvi-naddon-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(sandbox)
	entryPath := filepath.Join(sandbox, "addon.php")
	if err := os.WriteFile(entryPath, entry.Content, 0o600); err != nil {
		return nil, err
	}
	memory := e.cfg.DefaultMemory
	if spec.MemoryMB > 0 {
		memory = int(spec.MemoryMB)
	}
	disabled := strings.Join([]string{"exec", "passthru", "shell_exec", "system", "proc_open", "popen", "pcntl_exec", "fsockopen", "pfsockopen", "stream_socket_client", "stream_socket_server", "socket_create", "socket_connect", "curl_exec", "curl_multi_exec", "mail", "file_get_contents", "file_put_contents", "fopen", "unlink", "rename", "mkdir", "rmdir", "chmod", "chown", "chgrp", "copy", "touch", "link", "symlink", "glob", "scandir", "opendir"}, ",")
	args := []string{"-n", "-d", "display_errors=stderr", "-d", "html_errors=0", "-d", "log_errors=1", "-d", "allow_url_fopen=0", "-d", "open_basedir=" + sandbox, "-d", "memory_limit=" + strconv.Itoa(memory) + "M", "-d", "max_execution_time=" + strconv.Itoa(max(1, int(timeout.Seconds()))), "-d", "disable_functions=" + disabled, entryPath}
	cmd := exec.CommandContext(ctx, php, args...)
	cmd.Dir = sandbox
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C", "LC_ALL=C", "HOME=" + sandbox, "TMPDIR=" + sandbox}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr limitedBuffer
	stderr.max = 64 * 1024
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	encoder := json.NewEncoder(stdin)
	message := map[string]any{
		"protocol": Protocol, "type": "invoke", "kind": inv.Kind, "operation": inv.OperationID, "handler": inv.Handler,
		"input": inv.Input, "context": map[string]any{"requestId": inv.RequestID, "bundleId": inv.Addon.BundleID, "addonId": inv.Addon.Component.ID, "organizationId": inv.OrganizationID, "userId": inv.UserID},
	}
	if inv.Event != nil {
		message["event"] = inv.Event
	}
	if err := encoder.Encode(message); err != nil {
		killAndWait(cmd, stdin)
		return nil, err
	}

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), maxProtocolLine)
	calls := 0
	gotResult := false
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var msg struct {
			Protocol, Type, ID, Method string
			Params                     map[string]any `json:"params"`
			Result                     any            `json:"result"`
			Error                      *struct {
				Code, Message string
				Retryable     bool `json:"retryable"`
			} `json:"error"`
		}
		if err := json.Unmarshal(line, &msg); err != nil {
			killAndWait(cmd, stdin)
			return nil, fmt.Errorf("addon emitted invalid JSONL: %w", err)
		}
		if msg.Protocol != Protocol {
			killAndWait(cmd, stdin)
			return nil, fmt.Errorf("addon protocol mismatch: %q", msg.Protocol)
		}
		switch msg.Type {
		case "host.call":
			calls++
			if calls > maxHostCalls {
				killAndWait(cmd, stdin)
				return nil, errors.New("addon exceeded host call limit")
			}
			if strings.TrimSpace(msg.ID) == "" || strings.TrimSpace(msg.Method) == "" {
				killAndWait(cmd, stdin)
				return nil, errors.New("addon host.call requires id and method")
			}
			response := map[string]any{"protocol": Protocol, "type": "host.result", "id": msg.ID}
			if host == nil {
				response["error"] = map[string]any{"code": "HOST_UNAVAILABLE", "message": "addon host bridge is unavailable"}
			} else if value, callErr := host(ctx, inv, msg.Method, msg.Params); callErr != nil {
				response["error"] = map[string]any{"code": "HOST_CALL_FAILED", "message": callErr.Error()}
			} else {
				response["result"] = value
			}
			if err := encoder.Encode(response); err != nil {
				killAndWait(cmd, stdin)
				return nil, err
			}
		case "result":
			if gotResult {
				killAndWait(cmd, stdin)
				return nil, errors.New("addon emitted multiple final results")
			}
			if msg.Error != nil {
				execErr = fmt.Errorf("addon error %s: %s", strings.TrimSpace(msg.Error.Code), strings.TrimSpace(msg.Error.Message))
			} else {
				result = msg.Result
			}
			gotResult = true
		case "log":
		default:
			killAndWait(cmd, stdin)
			return nil, fmt.Errorf("unsupported addon message type %q", msg.Type)
		}
	}
	_ = stdin.Close()
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("addon timeout/cancelled: %w", ctx.Err())
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if waitErr != nil {
		return nil, fmt.Errorf("addon process failed: %w; stderr=%s", waitErr, strings.TrimSpace(stderr.String()))
	}
	if !gotResult {
		return nil, fmt.Errorf("addon exited without result; stderr=%s", strings.TrimSpace(stderr.String()))
	}
	return result, execErr
}

func killAndWait(cmd *exec.Cmd, stdin interface{ Close() error }) {
	_ = stdin.Close()
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	_ = cmd.Wait()
}

type limitedBuffer struct {
	bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	original := len(p)
	if b.max <= 0 {
		return original, nil
	}
	remaining := b.max - b.Len()
	if remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
		}
		_, _ = b.Buffer.Write(p)
	}
	return original, nil
}
