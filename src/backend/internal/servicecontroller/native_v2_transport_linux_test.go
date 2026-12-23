package servicecontroller

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestNativeV2PrivateUnixTransport(t *testing.T) {
	if os.Geteuid() != 0 || os.Getegid() != 0 {
		t.Skip("root-owned local endpoint required")
	}
	dir, err := os.MkdirTemp("", "p8-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "manager.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err = os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	var malformed atomic.Bool
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == nativeV2ControlRoot+"/"+fixtureID+"/stream" {
			c, b, e := w.(http.Hijacker).Hijack()
			if e != nil {
				return
			}
			defer c.Close()
			_, _ = b.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: nelvi-rfb\r\n\r\nRFB 003.008\n")
			_ = b.Flush()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if malformed.Load() {
			_, _ = io.WriteString(w, `{}`)
			return
		}
		_, _ = io.WriteString(w, `{"found":false}`)
	})}
	go server.Serve(l)
	defer server.Close()
	u := unixNativeV2Runtime{dir: dir}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if o, e := u.action(ctx, fixtureID, "status", nil); e != nil || o.Found {
		t.Fatalf("status: %+v %v", o, e)
	}
	stream, e := u.graphics(ctx, fixtureID)
	if e != nil {
		t.Fatal(e)
	}
	defer stream.Close()
	b := make([]byte, 12)
	if _, e = io.ReadFull(stream, b); e != nil || string(b) != "RFB 003.008\n" {
		t.Fatalf("buffered stream: %q %v", b, e)
	}
	malformed.Store(true)
	if _, e = u.action(ctx, fixtureID, "status", nil); e == nil {
		t.Fatal("missing observation accepted")
	}
	if e = os.Rename(path, path+".old"); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink(path+".old", path); e != nil {
		t.Fatal(e)
	}
	if _, e = u.dial(ctx); e == nil {
		t.Fatal("symlink accepted")
	}
}
