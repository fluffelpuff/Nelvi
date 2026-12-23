package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Only the dedicated controller/manager transport mount may expose the local
// listener. P11 provisions and verifies its Docker ownership. Never share the
// runtime data volume, its journal, or this mount with application sandboxes.
const providerControlDir = "/run/nelvi-native-control"
const providerControlRoot = "/_nelvi/runtime/v1/sessions"

func rootProviderPeer(c *net.UnixConn) bool {
	raw, e := c.SyscallConn()
	if e != nil {
		return false
	}
	var cred *syscall.Ucred
	var sockErr error
	e = raw.Control(func(fd uintptr) {
		cred, sockErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	return e == nil && sockErr == nil && cred != nil && cred.Uid == 0 && cred.Gid == 0
}

type providerListener struct{ *net.UnixListener }

func (l providerListener) Accept() (net.Conn, error) {
	for {
		c, e := l.AcceptUnix()
		if e != nil {
			return nil, e
		}
		if rootProviderPeer(c) {
			return c, nil
		}
		_ = c.Close()
	}
}

// StartProviderControl is dormant until an explicit, owned control volume is
// attached. A stale socket or unverified mount blocks startup, not cleanup of
// an unknown endpoint. No TCP listener and no Docker socket are required.
func (m *Manager) StartProviderControl(ctx context.Context) (func(), error) {
	if _, e := os.Lstat(providerControlDir); os.IsNotExist(e) {
		return func() {}, nil
	} else if e != nil {
		return nil, e
	}
	if _, e := ownedDirectory(providerControlDir); e != nil {
		return nil, e
	}
	raw, e := os.ReadFile("/proc/self/mountinfo")
	if e != nil {
		return nil, e
	}
	mounted := false
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) > 6 && f[4] == providerControlDir {
			if mounted {
				return nil, errors.New("P8_CONTROL_MULTIPLE_MOUNTS")
			}
			mounted = true
		}
	}
	if !mounted {
		return nil, errors.New("P8_CONTROL_MOUNT_REQUIRED")
	}
	path := filepath.Join(providerControlDir, "manager.sock")
	if st, statErr := os.Lstat(path); statErr == nil {
		owner, ok := st.Sys().(*syscall.Stat_t)
		if !ok || owner.Uid != 0 || owner.Gid != 0 || st.Mode()&os.ModeSocket == 0 || st.Mode().Perm() != 0600 {
			return nil, errors.New("P8_CONTROL_SOCKET_EXISTS")
		}
		peer, dialErr := net.DialTimeout("unix", path, time.Second)
		if peer != nil {
			_ = peer.Close()
		}
		if !errors.Is(dialErr, syscall.ECONNREFUSED) {
			return nil, errors.New("P8_CONTROL_SOCKET_EXISTS")
		}
		cur, err := os.Lstat(path)
		if err != nil || !os.SameFile(st, cur) {
			return nil, errors.New("P8_CONTROL_SOCKET_CHANGED")
		}
		if err = os.Remove(path); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(statErr) {
		return nil, statErr
	}
	l, e := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if e != nil {
		return nil, e
	}
	l.SetUnlinkOnClose(false)
	original, e := os.Lstat(path)
	if e != nil {
		l.Close()
		return nil, e
	}
	clean := func() {
		_ = l.Close()
		if st, e := os.Lstat(path); e == nil && os.SameFile(original, st) {
			_ = os.Remove(path)
		}
	}
	if e = os.Chmod(path, 0600); e != nil {
		clean()
		return nil, e
	}
	lifetime, cancel := context.WithCancel(ctx)
	server := &http.Server{Handler: providerControlHandler{manager: m}, ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 10 * time.Second, IdleTimeout: 2 * time.Second, MaxHeaderBytes: 8192, BaseContext: func(net.Listener) context.Context { return lifetime }}
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(providerListener{l}) }()
	return func() { cancel(); _ = server.Close(); <-done; clean() }, nil
}

