//go:build linux && nelvi_native_lab

// Test-image-only root client for the existing private manager socket. No
// listener, Docker access, new manager endpoint or application authority.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

const socket = "/run/nelvi-native-control/manager.sock"
const sessions = "/_nelvi/runtime/v1/sessions"
const installs = "/_nelvi/runtime/v1/installations"

var sessionPath = regexp.MustCompile(`^/_nelvi/runtime/v1/sessions/session-[a-f0-9]{24}/(actions|stream)$`)
var logName = regexp.MustCompile(`^(session-[a-f0-9]{24})(-apk-(resolve|verify|initdb|solve|install|publish)-[a-f0-9]{16}-(create|cleanup))?\.log$`)

func main() {
	if e := run(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
func dial(ctx context.Context) (net.Conn, error) {
	d := net.Dialer{Timeout: 5 * time.Second}
	c, e := d.DialContext(ctx, "unix", socket)
	if e != nil {
		return nil, e
	}
	u, ok := c.(*net.UnixConn)
	if !ok {
		c.Close()
		return nil, fmt.Errorf("not Unix peer")
	}
	raw, e := u.SyscallConn()
	if e != nil {
		c.Close()
		return nil, e
	}
	var cred *syscall.Ucred
	var ce error
	e = raw.Control(func(fd uintptr) { cred, ce = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED) })
	if e != nil || ce != nil || cred == nil || cred.Uid != 0 || cred.Gid != 0 {
		c.Close()
		return nil, fmt.Errorf("unverified manager peer")
	}
	return c, nil
}
func run() error {
	if os.Geteuid() != 0 || os.Getegid() != 0 || len(os.Args) < 2 {
		return fmt.Errorf("lab peer requires root and operation")
	}
	switch os.Args[1] {
	case "keys":
		if len(os.Args) != 2 {
			return fmt.Errorf("invalid key arguments")
		}
		return keys()
	case "diagnostics":
		if len(os.Args) != 2 {
			return fmt.Errorf("invalid diagnostics arguments")
		}
		return diagnostics()
	case "stream", "stream-ngs", "stream-nms":
		if len(os.Args) != 3 || !sessionPath.MatchString(os.Args[2]) || !strings.HasSuffix(os.Args[2], "/stream") {
			return fmt.Errorf("invalid stream path")
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()
		c, e := dial(ctx)
		if e != nil {
			return e
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(time.Hour))
		req, e := http.NewRequest("GET", "http://nelvi-native-local"+os.Args[2], nil)
		if e != nil {
			return e
		}
		req.Header.Set("Connection", "Upgrade")
		protocol := "nelvi-rfb"
		if os.Args[1] == "stream-nms" {
			protocol = "nelvi-nms-v1"
		} else if os.Args[1] == "stream-ngs" {
			protocol = "nelvi-ngs-v1"
		}
		req.Header.Set("Upgrade", protocol)
		if e = req.Write(c); e != nil {
			return e
		}
		br := bufio.NewReader(c)
		resp, e := http.ReadResponse(br, req)
		if e != nil {
			return e
		}
		if resp.StatusCode != 101 || !strings.EqualFold(resp.Header.Get("Upgrade"), protocol) {
			return fmt.Errorf("manager graphics stream unavailable: %d", resp.StatusCode)
		}
		done := make(chan error, 2)
		go func() { _, e := io.Copy(c, os.Stdin); done <- e }()
		go func() { _, e := io.Copy(os.Stdout, br); done <- e }()
		return <-done
	case "post":
		if len(os.Args) != 4 {
			return fmt.Errorf("invalid post arguments")
		}
		p, ct := os.Args[2], os.Args[3]
		if p != sessions && p != sessions+"/revision" && p != sessions+"/inventory" && p != installs && p != installs+"/resolve" && p != installs+"/revision-id" && !(sessionPath.MatchString(p) && strings.HasSuffix(p, "/actions")) {
			return fmt.Errorf("invalid manager path")
		}
		if ct != "application/json" && !strings.HasPrefix(ct, "multipart/form-data; boundary=") {
			return fmt.Errorf("invalid content type")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 31*time.Minute)
		defer cancel()
		tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) }}
		defer tr.CloseIdleConnections()
		req, e := http.NewRequestWithContext(ctx, "POST", "http://nelvi-native-local"+p, os.Stdin)
		if e != nil {
			return e
		}
		req.Header.Set("Content-Type", ct)
		resp, e := (&http.Client{Transport: tr}).Do(req)
		if e != nil {
			return e
		}
		defer resp.Body.Close()
		n, e := io.Copy(os.Stdout, io.LimitReader(resp.Body, (1<<20)+1))
		if e != nil {
			return e
		}
		if n > 1<<20 {
			return fmt.Errorf("manager response too large")
		}
		if resp.StatusCode != 200 {
			return fmt.Errorf("manager status %d", resp.StatusCode)
		}
		return nil
	default:
		return fmt.Errorf("unknown lab peer operation")
	}
}

