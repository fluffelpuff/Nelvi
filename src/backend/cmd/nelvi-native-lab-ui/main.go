//go:build nelvi_native_lab

// Local-only, capability-protected developer UI. No Angular build, Core
// listener, Docker socket, production account or remote VNC port is used.
package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"nelvi/internal/buildinfo"
	"nelvi/internal/ws"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed index.html lab.js lab.css graphics-test.js
var assets embed.FS
var instanceRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
var sessionRE = regexp.MustCompile(`^session-[a-f0-9]{24}$`)
var actions = map[string][]string{
	"current": {"current"}, "setup": {"setup"}, "rebuild": {"rebuild"}, "install": {"install", "firefox"}, "start": {"start", "firefox"}, "start-ngs": {"start", "firefox-ngs"}, "stop": {"stop", "firefox"}, "status": {"status"}, "logs": {"logs"}, "engine": {"test", "engine"}, "index": {"test", "apk-index"}, "resolve": {"test", "apk-resolve"}, "all": {"test", "all"}, "graphics": {"test", "graphics"}, "limits": {"test", "limits"}, "recovery": {"test", "recovery"},
}

type labUI struct {
	root, instance, host, token, commandPath string
	mu                                       sync.Mutex
	streaming                                bool
	mediaStreaming                           bool
	streamWaiting                            bool
	streamDone                               chan struct{}
	graphicsMu                               sync.Mutex
	graphicsRoot                             string
	graphicsOutput                           string
}

func main() {
	if e := run(); e != nil {
		log.Fatal(e)
	}
}
func run() error {
	if len(os.Args) != 4 || !instanceRE.MatchString(os.Args[2]) {
		return fmt.Errorf("usage: lab-ui ROOT INSTANCE LAB_CLI")
	}
	root, e := filepath.EvalSymlinks(os.Args[1])
	if e != nil {
		return e
	}
	if !filepath.IsAbs(root) {
		return fmt.Errorf("absolute paths required")
	}
	if e = verifyLabSourceVersion(root); e != nil {
		return e
	}
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return e
	}
	defer l.Close()
	b := make([]byte, 32)
	if _, e = rand.Read(b); e != nil {
		return e
	}
	u := &labUI{commandPath: os.Args[3], root: root, instance: os.Args[2], host: l.Addr().String(), token: hex.EncodeToString(b)}
	defer u.closeGraphicsTest()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	server := &http.Server{Handler: u, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 40 * time.Minute, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192, BaseContext: func(net.Listener) context.Context { return ctx }}
	fmt.Printf("Native Runtime Lab %s (local only): http://%s/%s/\n", buildinfo.Version, u.host, u.token)
	go func() { <-ctx.Done(); _ = server.Close() }()
	e = server.Serve(l)
	if e == http.ErrServerClosed {
		return nil
	}
	return e
}
func (u *labUI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// The random local URL is the only UI authority; strict Host and Origin
	// checks also reject DNS rebinding and cross-origin control/stream access.
	if r.Host != u.host || r.URL.RawPath != "" || r.URL.RawQuery != "" || strings.Contains(r.URL.Path, "\\") {
		http.NotFound(w, r)
		return
	}
	token, p, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if !ok || subtle.ConstantTimeCompare([]byte(token), []byte(u.token)) != 1 {
		http.NotFound(w, r)
		return
	}
	if strings.Contains(p, "..") || strings.Contains(p, "//") {
		http.NotFound(w, r)
		return
	}
	origin := "http://" + u.host
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data: blob:; font-src 'self'; connect-src 'self' ws://"+u.host+"; worker-src 'self' blob:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	switch {
	case p == "" || p == "lab.js" || p == "lab.css" || p == "graphics-test.js":
		if r.Method != "GET" {
			http.Error(w, "GET required", 405)
			return
		}
		name := p
		ct := "text/javascript; charset=utf-8"
		if name == "" {
			name = "index.html"
			ct = "text/html; charset=utf-8"
		}
		if name == "lab.css" {
			ct = "text/css; charset=utf-8"
		}
		b, e := assets.ReadFile(name)
		if e != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", ct)
		_, _ = w.Write(b)
	case strings.HasPrefix(p, "ngw-test/"):
		u.graphicsTest(w, r, strings.TrimPrefix(p, "ngw-test/"), origin)
	case strings.HasPrefix(p, "novnc/"):
		if r.Method != "GET" {
			http.Error(w, "GET required", 405)
			return
		}
		base := filepath.Join(u.root, "src/frontend/src/vendor/novnc")
		path := filepath.Join(base, strings.TrimPrefix(p, "novnc/"))
		resolved, e := filepath.EvalSymlinks(path)
		st, se := os.Stat(path)
		if e != nil || se != nil || resolved != path || !st.Mode().IsRegular() || !strings.HasPrefix(path, base+string(filepath.Separator)) {
			http.NotFound(w, r)
			return
		}
		if filepath.Ext(path) == ".js" {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		}
		http.ServeFile(w, r, path)
	case strings.HasPrefix(p, "action/"):
		if r.Method != "POST" || r.Header.Get("Origin") != origin {
			http.Error(w, "local origin and POST required", 403)
			return
		}
		if p == "action/resize" {
			var body struct {
				Session       string
				Width, Height int
			}
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
			d.DisallowUnknownFields()
			if d.Decode(&body) != nil || d.Decode(new(any)) != io.EOF || !sessionRE.MatchString(body.Session) || body.Width < 320 || body.Width > 3840 || body.Height < 240 || body.Height > 2160 {
				http.Error(w, "invalid display", 400)
				return
			}
			u.action(w, r, []string{"resize", body.Session + ":" + strconv.Itoa(body.Width) + ":" + strconv.Itoa(body.Height)})
			return
		}
		args, ok := actions[strings.TrimPrefix(p, "action/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		u.action(w, r, args)
	case strings.HasPrefix(p, "stream/") || strings.HasPrefix(p, "stream-ngs/") || strings.HasPrefix(p, "stream-nms/"):
		if r.Method != "GET" || r.Header.Get("Origin") != origin {
			http.Error(w, "local stream origin required", 403)
			return
		}
		ngs := strings.HasPrefix(p, "stream-ngs/")
		media := strings.HasPrefix(p, "stream-nms/")
		id := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(p, "stream/"), "stream-ngs/"), "stream-nms/")
		if !sessionRE.MatchString(id) {
			http.NotFound(w, r)
			return
		}
		if media {
			u.mediaStream(w, r, id, origin)
		} else {
			u.stream(w, r, id, origin, ngs)
		}
	default:
		http.NotFound(w, r)
	}
}
func (u *labUI) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, u.commandPath, append([]string{u.root, u.instance}, args...)...)
	cmd.Dir = filepath.Join(u.root, "host")
	return cmd
}

