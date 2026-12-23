package servicecontroller

import (
	"context"
	"errors"
	"log"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"nelvi/internal/runtimeprovider"
)

// A lifecycle lock is not a security verdict. Wait for short contention, but
// never continue with unverified state or beyond the caller's deadline.
func (c *DockerController) lockNativeOperation(ctx context.Context) error {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if c.mu.TryLock() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (c *DockerController) nativeStartupStatus(ctx context.Context, n *nativeInspection) (runtimeprovider.ProviderResponse, error) {
	if n == nil {
		return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionTerminated}, nil
	}
	// An interrupted Docker start response is not proof of process exit.
	// Preserve a verified container whose engine is still starting it; the
	// canonical explicit termination path remains available to the owner.
	if n.State.Status == "created" || n.State.Status == "restarting" {
		return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionStarting, Attachment: map[string]any{"startupPhase": "preparing"}}, nil
	}
	if !n.State.Running {
		c.logNativeRuntimeExit(ctx, n)
		if n.State.ExitCode == 42 {
			return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionFailed, Error: "NATIVE_DISPLAY_INITIALIZATION_FAILED"}, nil
		}
		return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionFailed, Error: "NATIVE_START_PROCESS_EXITED"}, nil
	}
	if n.State.Paused {
		return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionSuspended}, nil
	}
	probe, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	raw, err := c.runner.Run(probe, c.cfg.TempDir, "exec", n.ID, "/usr/local/bin/nelvi-native-rfb", "--probe")
	if err != nil {
		code := "docker-exec-failed"
		var exit *exec.ExitError
		if probe.Err() != nil {
			code = "docker-exec-deadline-or-cancelled"
		} else if errors.As(err, &exit) {
			code = "docker-exec-exit-" + strconv.Itoa(exit.ExitCode())
		}
		log.Printf("native startup observation unavailable: container=%s reason=%s", n.ID, code)
		return runtimeprovider.ProviderResponse{}, errors.New("native startup observation unavailable: " + code)
	}
	phase := strings.TrimSpace(string(raw))
	switch phase {
	case "ready":
		return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionRunning}, nil
	case "graphics", "egress", "application":
		return runtimeprovider.ProviderResponse{State: runtimeprovider.SessionStarting, Attachment: map[string]any{"startupPhase": phase}}, nil
	case "observation-socket", "observation-process", "observation-rfb-connect", "observation-rfb-read", "observation-rfb-protocol":
		log.Printf("native startup observation unavailable: container=%s reason=%s", n.ID, phase)
		return runtimeprovider.ProviderResponse{}, errors.New("native startup observation unavailable: " + phase)
	default:
		log.Printf("native startup observation unavailable: container=%s reason=invalid-probe-response", n.ID)
		return runtimeprovider.ProviderResponse{}, errors.New("invalid native startup observation")
	}
}

var nativeChildExitPattern = regexp.MustCompile(`^NELVI_NATIVE_CHILD_EXIT component=(sway|wayvnc|egress-listener|application|unknown) status=([0-9]{1,3})$`)

// Diagnostic evidence only. Application output is untrusted; never use a
// marker to authorize a session or change the inspected Docker state.
func nativeChildExitDiagnostic(raw []byte, exit int) string {
	lines := strings.Split(string(raw), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		m := nativeChildExitPattern.FindStringSubmatch(strings.TrimSpace(lines[i]))
		if len(m) == 3 && m[2] == strconv.Itoa(exit) {
			return m[1]
		}
	}
	return "unknown"
}

// Keep only a fixed-size tail, including stderr, without retaining private
// browser/application output in the Controller's persistent logs.
type nativeRuntimeLogTail struct{ data []byte }

func (t *nativeRuntimeLogTail) Write(p []byte) (int, error) {
	const limit = 16 << 10
	n := len(p)
	if n >= limit {
		t.data = append(t.data[:0], p[n-limit:]...)
		return n, nil
	}
	if excess := len(t.data) + n - limit; excess > 0 {
		copy(t.data, t.data[excess:])
		t.data = t.data[:len(t.data)-excess]
	}
	t.data = append(t.data, p...)
	return n, nil
}

