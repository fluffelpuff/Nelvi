// Local binary bridge and bounded readiness probe for the fixed, private WayVNC socket.
package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const socket = "/tmp/nelvi-wayland/rfb.sock"

var greetingPattern = regexp.MustCompile(`^RFB [0-9]{3}\.[0-9]{3}\n$`)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--probe" {
		fmt.Println(startupProbe("/proc", socket, "/tmp/nelvi-wayland/egress.sock", os.Getenv("NELVI_NATIVE_EGRESS") == "1"))
		return
	}
	if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "RFB_INVALID_ARGUMENT")
		os.Exit(1)
	}
	c, err := net.DialTimeout("unix", socket, 3*time.Second)
	if err != nil {
		fmt.Fprintln(os.Stderr, "RFB_SOCKET_CONNECT_FAILED")
		os.Exit(1)
	}
	defer c.Close()
	done := make(chan string, 2)
	go func() {
		_, err := io.Copy(c, os.Stdin)
		if err != nil {
			done <- "RFB_INPUT_FAILED"
			return
		}
		done <- ""
	}()
	go func() {
		_, err := io.Copy(os.Stdout, c)
		if err != nil {
			done <- "RFB_OUTPUT_FAILED"
			return
		}
		done <- ""
	}()
	if code := <-done; code != "" {
		fmt.Fprintln(os.Stderr, code)
		os.Exit(1)
	}
}

// Probe never reads application data or sends input to the display. An
// observation failure is distinct from an observed process exit.
func startupProbe(proc, rfb, egress string, needsEgress bool) string {
	if state := socketState(rfb); state != "ready" {
		if state == "missing" {
			return "graphics"
		}
		return "observation-socket"
	}
	if needsEgress {
		if state := socketState(egress); state != "ready" {
			if state == "missing" {
				return "egress"
			}
			return "observation-socket"
		}
	}
	ready, err := applicationAlive(proc)
	if err != nil {
		return "observation-process"
	}
	if !ready {
		return "application"
	}
	return probeGreeting(rfb, 2*time.Second, 2*time.Second)
}
func socketState(path string) string {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "missing"
	}
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		return "unknown"
	}
	return "ready"
}
func probeGreeting(path string, dialTimeout, readTimeout time.Duration) string {
	c, err := net.DialTimeout("unix", path, dialTimeout)
	if err != nil {
		return "observation-rfb-connect"
	}
	defer c.Close()
	if err = c.SetReadDeadline(time.Now().Add(readTimeout)); err != nil {
		return "observation-rfb-read"
	}
	var greeting [12]byte
	if _, err = io.ReadFull(c, greeting[:]); err != nil {
		return "observation-rfb-read"
	}
	if !greetingPattern.Match(greeting[:]) {
		return "observation-rfb-protocol"
	}
	return "ready"
}
func children(proc, pid string) ([]string, error) {
	b, err := os.ReadFile(filepath.Join(proc, pid, "task", pid, "children"))
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(b)), nil
}

var pidPattern = regexp.MustCompile(`^[1-9][0-9]*$`)

func processName(proc, pid string) (string, error) {
	if !pidPattern.MatchString(pid) {
		return "", errors.New("invalid pid")
	}
	base := filepath.Join(proc, pid)
	stat, err := os.ReadFile(filepath.Join(base, "stat"))
	if err != nil {
		return "", err
	}
	i := strings.LastIndex(string(stat), ") ")
	if i < 0 || i+2 >= len(stat) {
		return "", errors.New("invalid stat")
	}
	if strings.ContainsRune("ZXx", rune(stat[i+2])) {
		return "", nil
	}
	cmd, err := os.ReadFile(filepath.Join(base, "cmdline"))
	if err != nil {
		return "", err
	}
	name, _, _ := strings.Cut(string(cmd), "\x00")
	if name == "" {
		return "", nil
	}
	return filepath.Base(name), nil
}
func applicationAlive(proc string) (bool, error) {
	pids, err := children(proc, "1")
	if err != nil {
		return false, err
	}
	for _, pid := range pids {
		name, err := processName(proc, pid)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		if name != "dbus-run-session" {
			continue
		}
		pids, err := children(proc, pid)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		for _, child := range pids {
			name, err := processName(proc, child)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return false, err
			}
			if name != "" && name != "dbus-daemon" {
				return true, nil
			}
		}
	}
	return false, nil
}
