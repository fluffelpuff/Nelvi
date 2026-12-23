package networkgateway

import (
	"errors"
	"regexp"
	"time"
)

var gatewaySessionID = regexp.MustCompile(`^session-[a-f0-9]{24}$`)
var gatewayJobID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// NativeGatewayEvidence is the bounded, destination-free evidence for the
// latest claim of a canonical scope. A checkpoint is not a readiness proof.
// A non-final record may remain after a crash; it never implies a live lease.
type NativeGatewayEvidence struct {
	Kind           string    `json:"kind"`
	ID             string    `json:"id"`
	StartedAt      time.Time `json:"startedAt"`
	ObservedAt     time.Time `json:"observedAt"`
	Granted        bool      `json:"granted"`
	Final          bool      `json:"final"`
	Reason         string    `json:"reason"`
	Allowed        uint64    `json:"allowed"`
	TargetDenied   uint64    `json:"targetDenied"`
	PolicyFailed   uint64    `json:"policyFailed"`
	PeerRejected   uint64    `json:"peerRejected"`
	BudgetRejected uint64    `json:"budgetRejected"` // Historical evidence; new scopes never reject by connection budget.
	StreamFailed   uint64    `json:"streamFailed"`
}

// Diagnostic retrieval is separate from network authorization. Explicit
// availability prevents an absent or expired record from looking successful.
type NativeGatewayDiagnostic struct {
	GatewayStatus string                 `json:"gatewayStatus"`
	Gateway       *NativeGatewayEvidence `json:"gateway,omitempty"`
}

func (d NativeGatewayDiagnostic) ValidateFor(kind, id string) error {
	if !validGatewayEvidenceID(kind, id) {
		return errors.New("P10_GATEWAY_EVIDENCE_INVALID")
	}
	switch d.GatewayStatus {
	case "available":
		if d.Gateway != nil && d.Gateway.ValidateFor(kind, id) == nil {
			return nil
		}
	case "unavailable", "not-recorded":
		if d.Gateway == nil {
			return nil
		}
	case "not-applicable":
		if kind == "session" && d.Gateway == nil {
			return nil
		}
	}
	return errors.New("P10_GATEWAY_EVIDENCE_INVALID")
}

func validGatewayEvidenceID(kind, id string) bool {
	return kind == "session" && gatewaySessionID.MatchString(id) || kind == "install" && gatewayJobID.MatchString(id)
}

// ValidateFor is also used at the authorized Core response boundary. It
// prevents arbitrary diagnostic strings or a different scope being exposed.
func (e NativeGatewayEvidence) ValidateFor(kind, id string) error {
	bad := errors.New("P10_GATEWAY_EVIDENCE_INVALID")
	if !validGatewayEvidenceID(kind, id) || e.Kind != kind || e.ID != id || e.StartedAt.IsZero() || e.ObservedAt.IsZero() || e.ObservedAt.Before(e.StartedAt) {
		return bad
	}
	if !e.Final {
		if e.Reason != "P6_GATEWAY_SCOPE_CHECKPOINT" {
			return bad
		}
	} else {
		switch e.Reason {
		case "P6_GATEWAY_SCOPE_ENDED", "P6_GATEWAY_AUTHORITY_LOST", "P6_GATEWAY_POLICY_UNAVAILABLE", "P6_GATEWAY_SOCKET_UNAVAILABLE", "P6_GATEWAY_ACK_FAILED", "P6_GATEWAY_CONTROL_LOST", "P6_GATEWAY_GUARD_OR_SOCKET_LOST", "P6_GATEWAY_LISTENER_LOST", "P10_GATEWAY_EVIDENCE_UNAVAILABLE":
		default:
			return bad
		}
	}
	if !e.Granted && (e.Allowed != 0 || e.TargetDenied != 0 || e.PolicyFailed != 0 || e.PeerRejected != 0 || e.BudgetRejected != 0 || e.StreamFailed != 0) {
		return bad
	}
	return nil
}
