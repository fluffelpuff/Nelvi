package workspace

import (
	"fmt"
	"strings"
	"time"
)

// Execution is live client-reported metadata, deliberately not a Recovery
// provider. The session lease is its authority; expiry is not a close proof.
type Execution struct {
	Generation   uint64         `json:"generation"`
	ConnectionID string         `json:"connectionId"`
	Sequence     uint64         `json:"sequence"`
	ObservedAt   time.Time      `json:"observedAt"`
	Apps         []ExecutionApp `json:"apps"`
}
type ExecutionApp struct {
	ID        string             `json:"id"`
	AppID     string             `json:"appId"`
	Version   string             `json:"version,omitempty"`
	Lifecycle string             `json:"lifecycle"`
	Contexts  []ExecutionContext `json:"contexts"`
}
type ExecutionContext struct {
	ID                  string   `json:"id"`
	RecoveryProviderIDs []string `json:"recoveryProviderIds,omitempty"`
	State               string   `json:"state"`
}
type ExecutionInput struct {
	SessionID, ClientInstanceID, ConnectionID string
	Generation, Sequence                      uint64
	Apps                                      []ExecutionApp
}

func ValidateExecution(in ExecutionInput) error {
	if in.Sequence == 0 || in.Sequence > MaxRevision || len(in.Apps) > 256 {
		return fmt.Errorf("%w: execution sequence or size", ErrInvalidMutation)
	}
	seen := map[string]bool{}
	contexts := 0
	allContexts := map[string]bool{}
	for _, app := range in.Apps {
		if !executionID(app.ID) || !executionID(app.AppID) || len(app.Version) > 128 || seen[app.ID] {
			return fmt.Errorf("%w: execution app identity", ErrInvalidMutation)
		}
		seen[app.ID] = true
		switch app.Lifecycle {
		case "created", "starting", "active", "background", "closing", "crashed":
		default:
			return fmt.Errorf("%w: execution lifecycle", ErrInvalidMutation)
		}
		contextIDs := map[string]bool{}
		for _, c := range app.Contexts {
			contexts++
			if contexts > 1024 || !executionID(c.ID) || contextIDs[c.ID] || allContexts[c.ID] {
				return fmt.Errorf("%w: execution context identity or count", ErrInvalidMutation)
			}
			contextIDs[c.ID] = true
			allContexts[c.ID] = true
			if len(c.RecoveryProviderIDs) > 32 {
				return fmt.Errorf("%w: too many recovery providers", ErrInvalidMutation)
			}
			providers := map[string]bool{}
			for _, id := range c.RecoveryProviderIDs {
				if len(id) > MaxProviderIDBytes || !strings.HasPrefix(id, "app-recovery:"+app.ID+":") || providers[id] {
					return fmt.Errorf("%w: recovery provider identity", ErrInvalidMutation)
				}
				providers[id] = true
			}

			switch c.State {
			case "clean", "dirty", "saving", "save-failed":
			default:
				return fmt.Errorf("%w: execution context state", ErrInvalidMutation)
			}
		}
	}
	return nil
}
func executionID(s string) bool {
	return s != "" && len(s) <= 256 && strings.TrimSpace(s) == s && !strings.ContainsAny(s, "\r\n\x00")
}

// AdvanceExecution is shared by the two workspace stores under their existing
// transaction/record lock. A stale connection cannot replace a newer snapshot.
func AdvanceExecution(session Session, in ExecutionInput, now time.Time) (*Execution, error) {
	if err := ValidateExecution(in); err != nil {
		return nil, err
	}
	if session.Status == StatusEnded {
		return nil, ErrEnded
	}
	if !leaseConnectionMatches(session.Lease, in.ClientInstanceID, in.ConnectionID, in.Generation) || !session.Lease.ValidAt(now) {
		return nil, ErrLeaseLost
	}
	if current := session.Execution; current != nil && current.Generation == in.Generation && current.ConnectionID == in.ConnectionID && in.Sequence <= current.Sequence {
		return nil, ErrRevisionConflict
	}
	return &Execution{Generation: in.Generation, ConnectionID: in.ConnectionID, Sequence: in.Sequence, ObservedAt: now, Apps: in.Apps}, nil
}
