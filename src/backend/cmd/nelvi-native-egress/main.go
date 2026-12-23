// Private container-side transport. No outbound socket is opened here.
package main

import (
	"errors"
	"io"
	"net"
	"os"
	"regexp"
	"strconv"
	"syscall"
	"time"
)

const workerSocket = "/tmp/nelvi-wayland/egress.sock"

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "observed-route-prefixes" {
		if len(os.Args) > 3 || (len(os.Args) == 3 && os.Args[2] != "nelvi-egress0" && !regexp.MustCompile(`^ne[0-9a-f]{13}$`).MatchString(os.Args[2])) {
			os.Exit(1)
		}
		if err := observedRoutePrefixes(os.Stdin, os.Stdout, os.Args[2:]...); err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "authority-verify" {
		if err := authorityCommand(os.Stdout, os.Args[2:]); err != nil {
			_, _ = io.WriteString(os.Stderr, "native egress inventory authority unavailable\n")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "host-serve" {
		if hostServe(os.Args[2:]) != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "host-rules" {
		if err := renderHostRules(os.Stdout, os.Args[2:]); err != nil {
			_, _ = io.WriteString(os.Stderr, "invalid native host rule configuration\n")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) < 2 {
		os.Exit(1)
	}
	var err error
	switch os.Args[1] {
	case "listen":
		if len(os.Args) != 2 {
			os.Exit(1)
		}
		if listen() != nil {
			err = errors.New("EGRESS_LISTENER_FAILED")
		}
	case "bridge":
		if len(os.Args) != 3 {
			err = errors.New("EGRESS_INVALID_SLOT")
			break
		}
		slot, e := strconv.Atoi(os.Args[2])
		if e != nil || slot < 0 || slot >= 8 {
			err = errors.New("EGRESS_INVALID_SLOT")
			break
		}
		err = bridge(slot)
	default:
		err = errors.New("invalid native egress operation")
	}
	if err != nil {
		_, _ = io.WriteString(os.Stderr, err.Error()+"\n")
		os.Exit(1)
	}
}

// The runtime must start this listener only for an authorized egress session.
// A worker is supplied by a controller-owned docker exec; no host mount or
// non-loopback listener is required. Each worker carries a single SOCKS stream.
func listen() error {
	workers, err := net.ListenUnix("unix", &net.UnixAddr{Name: workerSocket, Net: "unix"})
	if err != nil {
		return err
	}
	defer workers.Close()
	if err = os.Chmod(workerSocket, 0600); err != nil {
		return err
	}
	apps, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1080})
	if err != nil {
		return err
	}
	defer apps.Close()
	return serve(apps, workers)
}
func serve(apps *net.TCPListener, workers *net.UnixListener) error {
	slots := make(chan struct{}, 8)
	for {
		app, err := apps.AcceptTCP()
		if err != nil {
			return err
		}
		select {
		case slots <- struct{}{}:
		default:
			_ = app.Close()
			continue
		}
		// Serialize worker assignment to avoid competing listener deadlines. No
		// worker means fail closed, never dial from the app network namespace.
		_ = workers.SetDeadline(time.Now().Add(2 * time.Second))
		worker, err := workers.AcceptUnix()
		if err != nil {
			_ = app.Close()
			<-slots
			continue
		}
		go func() { defer func() { <-slots }(); relay(app, worker) }()
	}
}
func relay(a, b net.Conn) {
	defer a.Close()
	defer b.Close()
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(a, b); done <- struct{}{} }()
	go func() { _, _ = io.Copy(b, a); done <- struct{}{} }()
	<-done
	_ = a.Close()
	_ = b.Close()
	<-done
}

// A slot is local bookkeeping, not an authorization boundary. The controller
// still owns the lease, the immutable container and all upstream access.
// Keep the lock held until the actual remote process exits, not just its CLI.
func lockBridgeSlot(dir string, slot int) (*os.File, error) {
	if slot < 0 || slot >= 8 {
		return nil, errors.New("EGRESS_INVALID_SLOT")
	}
	fd, err := syscall.Open(dir+"/egress-worker-"+strconv.Itoa(slot)+".lock", syscall.O_CREAT|syscall.O_RDWR|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, errors.New("EGRESS_SLOT_UNAVAILABLE")
	}
	f := os.NewFile(uintptr(fd), "egress-worker-slot")
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("EGRESS_SLOT_UNAVAILABLE")
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errors.New("EGRESS_SLOT_BUSY")
		}
		return nil, errors.New("EGRESS_SLOT_UNAVAILABLE")
	}
	return f, nil
}

func bridge(slot int) error {
	lock, err := lockBridgeSlot("/tmp/nelvi-wayland", slot)
	if err != nil {
		return err
	}
	defer lock.Close()
	c, err := net.DialTimeout("unix", workerSocket, 2*time.Second)
	if err != nil {
		return errors.New("EGRESS_SOCKET_CONNECT_FAILED")
	}
	defer c.Close()
	return bridgeIO(c, os.Stdin, os.Stdout)
}

func bridgeIO(c net.Conn, input io.Reader, output io.Writer) error {
	done := make(chan error, 2)
	go func() {
		_, err := io.Copy(c, input)
		if err != nil {
			err = errors.New("EGRESS_INPUT_FAILED")
		}
		done <- err
	}()
	go func() {
		_, err := io.Copy(output, c)
		if err != nil {
			err = errors.New("EGRESS_OUTPUT_FAILED")
		}
		done <- err
	}()
	err := <-done
	// In particular, EOF from Docker stdin must close the socket immediately.
	_ = c.Close()
	return err
}
