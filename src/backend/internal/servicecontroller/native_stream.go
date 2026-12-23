package servicecontroller

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/ws"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Only the existing controller may execute the fixed RFB socket bridge.
func (c *DockerController) reserveNativeStream(ctx context.Context, id string) (string, func(), error) {
	if err := c.lockNativeOperation(ctx); err != nil {
		return "", nil, err
	}
	defer c.mu.Unlock()
	if err := c.nativeReady(ctx); err != nil {
		return "", nil, err
	}
	n, err := c.nativeInspect(ctx, id)
	if err != nil {
		return "", nil, err
	}
	if n == nil || !n.State.Running || n.State.Paused {
		return "", nil, errors.New("native session not running")
	}
	if c.nativeStreams == nil {
		c.nativeStreams = make(map[string]bool)
	}
	if c.nativeStreams[id] {
		return "", nil, errors.New("native stream already attached")
	}
	c.nativeStreams[id] = true
	return n.ID, func() { c.mu.Lock(); delete(c.nativeStreams, id); c.mu.Unlock() }, nil
}

type nativeStreamController interface {
	NativeFixtureStream(http.ResponseWriter, *http.Request, string)
}

func (c *DockerController) NativeFixtureStream(w http.ResponseWriter, r *http.Request, id string) {
	if c.cfg.NativeV2 != nil {
		c.nativeV2Stream(w, r, id)
		return
	}
	check, cancelCheck := context.WithTimeout(r.Context(), 8*time.Second)
	container, release, err := c.reserveNativeStream(check, id)
	cancelCheck()
	if err != nil {
		log.Printf("native stream reservation failed: session=%s", id)
		http.Error(w, "native stream unavailable", 503)
		return
	}
	defer release()
	runner, ok := c.runner.(execRunner)
	if !ok {
		http.Error(w, "native stream unavailable", 503)
		return
	}
	if err := os.MkdirAll(runner.configDir, 0700); err != nil {
		http.Error(w, "native stream unavailable", 503)
		return
	}
	conn, err := ws.UpgradeBinary(w, r, ws.OriginPolicy{AllowMissingOrigin: true})
	if err != nil {
		http.Error(w, "invalid native stream upgrade", 400)
		return
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(r.Context(), time.Hour)
	defer cancel()
	cmd := exec.CommandContext(ctx, runner.binary, dockerCLIArgs(runner.host, "exec", "-i", container, "/usr/local/bin/nelvi-native-rfb")...)
	cmd.WaitDelay = time.Second
	cmd.Dir = c.cfg.TempDir
	cmd.Env = append(os.Environ(), "DOCKER_CONFIG="+runner.configDir)
	stderr := &nativeBridgeDiagnostics{}
	cmd.Stderr = stderr
	input, err := cmd.StdinPipe()
	if err != nil {
		return
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	if err := cmd.Start(); err != nil {
		log.Printf("native RFB bridge start failed: session=%s", id)
		return
	}
	reason := bridgeNativeStream(ctx, conn, input, output)
	_ = input.Close()
	wait := make(chan error, 1)
	go func() { wait <- cmd.Wait() }()
	if reason != "bridge-output-closed" {
		cancel()
	}
	var waitErr error
	select {
	case waitErr = <-wait:
	case <-time.After(time.Second):
		cancel()
		waitErr = <-wait
	}
	if waitErr != nil || stderr.total > 0 || reason == "bridge-output-closed" {
		exit := -1
		if cmd.ProcessState != nil {
			exit = cmd.ProcessState.ExitCode()
		}
		log.Printf("native RFB bridge ended: session=%s reason=%s exit=%d diagnostic=%s stderrBytes=%d", id, reason, exit, stderr.code(), stderr.total)
	}
}
func bridgeNativeStream(ctx context.Context, conn *ws.Conn, input io.WriteCloser, output io.Reader) string {
	return ws.BridgeBinary(ctx, conn, input, output)
}

// Keep a bounded sample only for exact, allowlisted diagnostics. Never forward
// arbitrary application-controlled output, paths or credentials to a client.
type nativeBridgeDiagnostics struct {
	sample bytes.Buffer
	total  uint64
}

func (d *nativeBridgeDiagnostics) Write(p []byte) (int, error) {
	d.total += uint64(len(p))
	if left := 256 - d.sample.Len(); left > 0 {
		_, _ = d.sample.Write(p[:min(left, len(p))])
	}
	return len(p), nil
}
func (d *nativeBridgeDiagnostics) code() string {
	for _, line := range strings.Split(d.sample.String(), "\n") {
		switch strings.TrimSpace(line) {
		case "RFB_SOCKET_CONNECT_FAILED", "RFB_INPUT_FAILED", "RFB_OUTPUT_FAILED", "EGRESS_SLOT_BUSY", "EGRESS_SLOT_UNAVAILABLE", "EGRESS_SOCKET_CONNECT_FAILED", "EGRESS_INPUT_FAILED", "EGRESS_OUTPUT_FAILED", "EGRESS_INVALID_SLOT":
			return strings.TrimSpace(line)
		}
	}
	if strings.Contains(d.sample.String(), "runtime: failed to create new OS thread") || strings.Contains(d.sample.String(), "fatal error: newosproc") {
		return "GO_THREAD_CREATION_FAILED"
	}
	if d.total > 0 {
		return "unclassified"
	}
	return "none"
}
func (c *Client) NativeFixtureStream(w http.ResponseWriter, r *http.Request, id string) {
	if !runtimeprovider.ValidNativeStreamID(id) || !runtimeprovider.NativeStreamUpgrade(r) {
		http.Error(w, "invalid native stream", 400)
		return
	}
	transport := c.http.Transport
	if transport == nil {
		t := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext, ResponseHeaderTimeout: 10 * time.Second, DisableCompression: true}
		defer t.CloseIdleConnections()
		transport = t
	}
	proxy, err := runtimeprovider.NativeStreamProxy(c.baseURL, "/v1/native-fixture/"+id+"/stream", "Bearer "+c.token, transport)
	if err != nil {
		http.Error(w, "native stream unavailable", 503)
		return
	}
	proxy.ServeHTTP(w, r)
}
func (a *httpAPI) nativeFixtureStream(w http.ResponseWriter, r *http.Request) {
	if !a.authorized(w, r) {
		return
	}
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/native-fixture/"), "/stream")
	if !runtimeprovider.ValidNativeStreamID(id) || !runtimeprovider.NativeStreamUpgrade(r) || r.Header.Get("Origin") != "" {
		http.Error(w, "invalid private native stream", 400)
		return
	}
	controller, ok := a.controller.(nativeStreamController)
	if !ok {
		http.Error(w, "native stream unavailable", 503)
		return
	}
	controller.NativeFixtureStream(w, r, id)
}