type providerControlHandler struct{ manager *Manager }
type providerControlAction struct {
	Action   string            `json:"action"`
	Identity *ProviderIdentity `json:"identity,omitempty"`
	Display  *DisplaySize      `json:"display,omitempty"`
}

func providerDecode(w http.ResponseWriter, r *http.Request, target any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	d.DisallowUnknownFields()
	return d.Decode(target) == nil && d.Decode(new(any)) == io.EOF
}
func (h providerControlHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" || r.URL.RawPath != "" || r.Header.Get("Origin") != "" {
		http.Error(w, "invalid local request", 400)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/stream") {
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, providerControlRoot+"/"), "/stream")
		if r.Method != "GET" || !(r.Header.Get("Upgrade") == "nelvi-ngs-v1" || r.Header.Get("Upgrade") == "nelvi-nms-v1" || strings.EqualFold(r.Header.Get("Upgrade"), "nelvi-rfb")) || !sessionID.MatchString(id) {
			http.Error(w, "invalid local stream", 400)
			return
		}
		h.stream(w, r, id)
		return
	}
	if r.Method != "POST" {
		http.Error(w, "POST required", 405)
		return
	}
	if r.URL.Path == providerResolvePath {
		h.installOperation(w, r, false)
		return
	}
	if r.URL.Path == providerInstallPath {
		h.install(w, r)
		return
	}
	if r.URL.Path == providerControlRoot+"/migrate" {
		var in nativeAPKMigrationRequest
		if !providerDecode(w, r, &in) {
			http.Error(w, "invalid migration request", 400)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 14*time.Minute)
		defer cancel()
		out, err := h.manager.migrateNativeAPK(ctx, in)
		if err != nil {
			writeAPKDiagnostic(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var out any
	var err error
	resizeAction := false
	switch r.URL.Path {
	case providerRevisionPath:
		var p providerInstallRequest
		if !providerDecode(w, r, &p) {
			http.Error(w, "invalid local revision plan", 400)
			return
		}
		var identity struct{ Revision, Snapshot string }
		identity.Revision, err = p.resolvedRevisionID()
		if err == nil {
			p.Plan.Packages = nil
			identity.Snapshot, err = p.Plan.snapshotID()
		}
		out = identity
	case providerControlRoot:
		var e ProviderExecution
		if !providerDecode(w, r, &e) {
			http.Error(w, "invalid local execution", 400)
			return
		}
		out, err = h.manager.ProviderStart(ctx, e)
	case providerControlRoot + "/revision":
		var identity ProviderIdentity
		if !providerDecode(w, r, &identity) {
			http.Error(w, "invalid local revision binding", 400)
			return
		}
		out, err = h.manager.providerRevision(ctx, identity)
	case providerControlRoot + "/update":
		var empty struct{}
		if !providerDecode(w, r, &empty) {
			http.Error(w, "invalid local update request", 400)
			return
		}
		out, err = h.manager.CheckNativeUpdate()
	case providerControlRoot + "/inventory":
		var empty struct{}
		if !providerDecode(w, r, &empty) {
			http.Error(w, "invalid local inventory", 400)
			return
		}
		out, err = h.manager.ProviderInventory()
	default:
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, providerControlRoot+"/"), "/")
		if !strings.HasPrefix(r.URL.Path, providerControlRoot+"/") || len(parts) != 2 || parts[1] != "actions" || !sessionID.MatchString(parts[0]) {
			http.NotFound(w, r)
			return
		}
		var a providerControlAction
		if !providerDecode(w, r, &a) || (a.Identity != nil && a.Identity.SessionID != parts[0]) || (a.Action != "resize" && a.Display != nil) {
			http.Error(w, "invalid local action", 400)
			return
		}
		switch a.Action {
		case "native-metrics":
			if a.Identity != nil {
				http.Error(w, "unexpected identity", 400)
				return
			}
			out, err = h.manager.ProviderMetrics(ctx, parts[0])
		case "native-status":
			if a.Identity != nil {
				http.Error(w, "unexpected identity", 400)
				return
			}
			out, err = h.manager.ProviderObserve(ctx, parts[0])
		case "native-startup-status", "terminate", "suspend", "start", "resize", "native-diagnostics", "native-diagnostics-raw", "native-gateway-network", "native-gateway-attach", "native-gateway-detach":
			if a.Identity == nil || !a.Identity.valid() {
				http.Error(w, "missing local binding", 400)
				return
			}
			if a.Action == "native-gateway-network" {
				out, err = h.manager.ProviderNetwork(ctx, *a.Identity)
			} else if a.Action == "native-gateway-attach" {
				out, err = h.manager.ProviderGatewayAttach(ctx, *a.Identity)
			} else if a.Action == "native-gateway-detach" {
				out, err = h.manager.ProviderGatewayDetach(ctx, *a.Identity)
			} else if a.Action == "terminate" {
				out, err = h.manager.ProviderStop(ctx, *a.Identity)
			} else if a.Action == "resize" {
				resizeAction = true
				if a.Display == nil || !a.Display.valid() {
					http.Error(w, "invalid display", 400)
					return
				}
				out, err = h.manager.ProviderResize(ctx, *a.Identity, *a.Display)
			} else if a.Action == "native-diagnostics" || a.Action == "native-diagnostics-raw" {
				out, err = h.manager.ProviderDiagnostics(ctx, *a.Identity, a.Action == "native-diagnostics-raw")
			} else if a.Action == "suspend" || a.Action == "start" {
				out, err = h.manager.ProviderPause(ctx, *a.Identity, a.Action == "suspend")
			} else {
				out, err = h.manager.ProviderProbe(ctx, *a.Identity)
			}
		default:
			http.Error(w, "unsupported local action", 400)
			return
		}
	}
	if err != nil {
		if r.URL.Path == providerControlRoot {
			writeSessionStartDiagnostic(w, err)
			return
		}
		if r.URL.Path == providerRevisionPath {
			writeAPKDiagnostic(w, err)
			return
		}
		if resizeAction {
			http.Error(w, resizeErrorCode(err), 503)
			return
		}
		http.Error(w, "local runtime operation unverified", 503)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}
func (h providerControlHandler) stream(w http.ResponseWriter, r *http.Request, id string) {
	ctx, cancel := context.WithTimeout(r.Context(), time.Hour)
	defer cancel()
	s, e := h.manager.ProviderStatus(id)
	if e != nil || !s.Found {
		http.Error(w, "local stream unavailable", 503)
		return
	}
	protocol := ""
	upgrade := "nelvi-rfb"
	if r.Header.Get("Upgrade") == "nelvi-nms-v1" {
		protocol = "nelvi-nms-v1"
		upgrade = protocol
	} else if r.Header.Get("Upgrade") == "nelvi-ngs-v1" {
		protocol = "nelvi-ngs-v1"
		upgrade = protocol
	}
	stream, e := h.manager.ProviderGraphics(ctx, s.Identity, protocol)
	if e != nil {
		http.Error(w, "local stream unavailable", 503)
		return
	}
	defer stream.Close()
	hijack, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "local upgrade unavailable", 503)
		return
	}
	conn, rw, e := hijack.Hijack()
	if e != nil {
		return
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close(); _ = stream.Close() })
	defer stop()
	_ = conn.SetDeadline(time.Time{})
	if _, e = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: " + upgrade + "\r\n\r\n"); e != nil {
		return
	}
	if e = rw.Flush(); e != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(stream, rw); done <- struct{}{} }()
	go func() { _, _ = io.Copy(conn, stream); done <- struct{}{} }()
	select {
	case <-ctx.Done():
	case <-done:
	}
	_ = conn.Close()
	_ = stream.Close()
}
