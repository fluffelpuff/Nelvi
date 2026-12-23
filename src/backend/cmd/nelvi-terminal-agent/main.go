//go:build linux

// Nelvi terminal execution agent. This binary runs only in an unprivileged,
// network-disabled terminal container. It does not possess Core credentials.
// The same binary serves as the Bash command adapter when invoked via a symlink.
package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

type frame struct {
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

func ioctl(fd uintptr, request uintptr, arg uintptr) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, request, arg)
	if errno != 0 {
		return errno
	}
	return nil
}

type winsize struct{ Row, Col, Xpixel, Ypixel uint16 }

func setSize(fd uintptr, cols, rows int) error {
	if cols < 2 || cols > 500 || rows < 2 || rows > 200 {
		return errors.New("invalid terminal size")
	}
	size := winsize{Row: uint16(rows), Col: uint16(cols)}
	return ioctl(fd, syscall.TIOCSWINSZ, uintptr(unsafe.Pointer(&size)))
}

func openPTY(cols, rows int) (*os.File, *os.File, error) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, nil, err
	}
	fail := func(e error) (*os.File, *os.File, error) { master.Close(); return nil, nil, e }
	var unlock int32
	if err = ioctl(master.Fd(), syscall.TIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); err != nil {
		return fail(err)
	}
	var id uint32
	if err = ioctl(master.Fd(), syscall.TIOCGPTN, uintptr(unsafe.Pointer(&id))); err != nil {
		return fail(err)
	}
	slave, err := os.OpenFile("/dev/pts/"+strconv.FormatUint(uint64(id), 10), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return fail(err)
	}
	if err = setSize(master.Fd(), cols, rows); err != nil {
		slave.Close()
		return fail(err)
	}
	return master, slave, nil
}

type agent struct {
	writer  *bufio.Writer
	outMu   sync.Mutex
	waitMu  sync.Mutex
	pending map[string]chan frame
	next    uint64
	pty     *os.File
	cmd     *exec.Cmd
}

func (a *agent) send(f frame) error {
	a.outMu.Lock()
	defer a.outMu.Unlock()
	if err := json.NewEncoder(a.writer).Encode(f); err != nil {
		return err
	}
	return a.writer.Flush()
}
func (a *agent) bridge(conn net.Conn) {
	defer conn.Close()
	var req frame
	if err := json.NewDecoder(io.LimitReader(conn, 16<<10)).Decode(&req); err != nil {
		return
	}
	if req.Type != "command" || len(req.Args) > 64 || len(req.Command) > 64 {
		return
	}
	a.waitMu.Lock()
	a.next++
	req.ID = strconv.FormatUint(a.next, 10)
	pending := make(chan frame, 1)
	a.pending[req.ID] = pending
	a.waitMu.Unlock()
	defer func() { a.waitMu.Lock(); delete(a.pending, req.ID); a.waitMu.Unlock() }()
	if err := a.send(req); err != nil {
		return
	}
	result := <-pending
	_ = json.NewEncoder(conn).Encode(result)
}
func (a *agent) start() error {
	listener, err := net.Listen("unix", "/run/nelvi/bridge.sock")
	if err != nil {
		return err
	}
	defer listener.Close()
	_ = os.Chmod("/run/nelvi/bridge.sock", 0600)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go a.bridge(conn)
		}
	}()
	master, slave, err := openPTY(80, 24)
	if err != nil {
		return err
	}
	defer master.Close()
	a.pty = master
	a.cmd = exec.Command("/bin/bash", "--noprofile", "--rcfile", "/nelvi/bashrc", "-i")
	a.cmd.Env = []string{"HOME=/", "TERM=xterm-256color", "PATH=/nelvi/bin:/usr/local/bin:/usr/bin:/bin", "HISTFILE=/tmp/.nelvi_history", "NELVI_CWD=/", "LANG=C.UTF-8"}
	a.cmd.Stdin = slave
	a.cmd.Stdout = slave
	a.cmd.Stderr = slave
	a.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0, Pdeathsig: syscall.SIGKILL}
	if err := a.cmd.Start(); err != nil {
		slave.Close()
		return err
	}
	slave.Close()
	go func() {
		b := make([]byte, 8192)
		for {
			n, e := master.Read(b)
			if n > 0 {
				if a.send(frame{Type: "output", Data: base64.StdEncoding.EncodeToString(b[:n])}) != nil {
					return
				}
			}
			if e != nil {
				return
			}
		}
	}()
	go func() {
		scanner := bufio.NewScanner(os.Stdin)
		scanner.Buffer(make([]byte, 8192), 1<<20)
		for scanner.Scan() {
			var f frame
			if json.Unmarshal(scanner.Bytes(), &f) != nil {
				continue
			}
			switch f.Type {
			case "write":
				if len(f.Data) > 64<<10 {
					continue
				}
				b, e := base64.StdEncoding.DecodeString(f.Data)
				if e == nil {
					_, _ = master.Write(b)
				}
			case "resize":
				_ = setSize(master.Fd(), f.Cols, f.Rows)
			case "result":
				a.waitMu.Lock()
				ch := a.pending[f.ID]
				a.waitMu.Unlock()
				if ch != nil {
					select {
					case ch <- f:
					default:
					}
				}
			case "close":
				_ = a.cmd.Process.Signal(syscall.SIGHUP)
				return
			}
		}
		_ = a.cmd.Process.Signal(syscall.SIGHUP)
	}()
	err = a.cmd.Wait()
	status := 0
	if err != nil {
		status = 1
	}
	_ = a.send(frame{Type: "exit", Status: status})
	return nil
}
func adapter(name string, args []string) int {
	conn, err := net.Dial("unix", "/run/nelvi/bridge.sock")
	if err != nil {
		fmt.Fprintln(os.Stderr, "nelvi: adapter unavailable")
		return 1
	}
	defer conn.Close()
	_ = json.NewEncoder(conn).Encode(frame{Type: "command", Command: name, Args: args, CWD: os.Getenv("NELVI_CWD")})
	var response frame
	if err := json.NewDecoder(bufio.NewReader(conn)).Decode(&response); err != nil {
		fmt.Fprintln(os.Stderr, "nelvi: command unavailable")
		return 1
	}
	if response.Output != "" {
		fmt.Fprint(os.Stdout, response.Output)
	}
	if response.Error != "" {
		fmt.Fprintln(os.Stderr, response.Error)
	}
	if response.Status < 0 || response.Status > 125 {
		return 1
	}
	return response.Status
}
func main() {
	name := filepath.Base(os.Args[0])
	if name != "nelvi-terminal-agent" {
		if name == "adapter" && len(os.Args) > 1 {
			name = os.Args[1]
			os.Exit(adapter(name, os.Args[2:]))
		}
		os.Exit(adapter(name, os.Args[1:]))
	}
	a := &agent{writer: bufio.NewWriter(os.Stdout), pending: make(map[string]chan frame)}
	if err := a.start(); err != nil {
		_ = a.send(frame{Type: "error", Error: strings.TrimSpace(err.Error())})
		os.Exit(1)
	}
}
