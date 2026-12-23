package workspace

import (
	"encoding/json"
	"fmt"
	"strings"
)

const (
	MaxProviderIDBytes      = 180
	MaxProviderKindBytes    = 120
	MaxMutationIDBytes      = 180
	MaxProviderPayloadBytes = 2 << 20 // per provider; concrete stores may configure a lower limit
	MaxProvidersPerMutation = 128
)

func ValidateApplyInput(input ApplyInput) error {
	if strings.TrimSpace(input.SessionID) == "" || strings.TrimSpace(input.ClientInstanceID) == "" || strings.TrimSpace(input.ConnectionID) == "" {
		return fmt.Errorf("%w: sessionId, clientInstanceId and connectionId are required", ErrInvalidMutation)
	}
	if input.LeaseGeneration == 0 {
		return fmt.Errorf("%w: leaseGeneration must be greater than zero", ErrInvalidMutation)
	}
	if strings.TrimSpace(input.MutationID) == "" || len(input.MutationID) > MaxMutationIDBytes {
		return fmt.Errorf("%w: mutationId is invalid", ErrInvalidMutation)
	}
	if len(input.Providers) == 0 || len(input.Providers) > MaxProvidersPerMutation {
		return fmt.Errorf("%w: providers count is invalid", ErrInvalidMutation)
	}
	seen := make(map[string]struct{}, len(input.Providers))
	for _, provider := range input.Providers {
		id := strings.TrimSpace(provider.ProviderID)
		kind := strings.TrimSpace(provider.ProviderKind)
		if id == "" || len(id) > MaxProviderIDBytes || kind == "" || len(kind) > MaxProviderKindBytes || provider.SchemaVersion == 0 {
			return fmt.Errorf("%w: provider identity is invalid", ErrInvalidMutation)
		}
		if _, exists := seen[id]; exists {
			return fmt.Errorf("%w: duplicate provider %q", ErrInvalidMutation, id)
		}
		seen[id] = struct{}{}
		if len(provider.Payload) > MaxProviderPayloadBytes || !json.Valid(provider.Payload) {
			return fmt.Errorf("%w: provider %q payload is invalid", ErrInvalidMutation, id)
		}
	}
	return nil
}
