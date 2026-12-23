package serviceruntime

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
)

const maxProtocolLine = 2 * 1024 * 1024
const maxHostCalls = 64

type PHPConfig struct {
	Binary        string
	TempDir       string
	DefaultMemory int
	MaxConcurrent int
}

type PHPStatus struct {
	Protocol      string `json:"protocol"`
	Binary        string `json:"binary"`
	Available     bool   `json:"available"`
	MaxConcurrent int    `json:"maxConcurrent"`
	Active        int64  `json:"active"`
	Completed     uint64 `json:"completed"`
	Failed        uint64 `json:"failed"`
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
	if cfg.DefaultMemory <= 0 {
		cfg.DefaultMemory = 128
	}
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 8
	}
	return &PHPExecutor{cfg: cfg, sem: make(chan struct{}, cfg.MaxConcurrent)}
}

func (e *PHPExecutor) Supports(runtime string) bool {
	return strings.EqualFold(strings.TrimSpace(runtime), "php")
}
func (e *PHPExecutor) Status() PHPStatus {
	_, err := exec.LookPath(e.cfg.Binary)
	return PHPStatus{Protocol: Protocol, Binary: e.cfg.Binary, Available: err == nil, MaxConcurrent: e.cfg.MaxConcurrent, Active: e.active.Load(), Completed: e.completed.Load(), Failed: e.failed.Load()}
}

