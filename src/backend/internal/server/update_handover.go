package server

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"nelvi/internal/buildinfo"
)

type pendingCoreUpdate struct {
	ID            string              `json:"operationId"`
	TargetRelease string              `json:"targetRelease"`
	Finalization  *updateFinalization `json:"finalization,omitempty"`
	Completed     bool                `json:"completed,omitempty"`
	// Attempt is raised by the host when an operator resumes an update whose
	// finalization failed. It gives the replayed work new job identities.
	Attempt int `json:"attempt,omitempty"`
}

func runningReleaseArtifact() string {
	artifact := buildinfo.Version
	if buildinfo.BuildMode == "DEV" {
		artifact += "-dev"
	}
	return artifact
}
func (s *Server) readPendingUpdate() (pendingCoreUpdate, error) {
	var p pendingCoreUpdate
	if s.cfg.DataDir == "" {
		return p, os.ErrNotExist
	}
	raw, err := os.ReadFile(filepath.Join(s.cfg.DataDir, "update-pending.json"))
	if err != nil {
		return p, err
	}
	if err = json.Unmarshal(raw, &p); err != nil {
		return p, err
	}
	if p.ID == "" || p.TargetRelease == "" {
		return p, errors.New("INVALID_UPDATE_HANDOVER")
	}
	return p, nil
}
func (s *Server) writePendingUpdate(p pendingCoreUpdate) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(s.cfg.DataDir, ".update-pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err = f.Write(raw); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), filepath.Join(s.cfg.DataDir, "update-pending.json")); err != nil {
		return err
	}
	dir, err := os.Open(s.cfg.DataDir)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
func (s *Server) updateTick() {
	if s.cfg.SafeMode || s.cfg.RecoveryMode || s.shuttingDown.Load() {
		return
	}
	p, err := s.readPendingUpdate()
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		s.logger.Error("update.handover.read_failed", map[string]any{"error": err.Error()})
		return
	}
	if p.Completed || p.TargetRelease != runningReleaseArtifact() {
		return
	}
	if p.Finalization == nil {
		p.Finalization = &updateFinalization{Release: buildinfo.Version}
		if err = s.writePendingUpdate(p); err != nil {
			s.logger.Error("update.handover.persist_failed", map[string]any{"error": err.Error()})
			return
		}
	}
	s.tickFinalizing(p)
}