type tailBuffer struct {
	mu   sync.Mutex
	data []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	const cap = 2 << 20
	if n >= cap {
		b.data = append(b.data[:0], p[n-cap:]...)
	} else {
		if over := len(b.data) + n - cap; over > 0 {
			copy(b.data, b.data[over:])
			b.data = b.data[:len(b.data)-over]
		}
		b.data = append(b.data, p...)
	}
	return n, nil
}
func (u *labUI) action(w http.ResponseWriter, r *http.Request, args []string) {
	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Minute)
	defer cancel()
	cmd := u.command(ctx, args...)
	out := &tailBuffer{}
	cmd.Stdout, cmd.Stderr = out, out
	e := cmd.Run()
	w.Header().Set("Content-Type", "application/json")
	if e != nil {
		w.WriteHeader(503)
	}
	_ = json.NewEncoder(w).Encode(struct {
		OK     bool   `json:"ok"`
		Output string `json:"output"`
	}{e == nil, string(out.data)})
}
func (u *labUI) stream(w http.ResponseWriter, r *http.Request, id, origin string, ngs bool) {
	if !u.admitStream(r.Context(), ngs) {
		http.Error(w, "lab stream already attached", 409)
		return
	}
	defer u.releaseStream()
	ctx, cancel := context.WithTimeout(r.Context(), time.Hour)
	defer cancel()
	op := "stream"
	if ngs {
		op = "stream-ngs"
	}
	cmd := u.command(ctx, op, id)
	input, e := cmd.StdinPipe()
	if e != nil {
		http.Error(w, "stream unavailable", 503)
		return
	}
	output, e := cmd.StdoutPipe()
	if e != nil {
		input.Close()
		http.Error(w, "stream unavailable", 503)
		return
	}
	cmd.Stderr = io.Discard
	if ngs {
		cmd.Stderr = os.Stderr
	}
	cmd.WaitDelay = time.Second
	if e = cmd.Start(); e != nil {
		input.Close()
		output.Close()
		http.Error(w, "stream unavailable", 503)
		return
	}
	defer func() { cancel(); input.Close(); output.Close(); _ = cmd.Wait() }()
	if ngs {
		conn, e := ws.UpgradeNative(w, r, ws.OriginPolicy{AllowedOrigins: []string{origin}}, "nelvi-ngs-v1")
		if e != nil {
			http.Error(w, "invalid stream upgrade", 400)
			return
		}
		defer conn.Close()
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		done := make(chan struct{}, 2)
		go func() { _, _ = io.Copy(input, b); _ = input.Close(); _ = b.Close(); done <- struct{}{} }()
		go func() { _, _ = io.Copy(b, output); _ = b.Close(); done <- struct{}{} }()
		_ = ws.BridgeNativeLabNGS(ctx, conn, a)
		_ = b.Close()
		_ = input.Close()
		_ = output.Close()
		<-done
		<-done
		return
	}
	conn, e := ws.UpgradeBinary(w, r, ws.OriginPolicy{AllowedOrigins: []string{origin}})
	if e != nil {
		http.Error(w, "invalid stream upgrade", 400)
		return
	}
	defer conn.Close()
	_ = ws.BridgeBinary(ctx, conn, input, output)
}

