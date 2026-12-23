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

const nativeAPKMigrationPath = "/v1/native-runtime/migrate"

func validNativeMigrationInput(p runtimeprovider.NativeAPKInstallProof) bool {
	return p.Valid() && p.Migration != nil && nar.ValidIdentifier(p.AppID)
}
func validNativeMigrationResult(old, r nar.NativeAPKPublication) bool {
	return old.AppID == r.AppID && old.ArtifactSHA256 == r.ArtifactSHA256 && old.ProviderID == r.ProviderID && containerIDPattern.MatchString(r.RevisionSHA256) && containerIDPattern.MatchString(r.RootSHA256) && (old.RevisionSHA256 != r.RevisionSHA256 || old.RootSHA256 == r.RootSHA256)
}
func (a *httpAPI) nativeAPKMigrate(w http.ResponseWriter, r *http.Request) {
	if !a.authorized(w, r) {
		return
	}
	var in runtimeprovider.NativeAPKInstallProof
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF || !validNativeMigrationInput(in) {
		writeError(w, 400, "NATIVE_MIGRATION_INVALID", "invalid native migration request")
		return
	}
	migrator, ok := a.controller.(interface {
		MigrateNativeAPK(context.Context, runtimeprovider.NativeAPKInstallProof) (nar.NativeAPKPublication, error)
	})
	if !ok {
		writeError(w, 503, "NATIVE_MIGRATION_UNAVAILABLE", "native migration unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 14*time.Minute+30*time.Second)
	defer cancel()
	receipt, err := migrator.MigrateNativeAPK(ctx, in)
	if err != nil || !validNativeMigrationResult(*in.Migration, receipt) {
		writeError(w, 503, "NATIVE_MIGRATION_FAILED", "native migration not verified")
		return
	}
	writeJSON(w, 200, receipt)
}
func (c *Client) MigrateNativeAPK(ctx context.Context, proof runtimeprovider.NativeAPKInstallProof) (out nar.NativeAPKPublication, err error) {
	if !validNativeMigrationInput(proof) {
		return out, errors.New("NATIVE_MIGRATION_INVALID")
	}
	raw, err := json.Marshal(proof)
	if err != nil {
		return out, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+nativeAPKMigrationPath, bytes.NewReader(raw))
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
		return nar.NativeAPKPublication{}, err
	}
	if !validNativeMigrationResult(*proof.Migration, out) {
		return nar.NativeAPKPublication{}, errors.New("NATIVE_MIGRATION_RESULT_INVALID")
	}
	return out, nil
}
