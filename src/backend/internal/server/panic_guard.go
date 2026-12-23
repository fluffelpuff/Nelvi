package server

import (
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"

	"nelvi/internal/protocol"
)

// Panic handling at the Core's trust boundaries.
//
// net/http recovers a panic only inside the handler goroutine. A WebSocket
// request runs in its own goroutine (handleRequest), and so do streams; a
// panic there would end the whole Core process and every user's session.
// The guards below turn such a panic into one failed request or one ended
// stream, log it with its stack and count it. Locks and transactions are
// released by the deferred calls that run while the panic unwinds.

const panicMetric = "nelvi_panics_recovered_total"

// reportPanic logs a recovered panic value with its stack trace.
func (s *Server) reportPanic(scope string, value any, fields map[string]any) {
	entry := map[string]any{"scope": scope, "panic": fmt.Sprint(value), "stack": string(debug.Stack())}
	for key, item := range fields {
		entry[key] = item
	}
	s.metrics.AddCounter(panicMetric, "Recovered panics by scope", map[string]string{"scope": scope}, 1)
	s.logger.Error("server.panic_recovered", entry)
}

// dispatchGuarded runs dispatch and answers a panic with INTERNAL_ERROR, so
// the client's pending request ends instead of waiting for its timeout.
func (s *Server) dispatchGuarded(rc *requestContext) (result dispatchResult) {
	defer func() {
		if value := recover(); value != nil {
			s.reportPanic("ws.request", value, map[string]any{"method": rc.request.Method, "traceId": rc.traceID, "connectionId": rc.client.connectionID})
			result = immediate(protocol.FailWith(rc.request.ID, protocol.Error{Code: "INTERNAL_ERROR", Message: "Interner Fehler; die Anfrage wurde abgebrochen.", Category: "internal", Retryable: false}))
		}
	}()
	return s.dispatch(rc)
}

// guardGoroutine is deferred first in background goroutines that serve one
// connection (streams, terminal output). It ends only that goroutine.
func (s *Server) guardGoroutine(scope string, c *client) {
	if value := recover(); value != nil {
		fields := map[string]any{}
		if c != nil {
			fields["connectionId"] = c.connectionID
		}
		s.reportPanic(scope, value, fields)
	}
}

// recoverHTTP answers a handler panic with 500 when no response was started.
// http.ErrAbortHandler is net/http's own way to abort a response and is
// passed on unchanged.
func (s *Server) recoverHTTP(w *responseRecorder, r *http.Request, requestID string) {
	value := recover()
	if value == nil {
		return
	}
	if err, ok := value.(error); ok && errors.Is(err, http.ErrAbortHandler) {
		panic(value)
	}
	s.reportPanic("http", value, map[string]any{"requestId": requestID, "method": r.Method, "route": httpRouteClass(r.URL.Path)})
	if w.status == 0 {
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}