func (e *PHPExecutor) Invoke(ctx context.Context, inv Invocation, host HostCall) (result any, err error) {
	if inv.Service.Document == nil || inv.Service.Document.Service == nil {
		return nil, errors.New("service definition is missing")
	}
	spec := inv.Service.Document.Service
	if spec.Runtime != "php" {
		return nil, fmt.Errorf("unsupported service runtime %q", spec.Runtime)
	}
	entry, ok := inv.Service.Document.Resource(spec.Entry)
	if !ok || entry.Type != "php" {
		return nil, errors.New("service PHP entry resource is unavailable")
	}
	select {
	case e.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-e.sem }()
	e.active.Add(1)
	defer e.active.Add(-1)
	defer func() {
		if err != nil {
			e.failed.Add(1)
		} else {
			e.completed.Add(1)
		}
	}()
	php, err := exec.LookPath(e.cfg.Binary)
	if err != nil {
		return nil, fmt.Errorf("php runtime unavailable: %w", err)
	}
	if strings.TrimSpace(e.cfg.TempDir) != "" {
		if err := os.MkdirAll(e.cfg.TempDir, 0o700); err != nil {
			return nil, err
		}
	}
	sandbox, err := os.MkdirTemp(e.cfg.TempDir, "nelvi-service-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(sandbox)
	entryPath := filepath.Join(sandbox, "service.php")
	if err := os.WriteFile(entryPath, entry.Content, 0o600); err != nil {
		return nil, err
	}
	memory := e.cfg.DefaultMemory
	if spec.MemoryMB > 0 {
		memory = int(spec.MemoryMB)
	}
	disabled := strings.Join([]string{
		"exec", "passthru", "shell_exec", "system", "proc_open", "popen", "pcntl_exec", "mail",
		// Disable every PHP socket/stream and common protocol entry point. The
		// callback runtime is transitional; service code must not use the Core
		// container's network namespace while per-service Docker isolation lands.
		"fsockopen", "pfsockopen", "stream_socket_accept", "stream_socket_client", "stream_socket_enable_crypto", "stream_socket_pair", "stream_socket_recvfrom", "stream_socket_sendto", "stream_socket_server", "stream_socket_shutdown",
		"socket_accept", "socket_bind", "socket_clear_error", "socket_close", "socket_connect", "socket_create", "socket_create_listen", "socket_create_pair", "socket_get_option", "socket_getpeername", "socket_getsockname", "socket_last_error", "socket_listen", "socket_read", "socket_recv", "socket_recvfrom", "socket_select", "socket_send", "socket_sendmsg", "socket_sendto", "socket_set_block", "socket_set_nonblock", "socket_set_option", "socket_shutdown", "socket_strerror", "socket_write",
		"curl_init", "curl_setopt", "curl_setopt_array", "curl_exec", "curl_multi_init", "curl_multi_exec", "curl_multi_add_handle", "curl_multi_remove_handle", "get_headers",
		"gethostbyname", "gethostbynamel", "gethostbyaddr", "dns_get_record", "checkdnsrr", "dns_check_record", "getmxrr",
		"ftp_connect", "ftp_ssl_connect", "ldap_connect", "imap_open", "mysqli_connect", "mysqli_real_connect", "pg_connect", "pg_pconnect",
		"file_get_contents", "file_put_contents", "fopen", "unlink", "rename", "mkdir", "rmdir", "chmod", "chown", "chgrp", "copy", "touch", "link", "symlink", "glob", "scandir", "opendir",
	}, ",")
	args := []string{"-n", "-d", "display_errors=stderr", "-d", "html_errors=0", "-d", "log_errors=1", "-d", "allow_url_fopen=0", "-d", "open_basedir=" + sandbox, "-d", "memory_limit=" + strconv.Itoa(memory) + "M", "-d", "disable_functions=" + disabled, entryPath}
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
		return nil, fmt.Errorf("start service callback: %w", err)
	}
	encoder := json.NewEncoder(stdin)
	message := map[string]any{"protocol": Protocol, "type": "callback", "callback": inv.Callback, "reason": inv.Reason, "context": map[string]any{"instanceId": inv.Instance.ID, "bundleId": inv.Instance.BundleID, "serviceId": inv.Instance.ServiceID, "scope": inv.Instance.Scope, "organizationId": inv.Instance.OrganizationID, "userId": inv.Instance.UserID}, "payload": inv.Payload}
	if inv.Event != nil {
		message["event"] = inv.Event
	}
	if err := encoder.Encode(message); err != nil {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
	}
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), maxProtocolLine)
	hostCalls := 0
	gotResult := false
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var msg struct {
			Protocol string         `json:"protocol"`
			Type     string         `json:"type"`
			ID       string         `json:"id"`
			Method   string         `json:"method"`
			Params   map[string]any `json:"params"`
			Result   any            `json:"result"`
			Error    *struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(line, &msg); err != nil {
			_ = stdin.Close()
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return nil, fmt.Errorf("service emitted invalid JSONL: %w", err)
		}
		if msg.Protocol != Protocol {
			return nil, fmt.Errorf("service protocol mismatch: %q", msg.Protocol)
		}
		switch msg.Type {
		case "host.call":
			hostCalls++
			if hostCalls > maxHostCalls {
				return nil, errors.New("service callback exceeded host call limit")
			}
			if msg.ID == "" || msg.Method == "" {
				return nil, errors.New("service host.call requires id and method")
			}
			response := map[string]any{"protocol": Protocol, "type": "host.result", "id": msg.ID}
			if host == nil {
				response["error"] = map[string]any{"code": "HOST_UNAVAILABLE", "message": "service host bridge is unavailable"}
			} else if value, callErr := host(ctx, inv.Instance, msg.Method, msg.Params); callErr != nil {
				response["error"] = map[string]any{"code": "HOST_CALL_FAILED", "message": callErr.Error()}
			} else {
				response["result"] = value
			}
			if err := encoder.Encode(response); err != nil {
				return nil, err
			}
		case "result":
			if gotResult {
				return nil, errors.New("service emitted multiple final results")
			}
			if msg.Error != nil {
				return nil, fmt.Errorf("service error %s: %s", msg.Error.Code, msg.Error.Message)
			}
			result = msg.Result
			gotResult = true
		case "log":
		default:
			return nil, fmt.Errorf("unsupported service message type %q", msg.Type)
		}
	}
	_ = stdin.Close()
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if scanErr := scanner.Err(); scanErr != nil {
		return nil, scanErr
	}
	if waitErr != nil {
		return nil, fmt.Errorf("service callback failed: %w; stderr=%s", waitErr, strings.TrimSpace(stderr.String()))
	}
	if !gotResult {
		return nil, fmt.Errorf("service callback exited without result; stderr=%s", strings.TrimSpace(stderr.String()))
	}
	return result, nil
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
