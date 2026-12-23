package server

import (
	"context"
	"nelvi/internal/store"
	"time"
)

func (s *Server) appendNetworkAuditAndBroadcast(entry store.NetworkAuditEntry, ctx store.NetworkAuditContext) error {
	auditCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.store.AppendNetworkAudit(auditCtx, entry, ctx); err != nil {
		s.observeDependency("persistence", err)
		return err
	}
	s.flushOutbox()
	return nil
}

func (s *Server) appendAddonAuditAndBroadcast(outcome string, durationMs int64, errorCode string, ctx store.AddonAuditContext) error {
	auditCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.store.AppendAddonAudit(auditCtx, outcome, durationMs, errorCode, ctx); err != nil {
		s.observeDependency("persistence", err)
		return err
	}
	s.flushOutbox()
	return nil
}
