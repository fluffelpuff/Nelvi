package runtimeprovider

import (
	"encoding/hex"
	"errors"
	"strings"
)

// HasWorkspaceAdmission distinguishes new server-verified admissions from
// existing RFB workstand records, which must not be assigned invented owners.
func (n NativeAppBinding) HasWorkspaceAdmission() bool {
	return n.WorkspaceSessionID != "" && n.WorkspaceGeneration != 0
}

func (n NativeAppBinding) validateWorkspaceAdmission() error {
	if n.WorkspaceSessionID == "" && n.WorkspaceGeneration == 0 {
		return nil
	}
	id := n.WorkspaceSessionID
	if !n.HasWorkspaceAdmission() || n.WorkspaceGeneration > 1<<63-1 || !strings.HasPrefix(id, "workspace-") || len(id) != 42 || id != strings.ToLower(id) {
		return errors.New("invalid native workspace admission")
	}
	if _, err := hex.DecodeString(strings.TrimPrefix(id, "workspace-")); err != nil {
		return errors.New("invalid native workspace admission")
	}
	return nil
}
