package servicecontroller

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ChangeNotice tells Core that the managed container topology may differ from
// what it last listed. Core passes Cursor back unchanged.
type ChangeNotice struct {
	Cursor  string `json:"cursor"`
	Changed bool   `json:"changed"`
}

// ChangeController is implemented by controllers that can wait for runtime events.
type ChangeController interface {
	WaitForChange(context.Context, string) (ChangeNotice, error)
}

type eventRunner interface {
	// NextEvents blocks until the command printed lines and then stayed quiet
	// for settle, or until ctx ends. It returns the last line, or "" without one.
	NextEvents(ctx context.Context, settle time.Duration, args ...string) (string, error)
}

const eventSettle = 250 * time.Millisecond

// Only events that can change a listed status, its health or its network
// isolation. Healthcheck exec_* events would otherwise wake Core permanently.
var watchedEvents = []string{"start", "die", "destroy", "pause", "unpause", "health_status", "connect", "disconnect"}

var eventCursorPattern = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)

// WaitForChange replays the engine's buffered events since the cursor, which
// covers the gap between two calls without watcher state in the controller.
// Without a cursor it reports a change immediately: the caller has to list once.
func (c *DockerController) WaitForChange(ctx context.Context, cursor string) (ChangeNotice, error) {
	if cursor == "" {
		return ChangeNotice{Cursor: strconv.FormatInt(time.Now().UnixNano(), 10), Changed: true}, nil
	}
	if !eventCursorPattern.MatchString(cursor) {
		return ChangeNotice{}, errors.New("invalid change cursor")
	}
	since, err := strconv.ParseInt(cursor, 10, 64)
	if err != nil {
		return ChangeNotice{}, errors.New("invalid change cursor")
	}
	runner, ok := c.runner.(eventRunner)
	if !ok {
		return ChangeNotice{}, errors.New("docker event stream is unavailable")
	}
	args := []string{"events", "--since", fmt.Sprintf("%d.%09d", since/int64(time.Second), since%int64(time.Second)), "--format", "{{.TimeNano}}", "--filter", "type=container", "--filter", "type=network"}
	for _, event := range watchedEvents {
		args = append(args, "--filter", "event="+event)
	}
	last, err := runner.NextEvents(ctx, eventSettle, args...)
	if err != nil {
		return ChangeNotice{}, err
	}
	if last == "" {
		return ChangeNotice{Cursor: cursor}, nil
	}
	at, err := strconv.ParseInt(strings.TrimSpace(last), 10, 64)
	if err != nil {
		return ChangeNotice{}, errors.New("docker returned an unexpected event timestamp")
	}
	return ChangeNotice{Cursor: strconv.FormatInt(at+1, 10), Changed: true}, nil
}

func (r execRunner) NextEvents(ctx context.Context, settle time.Duration, args ...string) (string, error) {
	if err := os.MkdirAll(r.configDir, 0o700); err != nil {
		return "", fmt.Errorf("prepare private Docker CLI config: %w", err)
	}
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(streamCtx, r.binary, dockerCLIArgs(r.host, args...)...)
	cmd.Env = append(os.Environ(), "DOCKER_CONFIG="+r.configDir)
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("docker events failed: %w", err)
	}
	lines := make(chan string)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-streamCtx.Done():
				return
			}
		}
	}()
	waited := false
	defer func() {
		if !waited {
			cancel()
			for range lines {
			}
			_ = cmd.Wait()
		}
	}()
	last := ""
	// quiet restarts with every line; limit bounds a continuous event storm.
	var quiet, limit <-chan time.Time
	for {
		select {
		case line, open := <-lines:
			if !open {
				waited = true
				err := cmd.Wait()
				if last != "" || ctx.Err() != nil {
					return last, nil
				}
				message := strings.TrimSpace(stderr.String())
				if len(message) > 4096 {
					message = message[len(message)-4096:]
				}
				return "", fmt.Errorf("docker events ended unexpectedly: %v: %s", err, message)
			}
			if limit == nil {
				limit = time.After(4 * settle)
			}
			last, quiet = line, time.After(settle)
		case <-quiet:
			return last, nil
		case <-limit:
			return last, nil
		case <-ctx.Done():
			return last, nil
		}
	}
}
