package update

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"nelvi.host/internal/engine"
)

// carrierJob runs the fixed Docker commands of one compiler session: outer
// commands against the carrier container and inner commands in its engine.
// Every command writes to the session's private log and holds the compiler lock.
type carrierJob struct {
	ctx     context.Context
	root    string
	cli     engine.Client
	daemon  string
	lock    *os.File
	remote  string
	log     *os.File
	logPath string
}

func (j carrierJob) execute(parent context.Context, timeout time.Duration, env []string, args ...string) error {
	x, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	if j.cli.Context != "" {
		args = append([]string{"--context", j.cli.Context}, args...)
	}
	command := exec.CommandContext(x, "docker", args...)
	command.Dir = j.root
	command.ExtraFiles = []*os.File{j.lock}
	engine.InheritLifecycleLock(x, command)
	command.Env = append(os.Environ(), env...)
	command.Stdout = &boundedBuildLog{to: j.log, remaining: 32 << 20}
	command.Stderr = &boundedBuildLog{to: j.log, remaining: 32 << 20}
	if err := command.Run(); err != nil {
		return fmt.Errorf("LINUX_COMPILER_FAILED: %w (private log: %s)", err, j.logPath)
	}
	return nil
}

// outer runs a Docker command against the outer daemon (copying into or out of the carrier).
func (j carrierJob) outer(timeout time.Duration, env []string, args ...string) error {
	return j.execute(j.ctx, timeout, env, args...)
}

func (j carrierJob) checkDaemon(parent context.Context) error {
	actual, err := j.cli.Daemon(parent)
	if err != nil || j.daemon == "" || actual != j.daemon {
		return errors.New("SOURCE_COMPILER_DAEMON_CHANGED")
	}
	return nil
}

func (j carrierJob) innerArgs(args []string, authorization bool) []string {
	prefix := []string{"exec"}
	if authorization {
		prefix = append(prefix, "-e", "NELVI_BUILD_AUTHORIZATION")
	}
	// An orphaned docker exec can outlive its host client. Serialize the
	// actual inner CLI with recovery and bound its lifetime independently.
	prefix = append(prefix, j.cli.InnerContainer, "flock", "-x", "-w", "30", j.remote+"/.compiler.flock", "timeout", "--kill-after=30s", "70m", "docker")
	return append(prefix, args...)
}

// inner runs a Docker command in the carrier's own engine.
func (j carrierJob) inner(timeout time.Duration, env []string, args ...string) error {
	if err := j.checkDaemon(j.ctx); err != nil {
		return err
	}
	return j.execute(j.ctx, timeout, env, j.innerArgs(args, len(env) != 0)...)
}

// exitStatus checks the status of a finished inner container: docker start -a
// can return successfully even if the command inside the container failed.
func (j carrierJob) exitStatus(name string) error {
	waitCtx, waitCancel := context.WithTimeout(j.ctx, time.Minute)
	defer waitCancel()
	if err := j.checkDaemon(j.ctx); err != nil {
		return err
	}
	waitArgs := j.innerArgs([]string{"wait", name}, false)
	if j.cli.Context != "" {
		waitArgs = append([]string{"--context", j.cli.Context}, waitArgs...)
	}
	waitCmd := exec.CommandContext(waitCtx, "docker", waitArgs...)
	waitCmd.Dir = j.root
	waitCmd.ExtraFiles = []*os.File{j.lock}
	engine.InheritLifecycleLock(waitCtx, waitCmd)
	waitCmd.Stderr = j.log
	exitStatus, e := waitCmd.Output()
	if e != nil {
		return fmt.Errorf("LINUX_COMPILER_FAILED: unable to read exit status: %w (private log: %s)", e, j.logPath)
	}
	if status := strings.TrimSpace(string(exitStatus)); status != "0" {
		return fmt.Errorf("LINUX_COMPILER_FAILED: container exit status %s (private log: %s)", status, j.logPath)
	}
	return nil
}
