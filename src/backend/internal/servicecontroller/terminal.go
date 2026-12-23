package servicecontroller

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"
)

// The trusted NService controller is the sole owner of Docker authority. The
// terminal daemon exposes *only* these fixed lifecycle and PTY operations.
// Browser requests never reach this controller directly.
type TerminalFrame struct {
	Type    string   `json:"type"`
	ID      string   `json:"id,omitempty"`
	Data    string   `json:"data,omitempty"`
	Command string   `json:"command,omitempty"`
	CWD     string   `json:"cwd,omitempty"`
	Args    []string `json:"args,omitempty"`
	Cols    int      `json:"cols,omitempty"`
	Rows    int      `json:"rows,omitempty"`
	Output  string   `json:"output,omitempty"`
	Error   string   `json:"error,omitempty"`
	Status  int      `json:"status,omitempty"`
}
type TerminalOpen struct {
	ID   string `json:"id"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}
type TerminalController interface {
	TerminalOpen(context.Context, int, int) (TerminalOpen, error)
	TerminalWrite(context.Context, string, TerminalFrame) error
	TerminalEvents(context.Context, string) (<-chan TerminalFrame, error)
	TerminalClose(context.Context, string) error
}
type terminalProcess struct {
	id         string
	container  string
	conn       net.Conn
	read       *bufio.Reader
	writeMu    sync.Mutex
	events     chan TerminalFrame
	done       chan struct{}
	subscriber bool
}

func (p *terminalProcess) send(f TerminalFrame) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if len(b) > 128<<10 {
		return errors.New("terminal control frame too large")
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	_ = p.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err = p.conn.Write(append(b, '\n'))
	return err
}
func terminalID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}
func (c *DockerController) terminalImage(ctx context.Context) (string, error) {
	c.terminalImageMu.Lock()
	defer c.terminalImageMu.Unlock()
	version := strings.TrimSpace(c.cfg.TerminalImageVersion)
	if version == "" {
		return "", errors.New("terminal runtime version missing")
	}
	for _, r := range version {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '.' || r == '-' || r == '_') {
			return "", errors.New("invalid runtime version")
		}
	}
	image := "nelvi-terminal-runtime:" + version
	// An immutable, release-pinned runtime is prepared by the trusted host
	// installer/updater before Core activation. Never build or pull images in
	// response to a browser terminal-open request.
	data, err := c.runner.Run(ctx, c.cfg.TempDir, "image", "inspect", image)
	if err != nil {
		return "", errors.New("TERMINAL_RUNTIME_IMAGE_NOT_PREPARED")
	}
	var images []struct {
		ID     string `json:"Id"`
		Config struct {
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
	}
	if err := json.Unmarshal(data, &images); err != nil || len(images) != 1 ||
		!containerIDPattern.MatchString(strings.TrimPrefix(images[0].ID, "sha256:")) ||
		images[0].Config.Labels["org.nelvi.version"] != version ||
		images[0].Config.Labels["org.nelvi.component"] != "terminal-runtime" {
		return "", errors.New("TERMINAL_RUNTIME_IMAGE_IDENTITY_INVALID")
	}
	return image, nil
}
func (c *DockerController) TerminalOpen(ctx context.Context, cols, rows int) (TerminalOpen, error) {
	if c.cfg.TerminalRuntimeDisabled {
		return TerminalOpen{}, errors.New("TERMINAL_RUNTIME_DISABLED")
	}
	if cols < 2 || cols > 500 || rows < 2 || rows > 200 {
		return TerminalOpen{}, errors.New("invalid terminal dimensions")
	}
	if _, err := c.RuntimeReadiness(ctx); err != nil {
		return TerminalOpen{}, err
	}
	image, err := c.terminalImage(ctx)
	if err != nil {
		return TerminalOpen{}, err
	}
	id, err := terminalID()
	if err != nil {
		return TerminalOpen{}, err
	}
	name := "nelvi-terminal-" + id
	args := []string{"create", "--name", name, "--interactive", "--network", "none", "--read-only", "--user", "65532:65532", "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true", "--pids-limit", "64", "--memory", "192m", "--cpus", "0.5", "--tmpfs", "/tmp:rw,nosuid,nodev,size=16m,mode=1777", "--tmpfs", "/run/nelvi:rw,nosuid,nodev,size=1m,mode=0700,uid=65532,gid=65532", "--label", managedLabel + "=true", "--label", coreInstanceLabel + "=" + c.cfg.CoreInstanceID, "--label", componentLabel + "=terminal-session", image}
	result, err := c.runner.Run(ctx, c.cfg.TempDir, args...)
	if err != nil {
		return TerminalOpen{}, err
	}
	container, err := parseCreatedContainerID(result)
	if err != nil {
		return TerminalOpen{}, err
	}
	cleanup := func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_, _ = c.runner.Run(cleanCtx, c.cfg.TempDir, "rm", "-f", container)
	}
	conn, reader, err := c.attachTerminal(ctx, container)
	if err != nil {
		cleanup()
		return TerminalOpen{}, err
	}
	proc := &terminalProcess{id: id, container: container, conn: conn, read: reader, events: make(chan TerminalFrame, 256), done: make(chan struct{})}
	c.termMu.Lock()
	if c.terminals == nil {
		c.terminals = make(map[string]*terminalProcess)
	}
	c.terminals[id] = proc
	c.termMu.Unlock()
	// Attach is connected before start: initial Bash prompt cannot be lost.
	if _, err = c.runner.Run(ctx, c.cfg.TempDir, "start", container); err != nil {
		_ = c.TerminalClose(ctx, id)
		return TerminalOpen{}, err
	}
	go c.readTerminal(proc)
	if err = proc.send(TerminalFrame{Type: "resize", Cols: cols, Rows: rows}); err != nil {
		_ = c.TerminalClose(ctx, id)
		return TerminalOpen{}, err
	}
	return TerminalOpen{ID: id, Cols: cols, Rows: rows}, nil
}
func (c *DockerController) attachTerminal(ctx context.Context, container string) (net.Conn, *bufio.Reader, error) {
	host := strings.TrimPrefix(c.cfg.DockerHost, "unix://")
	dialer := net.Dialer{Timeout: 8 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", host)
	if err != nil {
		return nil, nil, err
	}
	if err := conn.SetDeadline(time.Now().Add(8 * time.Second)); err != nil {
		conn.Close()
		return nil, nil, err
	}
	path := "/v1.41/containers/" + url.PathEscape(container) + "/attach?stream=1&stdin=1&stdout=1&stderr=1"
	request := "POST " + path + " HTTP/1.1\r\nHost: docker\r\nConnection: Upgrade\r\nUpgrade: tcp\r\nContent-Length: 0\r\n\r\n"
	if _, err = io.WriteString(conn, request); err != nil {
		conn.Close()
		return nil, nil, err
	}
	reader := bufio.NewReader(conn)
	status, err := reader.ReadString('\n')
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	if !strings.Contains(status, " 101 ") {
		conn.Close()
		return nil, nil, fmt.Errorf("Docker attach refused: %s", strings.TrimSpace(status))
	}
	for {
		line, e := reader.ReadString('\n')
		if e != nil {
			conn.Close()
			return nil, nil, e
		}
		if line == "\r\n" {
			break
		}
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		conn.Close()
		return nil, nil, err
	}
	return conn, reader, nil
}
func (c *DockerController) readTerminal(p *terminalProcess) {
	defer func() {
		c.termMu.Lock()
		if c.terminals[p.id] == p {
			delete(c.terminals, p.id)
		}
		c.termMu.Unlock()
		_ = p.conn.Close()
		close(p.done)
		close(p.events)
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_, _ = c.runner.Run(ctx, c.cfg.TempDir, "rm", "-f", p.container)
	}()
	var partial []byte
	for {
		var header [8]byte
		if _, err := io.ReadFull(p.read, header[:]); err != nil {
			return
		}
		n := int(uint32(header[4])<<24 | uint32(header[5])<<16 | uint32(header[6])<<8 | uint32(header[7]))
		if n < 0 || n > 1<<20 {
			return
		}
		data := make([]byte, n)
		if _, err := io.ReadFull(p.read, data); err != nil {
			return
		}
		if header[0] != 1 && header[0] != 2 {
			continue
		}
		partial = append(partial, data...)
		if len(partial) > 2<<20 {
			return
		}
		for {
			index := bytes.IndexByte(partial, '\n')
			if index < 0 {
				break
			}
			var f TerminalFrame
			if json.Unmarshal(partial[:index], &f) == nil && f.Type != "" {
				select {
				case p.events <- f:
				default:
					return
				}
			}
			partial = partial[index+1:]
		}
	}
}
func (c *DockerController) terminal(id string) (*terminalProcess, error) {
	c.termMu.Lock()
	defer c.termMu.Unlock()
	p := c.terminals[id]
	if p == nil {
		return nil, errors.New("terminal session not found")
	}
	return p, nil
}
func (c *DockerController) TerminalWrite(ctx context.Context, id string, f TerminalFrame) error {
	p, err := c.terminal(id)
	if err != nil {
		return err
	}
	switch f.Type {
	case "write":
		if len(f.Data) > 90<<10 {
			return errors.New("terminal write exceeds limit")
		}
	case "resize":
		if f.Cols < 2 || f.Cols > 500 || f.Rows < 2 || f.Rows > 200 {
			return errors.New("invalid terminal dimensions")
		}
	case "result":
		if len(f.Output) > 256<<10 || len(f.Error) > 4096 {
			return errors.New("command output exceeds limit")
		}
	case "close":
	default:
		return errors.New("terminal control type denied")
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	return p.send(f)
}
func (c *DockerController) TerminalEvents(_ context.Context, id string) (<-chan TerminalFrame, error) {
	c.termMu.Lock()
	defer c.termMu.Unlock()
	p := c.terminals[id]
	if p == nil {
		return nil, errors.New("terminal session not found")
	}
	if p.subscriber {
		return nil, errors.New("terminal already has an event consumer")
	}
	p.subscriber = true
	return p.events, nil
}

// Releasing a disconnected event consumer allows the Core to reconnect its
// private stream without weakening the one-consumer guarantee.
func (c *DockerController) TerminalReleaseEvents(id string) {
	c.termMu.Lock()
	defer c.termMu.Unlock()
	if p := c.terminals[id]; p != nil {
		p.subscriber = false
	}
}
func (c *DockerController) TerminalClose(ctx context.Context, id string) error {
	c.termMu.Lock()
	p := c.terminals[id]
	if p != nil {
		delete(c.terminals, id)
	}
	c.termMu.Unlock()
	if p == nil {
		return nil
	}
	_ = p.send(TerminalFrame{Type: "close"})
	_ = p.conn.Close()
	_, err := c.runner.Run(ctx, c.cfg.TempDir, "rm", "-f", p.container)
	return err
}

// Called at controller startup, never touches containers belonging to another
// Nelvi instance. Stale terminal containers do not survive controller restarts.
func (c *DockerController) TerminalCleanup(ctx context.Context) error {
	if _, err := c.RuntimeReadiness(ctx); err != nil {
		return err
	}
	ids, err := c.runner.Run(ctx, c.cfg.TempDir, "ps", "-aq", "--filter", "label="+managedLabel+"=true", "--filter", "label="+coreInstanceLabel+"="+c.cfg.CoreInstanceID, "--filter", "label="+componentLabel+"=terminal-session")
	if err != nil {
		return err
	}
	for _, id := range strings.Fields(string(ids)) {
		if _, err := c.runner.Run(ctx, c.cfg.TempDir, "rm", "-f", id); err != nil {
			return err
		}
	}
	return nil
}

var _ TerminalController = (*DockerController)(nil)
var _ sync.Locker = (*sync.Mutex)(nil)
