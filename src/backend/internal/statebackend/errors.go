package statebackend

import (
	"errors"
	"fmt"
)

// ErrLockUnavailable denotes an acquisition failure before a mutation starts.
var ErrLockUnavailable = fmt.Errorf("%w: coordination lock unavailable", ErrUnavailable)

// ErrLockLost denotes a previously acquired authority that is no longer valid.
var ErrLockLost = fmt.Errorf("%w: coordination authority lost", ErrUnavailable)

// ErrCommitUnknown means that a write may already have committed. It is not a
// retryable availability error; callers must reconcile before repeating it.
var ErrCommitUnknown = errors.New("persistent commit outcome unknown")
var ErrCommitRejected = errors.New("persistent commit rejected")

// Unavailable preserves the more specific coordination and commit categories,
// and retains the original error for internal diagnostics and errors.Is.
func Unavailable(err error) error {
	if err == nil || errors.Is(err, ErrUnavailable) || errors.Is(err, ErrCommitUnknown) || errors.Is(err, ErrCommitRejected) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, err)
}

func LockUnavailable(err error) error {
	if err == nil || errors.Is(err, ErrLockUnavailable) || errors.Is(err, ErrLockLost) || errors.Is(err, ErrCommitUnknown) || errors.Is(err, ErrCommitRejected) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrLockUnavailable, err)
}

func LockLost(err error) error {
	if err == nil || errors.Is(err, ErrLockLost) || errors.Is(err, ErrCommitUnknown) || errors.Is(err, ErrCommitRejected) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrLockLost, err)
}
