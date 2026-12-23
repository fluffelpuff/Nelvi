package servicecontroller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"nelvi/internal/runtimeprovider"
	"net/http"
	"strings"
	"time"
)

type nativeFixtureController interface {
	NativeFixtureCreate(context.Context, runtimeprovider.Session) (runtimeprovider.ProviderResponse, error)
	NativeFixtureAction(context.Context, string, runtimeprovider.ActionRequest) (runtimeprovider.ProviderResponse, error)
}

func (a *httpAPI) nativeFixture(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/stream") {
		a.nativeFixtureStream(w, r)
		return
	}
	if !a.authorized(w, r) {
		return
	}
	controller, ok := a.controller.(nativeFixtureController)
	if !ok {
		writeError(w, 503, "NATIVE_FIXTURE_UNAVAILABLE", "native fixture unavailable")
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, 405, "METHOD_NOT_ALLOWED", "POST required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	var reply runtimeprovider.ProviderResponse
	var err error
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	d.DisallowUnknownFields()
	if r.URL.Path == "/v1/native-fixture" {
		var s runtimeprovider.Session
		if d.Decode(&s) != nil || d.Decode(new(any)) != io.EOF {
			writeError(w, 400, "INVALID_NATIVE_SESSION", "invalid session")
			return
		}
		reply, err = controller.NativeFixtureCreate(ctx, s)
	} else {
		path := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/native-fixture/"), "/")
		if len(path) != 2 || !nativeSessionID.MatchString(path[0]) || path[1] != "actions" {
			http.NotFound(w, r)
			return
		}
		var req runtimeprovider.ActionRequest
		if d.Decode(&req) != nil || d.Decode(new(any)) != io.EOF {
			writeError(w, 400, "INVALID_NATIVE_ACTION", "invalid action")
			return
		}
		reply, err = controller.NativeFixtureAction(ctx, path[0], req)
	}
	if err != nil {
		writeError(w, 503, "NATIVE_FIXTURE_OPERATION_FAILED", err.Error())
		return
	}
	writeJSON(w, 200, reply)
}
func (c *Client) NativeFixtureCreate(ctx context.Context, s runtimeprovider.Session) (runtimeprovider.ProviderResponse, error) {
	return c.nativeFixtureRequest(ctx, "/v1/native-fixture", s)
}
func (c *Client) NativeFixtureAction(ctx context.Context, id string, req runtimeprovider.ActionRequest) (runtimeprovider.ProviderResponse, error) {
	if !nativeSessionID.MatchString(id) {
		return runtimeprovider.ProviderResponse{}, errors.New("invalid native session ID")
	}
	return c.nativeFixtureRequest(ctx, "/v1/native-fixture/"+id+"/actions", req)
}

func (c *Client) nativeFixtureRequest(ctx context.Context, path string, payload any) (runtimeprovider.ProviderResponse, error) {
	var out runtimeprovider.ProviderResponse
	raw, err := json.Marshal(payload)
	if err != nil {
		return out, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	err = c.do(req, &out)
	return out, err
}
