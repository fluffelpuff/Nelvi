package main

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestProbeGreeting(t *testing.T) {
	for _, tc := range []struct{ name, reply, want string }{{"valid", "RFB 003.008\n", "ready"}, {"invalid", "BAD 003.008\n", "observation-rfb-protocol"}, {"short", "RFB 003.", "observation-rfb-read"}, {"silent", "", "observation-rfb-read"}} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rfb.sock")
			l, err := net.Listen("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			done := make(chan struct{})
			go func() {
				defer close(done)
				c, err := l.Accept()
				if err != nil {
					return
				}
				defer c.Close()
				if tc.name == "silent" {
					time.Sleep(100 * time.Millisecond)
				} else {
					_, _ = c.Write([]byte(tc.reply))
				}
			}()
			got := probeGreeting(path, time.Second, 40*time.Millisecond)
			if got != tc.want {
				t.Fatalf("got %s want %s", got, tc.want)
			}
			<-done
		})
	}
	if got := probeGreeting(filepath.Join(t.TempDir(), "missing"), time.Millisecond, time.Millisecond); got != "observation-rfb-connect" {
		t.Fatal(got)
	}
}
func TestApplicationAlive(t *testing.T) {
	root := t.TempDir()
	write := func(path, value string) {
		t.Helper()
		p := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("1/task/1/children", "2 3")
	write("2/stat", "2 (sway) S 1")
	write("2/cmdline", "sway\x00")
	write("3/stat", "3 (dbus-run-session) S 1")
	write("3/cmdline", "/usr/bin/dbus-run-session\x00")
	write("3/task/3/children", "4 5")
	write("4/stat", "4 (dbus-daemon) S 3")
	write("4/cmdline", "dbus-daemon\x00")
	write("5/stat", "5 (firefox) Z 3")
	write("5/cmdline", "firefox\x00")
	if ok, err := applicationAlive(root); ok || err != nil {
		t.Fatalf("zombie: %v %v", ok, err)
	}
	write("5/stat", "5 (firefox) S 3")
	if ok, err := applicationAlive(root); !ok || err != nil {
		t.Fatalf("live: %v %v", ok, err)
	}
	if got := startupProbe(root, filepath.Join(root, "missing"), "", false); got != "graphics" {
		t.Fatal(got)
	}
	write("not-a-socket", "")
	if got := startupProbe(root, filepath.Join(root, "not-a-socket"), "", false); got != "observation-socket" {
		t.Fatal(got)
	}
}
