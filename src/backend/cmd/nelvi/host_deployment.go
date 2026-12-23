package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"nelvi/internal/server"
)

// The local CLI is intended exclusively for `docker exec --user 0` into an
// already ownership-verified Core container. No password or bearer token is
// forwarded, and the server authenticates the Unix peer credentials.
func runHostDeploymentCommand(args []string) error {
	if len(args) != 3 || args[0] != "rpc" {
		return errors.New("usage: nelvi-core host-maintenance rpc METHOD PARAMS_JSON")
	}
	method := args[1]
	switch method {
	case "system.maintenance.configuration", "system.deployment.status", "system.deployment.prepare":
	default:
		return errors.New("operation is not a host-maintenance method")
	}
	params := json.RawMessage(args[2])
	if len(params) > 4096 || !json.Valid(params) {
		return errors.New("invalid deployment params")
	}
	payload, _ := json.Marshal(map[string]any{"method": method, "params": params})
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", server.HostDeploymentSocket)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 7 * time.Second}
	res, err := client.Post("http://nelvi-host/maintenance", "application/json", bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("local Core deployment channel unavailable: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("local Core deployment refused request (%d)", res.StatusCode)
	}
	out, err := io.ReadAll(io.LimitReader(res.Body, 8192))
	if err != nil {
		return err
	}
	if !json.Valid(out) {
		return errors.New("Core returned invalid host response")
	}
	_, err = os.Stdout.Write(out)
	return err
}
