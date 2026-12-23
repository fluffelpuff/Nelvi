//go:build linux

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"nelvi/internal/buildinfo"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

// This socket lives only inside the Core container's private filesystem.
// It MUST NOT be published, volume-mounted or routed through the public API.
type hostPeerKey struct{}

const HostDeploymentSocket = "/tmp/nelvi-host-maintenance/control.sock"

func privilegedPeer(conn net.Conn) bool {
	unix, ok := conn.(*net.UnixConn)
	if !ok {
		return false
	}
	raw, err := unix.SyscallConn()
	if err != nil {
		return false
	}
	var allowed bool
	err = raw.Control(func(fd uintptr) {
		cred, e := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
		allowed = e == nil && cred != nil && cred.Uid == 0
	})
	return err == nil && allowed
}

func (s *Server) hostDeploymentHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPost || r.URL.Path != "/maintenance" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if r.Context().Value(hostPeerKey{}) != true {
			http.Error(w, "root Docker exec peer required", http.StatusForbidden)
			return
		}
		var input struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		decoder := json.NewDecoder(io.LimitReader(r.Body, 8193))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || len(input.Params) > 4096 {
			http.Error(w, "invalid host deployment request", http.StatusBadRequest)
			return
		}
		switch input.Method {
		case "system.maintenance.configuration", "system.deployment.status", "system.deployment.prepare":
		default:
			http.Error(w, "unsupported operation", http.StatusBadRequest)
			return
		}
		// Configuration observation is host-only, deliberately not dispatched
		// through the public maintenance method registry.
		if input.Method == "system.maintenance.configuration" {
			var params map[string]json.RawMessage
			if json.Unmarshal(input.Params, &params) != nil || params == nil || len(params) != 0 {
				http.Error(w, "invalid configuration observation parameters", http.StatusBadRequest)
				return
			}
			state, err := s.store.EditionState(r.Context())
			response := protocol.OK("host-maintenance", map[string]any{"edition": state.Edition, "organizationCount": state.OrganizationCount, "basicAllowed": state.BasicAllowed, "adminWorkspace": s.cfg.WorkspaceAdminAddr != "", "deployment": state.Deployment})
			if err != nil {
				response = stateFailure("host-maintenance", err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"coreVersion": buildinfo.Version, "buildMode": buildinfo.BuildMode, "response": response})
			return
		}
		response := protocol.OK("host-maintenance", map[string]any{})
		switch input.Method {
		case "system.deployment.status":
			p, err := s.readPendingUpdate()
			phase := "idle"
			failure := ""
			if err == nil {
				phase = "pending"
				if p.Completed {
					phase = "completed"
				} else if p.Finalization != nil && p.Finalization.Error != "" {
					phase = "failed"
					failure = p.Finalization.Error
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				response = stateFailure("host-maintenance", err)
				break
			}
			response = protocol.OK("host-maintenance", map[string]any{"phase": phase, "operationId": p.ID, "targetRelease": p.TargetRelease, "error": failure})
		case "system.deployment.prepare":
			var plan store.EditionDeployment
			if json.Unmarshal(input.Params, &plan) != nil {
				http.Error(w, "invalid edition deployment", http.StatusBadRequest)
				return
			}
			if err := s.store.BeginEditionDeployment(r.Context(), plan); err != nil {
				response = stateFailure("host-maintenance", err)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"coreVersion": buildinfo.Version, "buildMode": buildinfo.BuildMode, "response": response})
	})
}

// StartHostDeploymentSocket is activated only for the Core (not file-service).
// The directory is 0700 and the socket 0600. Non-root peers are rejected by
// SO_PEERCRED, even when they share the Core container's ordinary application UID.
func (s *Server) StartHostDeploymentSocket() (*http.Server, net.Listener, func(), error) {
	dir := filepath.Dir(HostDeploymentSocket)
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, nil, nil, err
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 || st.Mode().Perm() != 0700 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, nil, nil, fmt.Errorf("host deployment private directory invalid")
	}
	if st, err = os.Lstat(HostDeploymentSocket); err == nil {
		if st.Mode()&os.ModeSocket == 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
			return nil, nil, nil, fmt.Errorf("host socket path tampered")
		}
		active, e := net.DialTimeout("unix", HostDeploymentSocket, 100*time.Millisecond)
		if e == nil {
			_ = active.Close()
			return nil, nil, nil, fmt.Errorf("host socket already active")
		}
		if err = os.Remove(HostDeploymentSocket); err != nil {
			return nil, nil, nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil, err
	}
	listener, err := net.Listen("unix", HostDeploymentSocket)
	if err != nil {
		return nil, nil, nil, err
	}
	if err = os.Chmod(HostDeploymentSocket, 0600); err != nil {
		_ = listener.Close()
		return nil, nil, nil, err
	}
	srv := &http.Server{Handler: s.hostDeploymentHandler(), ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, MaxHeaderBytes: 4096,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, hostPeerKey{}, privilegedPeer(c))
		}}
	return srv, listener, func() { _ = listener.Close(); _ = os.Remove(HostDeploymentSocket) }, nil
}