// Read only retained, root-owned, bounded diagnostic files in the isolated lab.
// Output is local and never uploaded. Escape control characters from APK output.
func diagnostics() error {
	dir := "/var/lib/nelvi/native/sessions/.diagnostics"
	if resolved, e := filepath.EvalSymlinks(dir); os.IsNotExist(e) {
		return nil
	} else if e != nil || resolved != dir {
		return fmt.Errorf("unsafe diagnostic directory")
	}
	st, e := os.Lstat(dir)
	if e != nil {
		return e
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid != 0 || owner.Gid != 0 || !st.IsDir() || st.Mode().Perm() != 0700 {
		return fmt.Errorf("unsafe diagnostic directory ownership")
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		return e
	}
	if len(entries) > 1024 {
		return fmt.Errorf("diagnostic count exceeded")
	}
	for _, entry := range entries {
		if !logName.MatchString(entry.Name()) {
			return fmt.Errorf("unexpected diagnostic entry")
		}
		p := filepath.Join(dir, entry.Name())
		f, e := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if e != nil {
			return e
		}
		st, e := f.Stat()
		if e != nil {
			f.Close()
			return e
		}
		s, ok := st.Sys().(*syscall.Stat_t)
		if !ok || s.Uid != 0 || s.Gid != 0 || s.Nlink != 1 || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() > 64<<10 {
			f.Close()
			return fmt.Errorf("unsafe diagnostic file")
		}
		raw, e := io.ReadAll(io.LimitReader(f, (64<<10)+1))
		f.Close()
		if e != nil {
			return e
		}
		if len(raw) > 64<<10 {
			return fmt.Errorf("diagnostic bound exceeded")
		}
		fmt.Printf("\n--- %s ---\n", entry.Name())
		for _, r := range string(raw) {
			if r == '\n' || r == '\t' || (r >= 32 && r != 127) {
				fmt.Printf("%c", r)
			} else {
				fmt.Printf("\\x%02x", r)
			}
		}
		fmt.Println()
	}
	return nil
}

func keys() error {
	dir := "/opt/nelvi-lab-keys"
	entries, e := os.ReadDir(dir)
	if e != nil {
		return e
	}
	out := map[string][]byte{}
	re := regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9@_.-]{0,127}\.rsa\.pub$`)
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !re.MatchString(entry.Name()) || len(out) >= 64 {
			return fmt.Errorf("invalid trust bundle entry")
		}
		raw, e := os.ReadFile(filepath.Join(dir, entry.Name()))
		if e != nil || len(raw) == 0 || len(raw) > 8192 {
			return fmt.Errorf("invalid trust key")
		}
		out[entry.Name()] = raw
	}
	if len(out) == 0 {
		return fmt.Errorf("missing trust keys")
	}
	return json.NewEncoder(os.Stdout).Encode(out)
}