// A fresh authorized WS-only fallback can arrive as the old NGS subprocess
// is still being reaped. Admit at most one waiting attachment and never run
// two controlling processes concurrently. VNC keeps immediate rejection.
func (u *labUI) admitStream(ctx context.Context, ngs bool) bool {
	u.mu.Lock()
	if u.streamWaiting {
		u.mu.Unlock()
		return false
	}
	if u.streaming {
		if !ngs {
			u.mu.Unlock()
			return false
		}
		u.streamWaiting = true
		done := u.streamDone
		u.mu.Unlock()
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		ok := false
		select {
		case <-done:
			ok = true
		case <-ctx.Done():
		case <-timer.C:
		}
		u.mu.Lock()
		u.streamWaiting = false
		if !ok || u.streaming || ctx.Err() != nil {
			u.mu.Unlock()
			return false
		}
	}
	if ctx.Err() != nil {
		u.mu.Unlock()
		return false
	}
	u.streaming = true
	u.streamDone = make(chan struct{})
	u.mu.Unlock()
	return true
}
func (u *labUI) releaseStream() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.streaming {
		u.streaming = false
		close(u.streamDone)
		u.streamDone = nil
	}
}

// NMS is independently bounded and never holds the graphics attachment lock.
func (u *labUI) mediaStream(w http.ResponseWriter, r *http.Request, id, origin string) {
	u.mu.Lock()
	if u.mediaStreaming {
		u.mu.Unlock()
		http.Error(w, "media already attached", 409)
		return
	}
	u.mediaStreaming = true
	u.mu.Unlock()
	defer func() { u.mu.Lock(); u.mediaStreaming = false; u.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(r.Context(), time.Hour)
	defer cancel()
	cmd := u.command(ctx, "stream-nms", id)
	input, e := cmd.StdinPipe()
	if e != nil {
		http.Error(w, "media unavailable", 503)
		return
	}
	defer input.Close()
	output, e := cmd.StdoutPipe()
	if e != nil {
		http.Error(w, "media unavailable", 503)
		return
	}
	defer output.Close()
	cmd.Stderr = os.Stderr
	cmd.WaitDelay = time.Second
	if e = cmd.Start(); e != nil {
		http.Error(w, "media unavailable", 503)
		return
	}
	defer func() { cancel(); input.Close(); output.Close(); _ = cmd.Wait() }()
	c, e := ws.UpgradeNative(w, r, ws.OriginPolicy{AllowedOrigins: []string{origin}}, "nelvi-nms-v1")
	if e != nil {
		return
	}
	defer c.Close()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(input, b); _ = input.Close(); _ = b.Close(); done <- struct{}{} }()
	go func() { _, _ = io.Copy(b, output); _ = b.Close(); done <- struct{}{} }()
	_ = ws.BridgeNativeEnvelopes(ctx, c, a)
	_ = b.Close()
	_ = input.Close()
	_ = output.Close()
	<-done
	<-done
}
