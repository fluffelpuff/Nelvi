package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

func (s *Server) mutationMeta(request protocol.Request, user store.PublicUser) (store.MutationMeta, *protocol.Response) {
	key := strings.TrimSpace(request.IdempotencyKey)
	if key == "" {
		return store.MutationMeta{}, nil
	}
	if !protocol.ValidateIdempotencyKey(key) {
		response := protocol.FailWith(request.ID, protocol.Error{Code: "INVALID_IDEMPOTENCY_KEY", Message: "Ungültiger Idempotency-Key.", Category: "validation", Retryable: false})
		return store.MutationMeta{}, &response
	}
	fingerprint, err := requestFingerprint(request)
	if err != nil {
		response := invalidParams(request.ID, err)
		return store.MutationMeta{}, &response
	}
	return store.MutationMeta{
		OrganizationID: user.OrganizationID, Scope: user.ID + ":" + user.OrganizationID, Key: key, Operation: request.Method, Fingerprint: fingerprint, IdempotencyTTL: s.cfg.IdempotencyTTL,
	}, nil
}

func requestFingerprint(request protocol.Request) (string, error) {
	var value any = map[string]any{}
	if len(request.Params) > 0 {
		if err := json.Unmarshal(request.Params, &value); err != nil {
			return "", err
		}
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(append([]byte(request.Method+"\n"), canonical...))
	return hex.EncodeToString(digest[:]), nil
}

func idempotencyConflictResponse(id string) protocol.Response {
	return protocol.FailWith(id, protocol.Error{
		Code: "IDEMPOTENCY_CONFLICT", Message: "Dieser Idempotency-Key wurde bereits mit anderen Parametern verwendet.", Category: "conflict", Retryable: false,
	})
}

func (s *Server) flushOutbox() {
	// File-service nodes persist events in the shared Store; only the Core
	// owns the distributed outbox dispatch lock.
	if s.locks == nil {
		return
	}
	guard, lockErr := s.locks.Acquire(context.Background(), "outbox-dispatch")
	if lockErr != nil {
		s.observeDependency("locks", lockErr)
		return
	}
	unlock := guard.Release
	defer unlock()
	for guard.Context().Err() == nil {
		items, err := s.store.PendingOutboxForDispatch(guard.Context(), 100, false)
		if err != nil {
			s.logger.Error("outbox.read_failed", map[string]any{"error": err.Error()})
			return
		}
		if len(items) == 0 {
			return
		}
		acked := make([]string, 0, len(items))
		for _, item := range items {
			if guard.Context().Err() != nil {
				return
			}
			var data any
			if err := json.Unmarshal(item.Data, &data); err != nil {
				s.logger.Error("outbox.invalid_payload", map[string]any{"outboxId": item.ID, "error": err.Error()})
				acked = append(acked, item.ID)
				continue
			}
			if item.Topic == "nelvi.file.created" || item.Topic == "nelvi.file.updated" || item.Topic == "nelvi.file.deleted" {
				payload, valid := data.(map[string]any)
				if valid {
					for _, key := range []string{"item", "before"} {
						if value, present := payload[key]; present {
							record, ok := fileEventRecord(value)
							if !ok {
								valid = false
								break
							}
							payload[key] = publicFile(record)
						}
					}
				}
				if !valid {
					s.logger.Error("outbox.invalid_file_payload", map[string]any{"outboxId": item.ID})
					acked = append(acked, item.ID)
					continue
				}
			}
			if _, err := s.publishEventContext(guard.Context(), item.ID, item.Topic, item.OrganizationID, data); err != nil {
				s.logger.Error("outbox.publish_failed", map[string]any{"outboxId": item.ID, "error": err.Error()})
				return
			}
			acked = append(acked, item.ID)
		}
		if guard.Context().Err() != nil {
			return
		}
		if err := s.store.AcknowledgeOutbox(guard.Context(), acked); err != nil {
			s.logger.Error("outbox.ack_failed", map[string]any{"error": err.Error()})
			return
		}
	}
}

func reliabilityStoreError(id, code string, err error) protocol.Response {
	if errors.Is(err, store.ErrIdempotencyConflict) {
		return idempotencyConflictResponse(id)
	}
	return applicationError(id, code, err)
}

func idempotencyMethodSupported(method string) bool {
	switch method {
	case "entities.create", "entities.update", "entities.delete", "commands.execute", "nar.workers.start":
		return true
	default:
		return false
	}
}
