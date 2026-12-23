//go:build linux

package servicecontroller

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"nelvi/internal/networkgateway"
	"nelvi/internal/runtimeprovider"
	"net"
	"net/http"
	"strings"
	"syscall"
	"time"
)

const nativeV2ControlDir = "/run/nelvi-native-control"
const nativeV2ControlRoot = "/_nelvi/runtime/v1/sessions"
const nativeV2MaxBody = 1 << 20

type unixNativeV2Runtime struct{ dir string }

// The caller must provide a fresh ownership check for the exact inner daemon,
// runtime container and dedicated control volume. Repository trust is provisioned
// by the release build; no production selection is
// wired here; P11 provisions and verifies that topology.
func NewNativeV2Adapter(verifyTopology func(context.Context) error, runtimeImageID func(context.Context) (string, error)) (*NativeV2Adapter, error) {
	if verifyTopology == nil || runtimeImageID == nil {
		return nil, errors.New("P8_RUNTIME_AUTHORITY_REQUIRED")
	}
	adapter, err := newNativeV2Adapter(verifyTopology, nativeV2ReleasePolicyLoader(verifyTopology, runtimeImageID))
	if err != nil {
		return nil, err
	}
	// Registration already brackets inventory with live topology verification.
	// Check only the immutable release policy here; no live authority is cached.
	adapter.verifyPolicy = func(ctx context.Context) error {
		image, err := runtimeImageID(ctx)
		if err != nil {
			return err
		}
		_, err = nativeV2PolicyForImage(image)
		return err
	}
	return adapter, nil
}

func newNativeV2Adapter(verifyTopology func(context.Context) error, loadPolicy func(context.Context) (NativeV2DeploymentPolicy, error)) (*NativeV2Adapter, error) {
	if verifyTopology == nil || loadPolicy == nil {
		return nil, errors.New("P8_RUNTIME_AUTHORITY_REQUIRED")
	}
	u := unixNativeV2Runtime{dir: nativeV2ControlDir}
	return &NativeV2Adapter{runtime: u, resolve: nativeV2PublishedResolver(u, verifyTopology, loadPolicy), verifyTopology: verifyTopology, apkPolicy: nativeV2APKPolicy(loadPolicy), migrateAPK: nativeV2APKMigrator(u, loadPolicy), gatewayEvidence: networkgateway.ReadNativeGatewayEvidence, verifyPolicy: func(ctx context.Context) error {
		p, err := loadPolicy(ctx)
		if err != nil {
			return err
		}
		return p.validate()
	}}, nil
}

func (u unixNativeV2Runtime) dial(ctx context.Context) (net.Conn, error) {
	const oPath = 0x200000
	dir, err := syscall.Open(u.dir, oPath|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, errors.New("P8_CONTROL_DIRECTORY_UNAVAILABLE")
	}
	defer syscall.Close(dir)
	var info syscall.Stat_t
	if err = syscall.Fstat(dir, &info); err != nil || info.Uid != 0 || info.Gid != 0 || info.Mode&0777 != 0700 {
		return nil, errors.New("P8_CONTROL_DIRECTORY_IDENTITY")
	}
	fd, err := syscall.Openat(dir, "manager.sock", oPath|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, errors.New("P8_CONTROL_SOCKET_UNAVAILABLE")
	}
	defer syscall.Close(fd)
	if err = syscall.Fstat(fd, &info); err != nil || info.Uid != 0 || info.Gid != 0 || info.Mode&syscall.S_IFMT != syscall.S_IFSOCK || info.Mode&0777 != 0600 {
		return nil, errors.New("P8_CONTROL_SOCKET_IDENTITY")
	}
	d := net.Dialer{Timeout: 2 * time.Second}
	conn, err := d.DialContext(ctx, "unix", fmt.Sprintf("/proc/self/fd/%d", fd))
	if err != nil {
		return nil, errors.New("P8_CONTROL_CONNECT_FAILED")
	}
	peer, ok := conn.(*net.UnixConn)
	if !ok {
		conn.Close()
		return nil, errors.New("P8_CONTROL_PEER_INVALID")
	}
	raw, err := peer.SyscallConn()
	if err != nil {
		conn.Close()
		return nil, err
	}
	var cred *syscall.Ucred
	var sockErr error
	err = raw.Control(func(fd uintptr) {
		cred, sockErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	if err != nil || sockErr != nil || cred == nil || cred.Uid != 0 || cred.Gid != 0 || ctx.Err() != nil {
		conn.Close()
		return nil, errors.New("P8_CONTROL_PEER_DENIED")
	}
	return conn, nil
}
func (u unixNativeV2Runtime) call(ctx context.Context, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil || len(body) > nativeV2MaxBody {
		return errors.New("P8_CONTROL_REQUEST_BOUND")
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "http://nelvi-native-local"+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	timeout := 30 * time.Second
	if path == nativeV2ControlRoot+"/migrate" {
		timeout = 14*time.Minute + 15*time.Second
	}
	tr := &http.Transport{DisableKeepAlives: true, DisableCompression: true, ResponseHeaderTimeout: timeout, MaxResponseHeaderBytes: 8192, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp" || addr != "nelvi-native-local:80" {
			return nil, errors.New("P8_CONTROL_TARGET_DENIED")
		}
		return u.dial(ctx)
	}}
	defer tr.CloseIdleConnections()
	client := http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("P8_CONTROL_REQUEST_FAILED")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/json" {
		if path == nativeV2ControlRoot {
			return readNativeSessionStartFailure(resp)
		}
		if path == nativeV2InstallPath+"/revision-id" {
			return readNativeAPKRuntimeFailure(resp)
		}
		return errors.New("P8_CONTROL_RESPONSE_UNVERIFIED")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, nativeV2MaxBody+1))
	if err != nil || len(raw) > nativeV2MaxBody {
		return errors.New("P8_CONTROL_RESPONSE_BOUND")
	}
	if _, ok := out.(*nativeV2Observation); ok {
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || (string(fields["found"]) != "true" && string(fields["found"]) != "false") {
			return errors.New("P8_CONTROL_RESPONSE_MISSING_OBSERVATION")
		}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(out) != nil || dec.Decode(new(any)) != io.EOF {
		return errors.New("P8_CONTROL_RESPONSE_INVALID")
	}
	return ctx.Err()
}
func (u unixNativeV2Runtime) create(ctx context.Context, e nativeV2Execution) (out nativeV2Observation, err error) {
	err = u.call(ctx, nativeV2ControlRoot, e, &out)
	return
}
func (u unixNativeV2Runtime) action(ctx context.Context, id, action string, owner *nativeV2Identity) (out nativeV2Observation, err error) {
	if !runtimeprovider.ValidNativeStreamID(id) {
		return out, errors.New("P8_INVALID_SESSION")
	}
	in := struct {
		Action   string            `json:"action"`
		Identity *nativeV2Identity `json:"identity,omitempty"`
	}{action, owner}
	err = u.call(ctx, nativeV2ControlRoot+"/"+id+"/actions", in, &out)
	return
}
func (u unixNativeV2Runtime) checkUpdate(ctx context.Context) (out NativeUpdateStatus, err error) {
	err = u.call(ctx, nativeV2ControlRoot+"/update", struct{}{}, &out)
	return
}
func (u unixNativeV2Runtime) inventory(ctx context.Context) (out []nativeV2Identity, err error) {
	err = u.call(ctx, nativeV2ControlRoot+"/inventory", struct{}{}, &out)
	if err == nil && out == nil {
		err = errors.New("P8_CONTROL_INVENTORY_UNVERIFIED")
	}
	return
}

