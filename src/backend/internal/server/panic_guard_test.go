package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"nelvi/internal/observability"
	"nelvi/internal/protocol"
)

func panicTestServer(logs *bytes.Buffer) *Server {
	return &Server{metrics: observability.NewRegistry(), logger: observability.NewLogger(logs, "json", "test")}
}

func TestDispatchGuardedTurnsPanicIntoInternalError(t *testing.T) {
	var logs bytes.Buffer
	s := panicTestServer(&logs)
	// dispatch dereferences the store; a nil store panics the way a real
	// programming error in a method handler would.
	rc := &requestContext{server: s, client: &client{connectionID: "conn-test"}, request: protocol.Request{ID: "req-1", Method: "system.setup.status"}}
	rc.Context = t.Context()
	result := s.dispatchGuarded(rc)
	if result.response.OK || result.response.Error == nil || result.response.Error.Code != "INTERNAL_ERROR" {
		t.Fatalf("panic was not answered with INTERNAL_ERROR: %+v", result.response)
	}
	if !strings.Contains(logs.String(), "server.panic_recovered") || !strings.Contains(logs.String(), "system.setup.status") {
		t.Fatalf("panic was not logged with its method: %s", logs.String())
	}
}

func TestHTTPBoundaryRecoversHandlerPanic(t *testing.T) {
	var logs bytes.Buffer
	s := panicTestServer(&logs)
	handler := s.httpBoundary(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/static.js", nil))
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", recorder.Code)
	}
	if !strings.Contains(logs.String(), "server.panic_recovered") {
		t.Fatalf("panic was not logged: %s", logs.String())
	}
}

func TestHTTPBoundaryPassesAbortHandler(t *testing.T) {
	s := panicTestServer(&bytes.Buffer{})
	handler := s.httpBoundary(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	defer func() {
		if value := recover(); value != http.ErrAbortHandler {
			t.Fatalf("ErrAbortHandler was swallowed: %v", value)
		}
	}()
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/static.js", nil))
}
