package workerruntime

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"

	"nelvi/internal/store"
)

const maxProtocolLine = 2 * 1024 * 1024
const maxHostCalls = 128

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

func (e *PHPExecutor) Invoke(ctx context.Context, inv Invocation, host HostCall, report Progress) (result any, execErr *ExecutionError) {
	if inv.Component.Document == nil {
		return nil, &ExecutionError{Code: "NAR_WORKER_COMPONENT_INVALID", Message: "worker component definition is missing", Retryable: false}
	}
	if inv.Worker.Runtime != "php" {
		return nil, &ExecutionError{Code: "NAR_WORKER_RUNTIME_UNSUPPORTED", Message: fmt.Sprintf("unsupported worker runtime %q", inv.Worker.Runtime), Retryable: false}
	}
	entry, ok := inv.Component.Document.Resource(inv.Worker.Entry)
	if !ok || entry.Type != "php" {
		return nil, &ExecutionError{Code: "NAR_WORKER_ENTRY_UNAVAILABLE", Message: "worker PHP entry resource is unavailable", Retryable: false}
	}
	select {
	case e.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, &ExecutionError{Code: "NAR_WORKER_STOPPED", Message: ctx.Err().Error(), Retryable: true}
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
		return nil, &ExecutionError{Code: "NAR_WORKER_RUNTIME_UNAVAILABLE", Message: fmt.Sprintf("php runtime unavailable: %v", err), Retryable: false}
	}
	if strings.TrimSpace(e.cfg.TempDir) != "" {
		if err := os.MkdirAll(e.cfg.TempDir, 0o700); err != nil {
			return nil, &ExecutionError{Code: "NAR_WORKER_SANDBOX_FAILED", Message: err.Error(), Retryable: true}
		}
	}
	sandbox, err := os.MkdirTemp(e.cfg.TempDir, "nelvi-worker-")
	if err != nil {
		return nil, &ExecutionError{Code: "NAR_WORKER_SANDBOX_FAILED", Message: err.Error(), Retryable: true}
	}
	defer os.RemoveAll(sandbox)
	entryPath := filepath.Join(sandbox, "worker.php")
	if err := os.WriteFile(entryPath, entry.Content, 0o600); err != nil {
		return nil, &ExecutionError{Code: "NAR_WORKER_SANDBOX_FAILED", Message: err.Error(), Retryable: true}
	}
	disabled := strings.Join([]string{"exec", "passthru", "shell_exec", "system", "proc_open", "popen", "pcntl_exec", "fsockopen", "pfsockopen", "stream_socket_client", "stream_socket_server", "socket_create", "socket_connect", "curl_exec", "curl_multi_exec", "mail", "file_get_contents", "file_put_contents", "fopen", "unlink", "rename", "mkdir", "rmdir", "chmod", "chown", "chgrp", "copy", "touch", "link", "symlink", "glob", "scandir", "opendir"}, ",")
	args := []string{"-n", "-d", "display_errors=stderr", "-d", "html_errors=0", "-d", "log_errors=1", "-d", "allow_url_fopen=0", "-d", "open_basedir=" + sandbox, "-d", "memory_limit=" + strconv.Itoa(e.cfg.DefaultMemory) + "M", "-d", "disable_functions=" + disabled, entryPath}
	cmd := exec.CommandContext(ctx, php, args...)
	cmd.Dir = sandbox
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C", "LC_ALL=C", "HOME=" + sandbox, "TMPDIR=" + sandbox}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, &ExecutionError{Code: "NAR_WORKER_START_FAILED", Message: err.Error(), Retryable: true}
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, &ExecutionError{Code: "NAR_WORKER_START_FAILED", Message: err.Error(), Retryable: true}
	}
	var stderr limitedBuffer
	stderr.max = 64 * 1024
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, &ExecutionError{Code: "NAR_WORKER_START_FAILED", Message: err.Error(), Retryable: true}
	}

	encoder := json.NewEncoder(stdin)
	message := map[string]any{
		"protocol": Protocol,
		"type":     "job",
		"context": map[string]any{
			"jobId":          inv.Job.ID,
			"bundleId":       inv.Component.BundleID,
			"componentId":    inv.Component.Component.ID,
			"componentKind":  inv.Component.Component.Kind,
			"workerId":       inv.Worker.ID,
			"organizationId": inv.Job.OrganizationID,
			"userId":         userContextID(inv.Job),
			"attempt":        inv.Job.Attempts,
			"maxAttempts":    inv.Job.MaxAttempts,
		},
		"input": inv.Input,
	}
	if err := encoder.Encode(message); err != nil {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, &ExecutionError{Code: "NAR_WORKER_PROTOCOL_FAILED", Message: err.Error(), Retryable: true}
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
			Protocol string            `json:"protocol"`
			Type     string            `json:"type"`
			ID       string            `json:"id"`
			Method   string            `json:"method"`
			Params   map[string]any    `json:"params"`
			Progress store.JobProgress `json:"progress"`
			Result   any               `json:"result"`
			Error    *struct {
				Code      string `json:"code"`
				Message   string `json:"message"`
				Retryable bool   `json:"retryable"`
			} `json:"error"`
		}
		if err := json.Unmarshal(line, &msg); err != nil {
			killAndWait(cmd, stdin)
			return nil, &ExecutionError{Code: "NAR_WORKER_PROTOCOL_INVALID", Message: fmt.Sprintf("worker emitted invalid JSONL: %v", err), Retryable: false}
		}
		if msg.Protocol != Protocol {
			killAndWait(cmd, stdin)
			return nil, &ExecutionError{Code: "NAR_WORKER_PROTOCOL_MISMATCH", Message: fmt.Sprintf("worker protocol mismatch: %q", msg.Protocol), Retryable: false}
		}
		switch msg.Type {
		case "host.call":
			hostCalls++
			if hostCalls > maxHostCalls {
				killAndWait(cmd, stdin)
				return nil, &ExecutionError{Code: "NAR_WORKER_HOST_LIMIT", Message: "worker exceeded host call limit", Retryable: false}
			}
			if msg.ID == "" || msg.Method == "" {
				killAndWait(cmd, stdin)
				return nil, &ExecutionError{Code: "NAR_WORKER_PROTOCOL_INVALID", Message: "worker host.call requires id and method", Retryable: false}
			}
			response := map[string]any{"protocol": Protocol, "type": "host.result", "id": msg.ID}
			if host == nil {
				response["error"] = map[string]any{"code": "HOST_UNAVAILABLE", "message": "worker host bridge is unavailable"}
			} else if value, callErr := host(ctx, inv, msg.Method, msg.Params); callErr != nil {
				response["error"] = map[string]any{"code": "HOST_CALL_FAILED", "message": callErr.Error()}
			} else {
				response["result"] = value
			}
			if err := encoder.Encode(response); err != nil {
				killAndWait(cmd, stdin)
				return nil, &ExecutionError{Code: "NAR_WORKER_PROTOCOL_FAILED", Message: err.Error(), Retryable: true}
			}
		case "progress":
			if report != nil {
				p := msg.Progress
				if p.Percent < 0 {
					p.Percent = 0
				}
				if p.Percent > 100 {
					p.Percent = 100
				}
				report(p)
			}
		case "result":
			if gotResult {
				killAndWait(cmd, stdin)
				return nil, &ExecutionError{Code: "NAR_WORKER_PROTOCOL_INVALID", Message: "worker emitted multiple final results", Retryable: false}
			}
			if msg.Error != nil {
				execErr = &ExecutionError{Code: strings.TrimSpace(msg.Error.Code), Message: strings.TrimSpace(msg.Error.Message), Retryable: msg.Error.Retryable}
				if execErr.Code == "" {
					execErr.Code = "NAR_WORKER_FAILED"
				}
				if execErr.Message == "" {
					execErr.Message = "NAR worker failed"
				}
			} else {
				result = msg.Result
			}
			gotResult = true
		case "log":
		default:
			killAndWait(cmd, stdin)
			return nil, &ExecutionError{Code: "NAR_WORKER_PROTOCOL_INVALID", Message: fmt.Sprintf("unsupported worker message type %q", msg.Type), Retryable: false}
		}
	}
	_ = stdin.Close()
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, &ExecutionError{Code: "NAR_WORKER_STOPPED", Message: ctx.Err().Error(), Retryable: true}
	}
	if scanErr := scanner.Err(); scanErr != nil {
		return nil, &ExecutionError{Code: "NAR_WORKER_PROTOCOL_FAILED", Message: scanErr.Error(), Retryable: true}
	}
	if waitErr != nil {
		return nil, &ExecutionError{Code: "NAR_WORKER_PROCESS_FAILED", Message: fmt.Sprintf("worker process failed: %v; stderr=%s", waitErr, strings.TrimSpace(stderr.String())), Retryable: true}
	}
	if !gotResult {
		return nil, &ExecutionError{Code: "NAR_WORKER_NO_RESULT", Message: fmt.Sprintf("worker exited without result; stderr=%s", strings.TrimSpace(stderr.String())), Retryable: false}
	}
	return result, execErr
}

func userContextID(job store.WorkerJob) string {
	if strings.HasPrefix(job.OwnerID, "nar-service:") || strings.HasPrefix(job.OwnerID, "nar-addon:") || strings.HasPrefix(job.OwnerID, "system:") {
		return ""
	}
	return job.OwnerID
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
