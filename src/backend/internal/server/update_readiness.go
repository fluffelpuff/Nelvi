package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nelvi/internal/buildinfo"
)

// Called only by the update finalizer. A managed deployment
// must actually serve its target release before normal admission resumes.
func (s *Server) verifyManagedUpdateReadiness(ctx context.Context) error {
	artifact := runningReleaseArtifact()
	root := filepath.Join("/nelvi/releases", artifact)
	if s.cfg.DistributionDir != filepath.Join(root, "distribution") {
		return nil
	} // non-managed installations
	if _, ready := s.serviceHealthSnapshot(ctx); !ready {
		return errors.New("CORE_DEPENDENCIES_NOT_READY")
	}
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	get := func(url string, max int64) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		res, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		if res.StatusCode < 200 || res.StatusCode >= 300 {
			return nil, fmt.Errorf("HTTP %d", res.StatusCode)
		}
		raw, err := io.ReadAll(io.LimitReader(res.Body, max+1))
		if err != nil {
			return nil, err
		}
		if int64(len(raw)) > max {
			return nil, errors.New("RESPONSE_TOO_LARGE")
		}
		return raw, nil
	}
	check := func(url, status, role, version string) error {
		raw, err := get(url, 65536)
		if err != nil {
			return err
		}
		var doc struct {
			Status, Role, Version string
			OK                    bool
		}
		if json.Unmarshal(raw, &doc) != nil || (status != "" && doc.Status != status) || (status == "" && role == "" && !doc.OK) || (role != "" && doc.Role != role) || (version != "" && doc.Version != version) {
			return errors.New("SERVICE_IDENTITY_OR_READINESS_MISMATCH")
		}
		return nil
	}
	if err := check("http://nelvi-file-service:8081/health/ready", "", "file-service", buildinfo.Version); err != nil {
		return fmt.Errorf("FILE_SERVICE: %w", err)
	}
	controller := strings.TrimRight(s.cfg.ServiceControllerURL, "/")
	if err := check(controller+"/readyz", "ready", "", buildinfo.Version); err != nil {
		return fmt.Errorf("SERVICE_CONTROLLER: %w", err)
	}
	if err := check(strings.TrimRight(s.cfg.SystemMetricsAgentURL, "/")+"/healthz", "", "", buildinfo.Version); err != nil {
		return fmt.Errorf("METRICS_AGENT: %w", err)
	}
	if s.cfg.ComposeDeploymentEnabled {
		if err := check("http://nelvi-compose:4300/_nelvi/compose/readyz", "ready", "", ""); err != nil {
			return fmt.Errorf("COMPOSE: %w", err)
		}
		if err := check("http://nelvi-compose:4300/_nelvi/compose/healthz", "alive", "", buildinfo.Version); err != nil {
			return fmt.Errorf("COMPOSE: %w", err)
		}
	}
	// The managed host plan is already the authority for Native selection.
	plan, err := os.ReadFile("/nelvi/instance/runtime/host-plan.json")
	if err != nil {
		return err
	}
	if disabledManagedNativeProvider(plan) == "" {
		if selectedNativeV2Provider(plan) == "" {
			return errors.New("NATIVE_TARGET_PLAN_INVALID")
		}
		if _, err = get(controller+"/native-registeredz", 65536); err != nil {
			return fmt.Errorf("NATIVE_REGISTRATION: %w", err)
		}
	}
	ports := []string{"8080"}
	if s.cfg.WorkspaceAdminAddr != "" {
		ports = append(ports, "8081")
	}
	for _, port := range ports {
		for _, file := range []string{"nelvi-frontend-version.json", "ngsw.json"} {
			expected, err := os.ReadFile(filepath.Join(root, "frontend", file))
			if err != nil {
				return err
			}
			actual, err := get("http://nelvi-frontend:"+port+"/"+file, int64(len(expected)))
			if err != nil || !bytes.Equal(expected, actual) {
				return fmt.Errorf("FRONTEND_TARGET_NOT_READY: %s %s", port, file)
			}
		}
	}
	return nil
}