func (c *DockerController) logNativeRuntimeExit(ctx context.Context, n *nativeInspection) {
	if n == nil || n.State.Running || (n.State.Status != "exited" && n.State.Status != "dead") || !containerIDPattern.MatchString(n.ID) {
		return
	}
	probe, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var raw []byte
	if runner, ok := c.runner.(execRunner); ok {
		cmd := exec.CommandContext(probe, runner.binary, dockerCLIArgs(runner.host, "logs", "--tail", "40", n.ID)...)
		cmd.Dir = c.cfg.TempDir
		cmd.Env = append(os.Environ(), "DOCKER_CONFIG="+runner.configDir)
		cmd.WaitDelay = time.Second
		tail := &nativeRuntimeLogTail{}
		cmd.Stdout, cmd.Stderr = tail, tail
		if cmd.Run() == nil {
			raw = tail.data
		}
	} else {
		raw, _ = c.runner.Run(probe, c.cfg.TempDir, "logs", "--tail", "40", n.ID)
	}
	log.Printf("native runtime exited: container=%s exit=%d oomKilled=%t reportedComponent=%s", n.ID, n.State.ExitCode, n.State.OOMKilled, nativeChildExitDiagnostic(raw, n.State.ExitCode))
}

func (c *DockerController) nativeStartupBindingMatches(n *nativeInspection, id string, req runtimeprovider.ActionRequest) bool {
	if n.Config.Labels[componentLabel] != nativeInstalledComponent {
		return false
	}
	if req.NativeSession == nil {
		return !c.nativeImageProviderEnabled() && c.cfg.NativeLifecycleAuthorize == nil
	}
	if !nativeInspectionMatchesBinding(n, id, req) || req.NativeSession.Native == nil {
		return false
	}
	s := req.NativeSession
	spec := s.Native.Spec
	l := n.Config.Labels
	profile := ""
	if spec.Persistence == "user-profile" {
		profile = c.nativeProfileName(s.OrganizationID, s.UserID, s.AppID)
	}
	return l[nativeCPUlabel] == strconv.FormatUint(spec.CPUMilli, 10) && l[nativeMemoryLabel] == strconv.FormatUint(spec.MemoryMiB, 10) && l[nativePIDsLabel] == strconv.FormatUint(spec.PIDs, 10) && l[nativeNetworkLabel] == spec.Network && l[nativeProfileLabel] == profile
}

func (c *DockerController) observeNativeStartup(ctx context.Context, id string, req runtimeprovider.ActionRequest) (runtimeprovider.ProviderResponse, error) {
	var out runtimeprovider.ProviderResponse
	if len(req.Payload) != 0 || req.NativeOrphan != nil {
		return out, errors.New("invalid native startup observation")
	}
	// Verify under the existing lock before and after the read-only, bounded
	// RFB probe. Do not hold it while waiting for an application response.
	inspect := func() (*nativeInspection, error) {
		if err := c.lockNativeOperation(ctx); err != nil {
			return nil, err
		}
		defer c.mu.Unlock()
		if req.NativeSession != nil || c.nativeImageProviderEnabled() {
			if err := c.authorizeNativeLifecycle(ctx, id, req.Action, req.NativeSession, nil); err != nil {
				return nil, err
			}
		}
		if err := c.nativeReady(ctx); err != nil {
			return nil, err
		}
		n, err := c.nativeInspect(ctx, id)
		if err != nil || n == nil {
			return n, err
		}
		if !c.nativeStartupBindingMatches(n, id, req) {
			return nil, errors.New("native startup binding mismatch")
		}
		return n, nil
	}
	n, err := inspect()
	if err != nil {
		return out, err
	}
	out, err = c.nativeStartupStatus(ctx, n)
	if err != nil || out.State != runtimeprovider.SessionRunning {
		return out, err
	}
	after, err := inspect()
	if err != nil {
		return runtimeprovider.ProviderResponse{}, err
	}
	if after == nil || after.ID != n.ID {
		return runtimeprovider.ProviderResponse{}, errors.New("native startup identity changed during observation")
	}
	if !after.State.Running || after.State.Paused {
		return c.nativeStartupStatus(ctx, after)
	}
	return out, nil
}
