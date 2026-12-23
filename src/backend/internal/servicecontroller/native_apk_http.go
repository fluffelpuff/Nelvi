package servicecontroller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"nelvi/internal/nar"
	"nelvi/internal/runtimeprovider"
)

const nativeAPKPreparePath = "/v1/native-installations/prepare"

func (a *httpAPI) prepareNativeAPK(w http.ResponseWriter, r *http.Request) {
	if !a.authorized(w, r) {
		return
	}
	var proof runtimeprovider.NativeAPKInstallProof
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	d.DisallowUnknownFields()
	if d.Decode(&proof) != nil || d.Decode(new(any)) != io.EOF || !proof.Valid() || proof.Phase != "" || proof.Migration != nil {
		writeError(w, 400, "NATIVE_APK_PROOF_INVALID", "invalid native installation proof")
		return
	}
	installer, ok := a.controller.(interface {
		PrepareNativeAPK(context.Context, runtimeprovider.NativeAPKInstallProof) (nar.NativeAPKPublication, error)
	})
	if !ok {
		writeError(w, 503, "NATIVE_APK_PROVIDER_UNAVAILABLE", "native APK installation provider unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	receipt, err := installer.PrepareNativeAPK(ctx, proof)
	if err != nil || !validAPKReceipt(proof, receipt) {
		if err == nil {
			err = errors.New("P4_INSTALL_RECEIPT_INVALID")
		}
		failure := runtimeprovider.NewNativeAPKFailure(runtimeprovider.APKAuthority, err)
		writeError(w, 503, failure.Code(), failure.Error())
		return
	}
	writeJSON(w, 200, receipt)
}

func validAPKReceipt(p runtimeprovider.NativeAPKInstallProof, r nar.NativeAPKPublication) bool {
	return r.AppID == p.AppID && r.ArtifactSHA256 == p.ArtifactSHA256 && r.ProviderID == p.ProviderID && containerIDPattern.MatchString(r.RevisionSHA256) && containerIDPattern.MatchString(r.RootSHA256)
}

func (c *Client) PrepareNativeAPK(ctx context.Context, p runtimeprovider.NativeAPKInstallProof) (nar.NativeAPKPublication, error) {
	var out nar.NativeAPKPublication
	if !p.Valid() || p.Phase != "" || p.Migration != nil {
		return out, errors.New("invalid native APK install proof")
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return out, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+nativeAPKPreparePath, bytes.NewReader(raw))
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	// The private controller credential must never follow a redirect.
	private := *c.http
	private.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	scoped := *c
	scoped.http = &private
	if err = scoped.do(req, &out); err != nil {
		var api *APIError
		if errors.As(err, &api) {
			if _, ok := runtimeprovider.ParseNativeAPKFailure(api.Code, api.Message); ok {
				return nar.NativeAPKPublication{}, api
			}
			if api.Code == "NATIVE_APK_PROVIDER_UNAVAILABLE" {
				return nar.NativeAPKPublication{}, &APIError{Status: 503, Code: api.Code, Message: "native APK installation provider unavailable"}
			}
		}
		failure := runtimeprovider.NewNativeAPKFailure(runtimeprovider.APKAuthority, errors.New("P4_INSTALL_TRANSPORT_FAILED"))
		return nar.NativeAPKPublication{}, &APIError{Status: 503, Code: failure.Code(), Message: failure.Error()}
	}
	if !validAPKReceipt(p, out) {
		return nar.NativeAPKPublication{}, errors.New("native APK publication identity mismatch")
	}
	return out, nil
}
