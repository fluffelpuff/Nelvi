package servicecontroller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"nelvi/internal/networkgateway"
	"nelvi/internal/runtimeprovider"
)

const nativeAPKDiagnosticsPath = "/v1/native-installations/diagnostics"

type nativeAPKDiagnosticRequest struct {
	JobID      string `json:"jobId"`
	ProviderID string `json:"providerId"`
}

func (p nativeAPKDiagnosticRequest) valid() bool {
	return runtimeprovider.ValidNativeAPKJobID(p.JobID) && p.ProviderID != "" && len(p.ProviderID) <= 512
}

// Core authorizes the caller against the existing job store first. The
// Controller accepts only the private service credential and exact provider.
// This read does not require the job to remain claimed after completion.
func (a *httpAPI) nativeAPKDiagnostics(w http.ResponseWriter, r *http.Request) {
	if !a.authorized(w, r) {
		return
	}
	var p nativeAPKDiagnosticRequest
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	d.DisallowUnknownFields()
	if d.Decode(&p) != nil || d.Decode(new(any)) != io.EOF || !p.valid() {
		writeError(w, 400, "P10_GATEWAY_DIAGNOSTIC_INVALID", "Invalid native install job identity")
		return
	}
	reader, ok := a.controller.(interface {
		readNativeAPKDiagnostics(context.Context, nativeAPKDiagnosticRequest) networkgateway.NativeGatewayDiagnostic
	})
	if !ok {
		writeError(w, 503, "P10_GATEWAY_DIAGNOSTIC_UNAVAILABLE", "Gateway diagnostics unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	out := reader.readNativeAPKDiagnostics(ctx, p)
	if out.ValidateFor("install", p.JobID) != nil {
		writeError(w, 503, "P10_GATEWAY_DIAGNOSTIC_UNAVAILABLE", "Gateway diagnostics unavailable")
		return
	}
	writeJSON(w, 200, out)
}
func (c *DockerController) readNativeAPKDiagnostics(ctx context.Context, p nativeAPKDiagnosticRequest) networkgateway.NativeGatewayDiagnostic {
	out := networkgateway.NativeGatewayDiagnostic{GatewayStatus: "unavailable"}
	if !p.valid() || p.ProviderID != c.cfg.NativeProviderID || c.nativeV2Ready(ctx) != nil {
		return out
	}
	out.GatewayStatus, out.Gateway = c.cfg.NativeV2.readGatewayEvidence(ctx, "install", p.JobID)
	return out
}
func (c *Client) NativeAPKDiagnostics(ctx context.Context, jobID, providerID string) (networkgateway.NativeGatewayDiagnostic, error) {
	var out networkgateway.NativeGatewayDiagnostic
	p := nativeAPKDiagnosticRequest{JobID: jobID, ProviderID: providerID}
	if !p.valid() {
		return out, errors.New("P10_GATEWAY_DIAGNOSTIC_INVALID")
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return out, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+nativeAPKDiagnosticsPath, bytes.NewReader(raw))
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	private := *c.http
	private.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	scoped := *c
	scoped.http = &private
	if err = scoped.do(req, &out); err != nil {
		return networkgateway.NativeGatewayDiagnostic{}, err
	}
	if err = out.ValidateFor("install", jobID); err != nil {
		return networkgateway.NativeGatewayDiagnostic{}, err
	}
	return out, nil
}
