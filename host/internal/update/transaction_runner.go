package update

import (
	"context"
	"errors"
	"fmt"
)

// StepDriver supplies independently verifiable proofs for one already planned
// transaction. An implementation must bind checks to the journal's exact
// instance, Docker daemon, release, container and volume identities. This
// interface does NOT authorize invoking a live Docker driver by itself.
type StepDriver interface {
	// Inspect must be safe to repeat after crashes, with no mutations.
	Inspect(context.Context, DurableJournal, Phase) ([]byte, bool, error)
	// Perform is only called on a fresh, securely persisted intent.
	// It MUST re-check Docker and Core identities immediately before effects.
	Perform(context.Context, DurableJournal, Phase) error
}

// AdvanceOne begins an intent, performs exactly one operation and verifies its
// result. If a process crashes, the next call MUST independently reconcile the
// original intent; it is NEVER automatically replayed.
func AdvanceOne(ctx context.Context, store JournalStore, id, daemon string, next Phase, driver StepDriver) (DurableJournal, error) {
	if err := ctx.Err(); err != nil {
		return DurableJournal{}, err
	}
	if driver == nil {
		return DurableJournal{}, errors.New("UPDATE_DRIVER_REQUIRED")
	}
	j, err := store.Read()
	if err != nil {
		return j, err
	}
	if j.OperationID != id || j.EngineID != daemon {
		return j, errors.New("UPDATE_TRANSACTION_IDENTITY_CHANGED")
	}
	if j.PendingStep != "" {
		if j.PendingStep != next {
			return j, errors.New("UPDATE_PENDING_DIFFERENT_STEP")
		}
		// No Perform call: a timed-out Docker or Core call may have committed.
		proof, confirmed, err := driver.Inspect(ctx, j, next)
		if err != nil {
			return j, fmt.Errorf("UPDATE_RECOVERY_INSPECTION_FAILED: %w", err)
		}
		if !confirmed || len(proof) == 0 {
			return j, errors.New("UPDATE_RECOVERY_REQUIRED: pending action not independently verified")
		}
		return store.RecordEvidence(id, daemon, next, proof)
	}
	if expected, _ := nextJournalPhase(j); expected != next {
		return j, errors.New("UNSAFE_PHASE_TRANSITION")
	}
	// If already complete, no need to create an intent or rerun the action.
	proof, done, err := driver.Inspect(ctx, j, next)
	if err != nil {
		return j, fmt.Errorf("UPDATE_PREFLIGHT_FAILED: %w", err)
	}
	if done {
		if len(proof) == 0 {
			return j, errors.New("MISSING_VERIFICATION_PROOF")
		}
		return store.RecordEvidence(id, daemon, next, proof)
	}
	if err := ctx.Err(); err != nil {
		return j, err
	}
	j, err = store.PrepareStep(id, daemon, next)
	if err != nil {
		return j, err
	}
	if err := ctx.Err(); err != nil {
		return j, fmt.Errorf("UPDATE_RECOVERY_REQUIRED: cancelled after intent: %w", err)
	}
	if err := driver.Perform(ctx, j, next); err != nil {
		// A failed/timeout subprocess is ambiguous; intentionally preserve the
		// persisted intent rather than issue an unsafe automatic retry.
		return j, fmt.Errorf("UPDATE_RECOVERY_REQUIRED: action outcome unknown: %w", err)
	}
	proof, confirmed, err := driver.Inspect(ctx, j, next)
	if err != nil || !confirmed || len(proof) == 0 {
		return j, errors.New("UPDATE_RECOVERY_REQUIRED: action lacks independent postcondition proof")
	}
	return store.RecordEvidence(id, daemon, next, proof)
}
