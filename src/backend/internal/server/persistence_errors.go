package server

import (
	"errors"
	"nelvi/internal/protocol"
	"nelvi/internal/statebackend"
	"net/http"
)

// persistenceFailure is the shared transport classification. Ordering matters:
// an uncertain commit or lost authority must not become a generic retryable read error.
func persistenceFailure(err error) (protocol.Error, bool) {
	switch {
	case errors.Is(err, statebackend.ErrCommitUnknown):
		return protocol.Error{Code: "COMMIT_OUTCOME_UNKNOWN", Message: "Commit outcome not confirmed. Verify current state before repeating the operation.", Category: "conflict", Retryable: false, Details: map[string]any{"commitOutcome": "unknown"}}, true
	case errors.Is(err, statebackend.ErrCommitRejected):
		return protocol.Error{Code: "COMMIT_REJECTED", Message: "Persistence rejected the transaction; its changes were not committed.", Category: "conflict", Retryable: false}, true
	case errors.Is(err, statebackend.ErrLockLost):
		return protocol.Error{Code: "LOCK_LOST", Message: "Coordination authority lost. Verify current state before repeating the operation.", Category: "unavailable", Retryable: false}, true
	case errors.Is(err, statebackend.ErrLockUnavailable):
		return protocol.Error{Code: "LOCK_UNAVAILABLE", Message: "Coordination lock unavailable; retry the operation.", Category: "unavailable", Retryable: true}, true
	case errors.Is(err, statebackend.ErrUnavailable):
		return protocol.Error{Code: "SERVICE_UNAVAILABLE", Message: "Nelvi-Datenbestand vorübergehend nicht verfügbar.", Category: "unavailable", Retryable: true}, true
	default:
		return protocol.Error{}, false
	}
}
func persistenceResponse(id string, err error) (protocol.Response, bool) {
	failure, ok := persistenceFailure(err)
	if !ok {
		return protocol.Response{}, false
	}
	return protocol.FailWith(id, failure), true
}

// failureResponse keeps the caller's existing domain-specific error for
// validation/conflict cases, but persistence failures take precedence.
func failureResponse(id string, fallback protocol.Error, err error) protocol.Response {
	if response, ok := persistenceResponse(id, err); ok {
		return response
	}
	return protocol.FailWith(id, fallback)
}

// writePersistenceFailure preserves the HTTP status convention of existing
// endpoints and supplies the same stable code without exposing backend details.
func writePersistenceFailure(w http.ResponseWriter, err error) bool {
	failure, ok := persistenceFailure(err)
	if !ok {
		return false
	}
	return writePersistenceProtocolFailure(w, &failure)
}

// stateFailure is used when a caller knows the state operation failed, even
// when an injected repository did not provide a typed error.
func stateFailure(id string, err error) protocol.Response {
	response, _ := persistenceResponse(id, statebackend.Unavailable(err))
	return response
}
func lockFailure(id string, err error) protocol.Response {
	response, _ := persistenceResponse(id, statebackend.LockUnavailable(err))
	return response
}
func guardFailure(id string, err error) protocol.Response {
	response, _ := persistenceResponse(id, statebackend.LockLost(err))
	return response
}

func writePersistenceProtocolFailure(w http.ResponseWriter, failure *protocol.Error) bool {
	if failure == nil {
		return false
	}
	switch failure.Code {
	case "COMMIT_OUTCOME_UNKNOWN", "COMMIT_REJECTED", "LOCK_LOST":
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, failure.Code+": "+failure.Message, http.StatusConflict)
		return true
	case "SERVICE_UNAVAILABLE", "LOCK_UNAVAILABLE":
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, failure.Code+": "+failure.Message, http.StatusServiceUnavailable)
		return true
	}
	return false
}
