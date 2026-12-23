//go:build linux

package servicecontroller

import (
	"encoding/json"
	"errors"
	"io"
	"nelvi/internal/runtimeprovider"
	"net/http"
	"strings"
)

type nativeAPKRuntimeFailure struct{ codes []string }

func (e nativeAPKRuntimeFailure) Error() string                { return strings.Join(e.codes, ",") }
func (e nativeAPKRuntimeFailure) APKDiagnosticCodes() []string { return e.codes }
func readNativeAPKRuntimeFailure(r *http.Response) error {
	codes, err := readNativeRuntimeFailureCodes(r, runtimeprovider.ValidNativeAPKCodes, "P4_INSTALL")
	if err != nil {
		return err
	}
	return nativeAPKRuntimeFailure{codes}
}

func readNativeSessionStartFailure(r *http.Response) error {
	codes, err := readNativeRuntimeFailureCodes(r, runtimeprovider.ValidNativeSessionStartCodes, "P8_CONTROL")
	if err != nil {
		return err
	}
	return errors.New(strings.Join(codes, ","))
}

func readNativeRuntimeFailureCodes(r *http.Response, allowed func([]string) bool, prefix string) ([]string, error) {
	if r.StatusCode != 503 || r.Header.Get("Content-Type") != "application/json" {
		if prefix == "P8_CONTROL" {
			return nil, errors.New("P8_CONTROL_RESPONSE_UNVERIFIED")
		}
		return nil, errors.New(prefix + "_UNVERIFIED")
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4097))
	if err != nil || len(raw) > 4096 {
		return nil, errors.New(prefix + "_RESPONSE_BOUND")
	}
	var v struct {
		Codes []string `json:"codes"`
	}
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if d.Decode(&v) != nil || d.Decode(new(any)) != io.EOF || !allowed(v.Codes) {
		return nil, errors.New(prefix + "_RESPONSE_INVALID")
	}
	return v.Codes, nil
}