type nativeV2StreamConn struct {
	net.Conn
	reader *bufio.Reader
	stop   func() bool
}

func (c *nativeV2StreamConn) Read(p []byte) (int, error) { return c.reader.Read(p) }
func (c *nativeV2StreamConn) Close() error {
	if c.stop != nil {
		c.stop()
	}
	return c.Conn.Close()
}
func (u unixNativeV2Runtime) graphics(ctx context.Context, id string) (io.ReadWriteCloser, error) {
	if !runtimeprovider.ValidNativeStreamID(id) {
		return nil, errors.New("P8_INVALID_SESSION")
	}
	handshake, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	c, err := u.dial(handshake)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(handshake, func() { _ = c.Close() })
	success := false
	defer func() {
		if !success {
			stop()
			c.Close()
		}
	}()
	deadline, _ := handshake.Deadline()
	if err = c.SetDeadline(deadline); err != nil {
		return nil, err
	}
	req, err := http.NewRequest("GET", "http://nelvi-native-local"+nativeV2ControlRoot+"/"+id+"/stream", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "nelvi-rfb")
	if err = req.Write(c); err != nil {
		return nil, err
	}
	// The local endpoint has fixed, small upgrade headers. Keep the buffered
	// bytes after the blank line: WayVNC may already have sent its greeting.
	reader := bufio.NewReader(c)
	resp, err := http.ReadResponse(reader, req)
	if err != nil || resp.StatusCode != 101 || !strings.EqualFold(resp.Header.Get("Upgrade"), "nelvi-rfb") {
		return nil, errors.New("P8_CONTROL_STREAM_UNVERIFIED")
	}
	if !stop() || handshake.Err() != nil {
		return nil, errors.New("P8_CONTROL_STREAM_TIMEOUT")
	}
	if err = c.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	stream := &nativeV2StreamConn{Conn: c, reader: reader, stop: context.AfterFunc(ctx, func() { _ = c.Close() })}
	success = true
	return stream, nil
}

// Keep the Linux control transport independent of arbitrary caller paths and
// do not create its directory here. Only the host-owned P11 volume is valid.
var _ nativeV2Runtime = unixNativeV2Runtime{}

func (u unixNativeV2Runtime) resize(ctx context.Context, id string, owner nativeV2Identity, size runtimeprovider.NativeDisplaySize) (out nativeV2Observation, err error) {
	if !runtimeprovider.ValidNativeStreamID(id) || owner.SessionID != id || size.Validate() != nil {
		return out, errors.New("P7_DISPLAY_SIZE_INVALID")
	}
	in := struct {
		Action   string                            `json:"action"`
		Identity nativeV2Identity                  `json:"identity"`
		Display  runtimeprovider.NativeDisplaySize `json:"display"`
	}{"resize", owner, size}
	err = u.call(ctx, nativeV2ControlRoot+"/"+id+"/actions", in, &out)
	return
}
