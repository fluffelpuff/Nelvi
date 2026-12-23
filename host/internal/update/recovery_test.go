package update

import (
	"nelvi.host/internal/deployment"
	"testing"
)

func TestRecoveryDiagnosisNeverUnlocksOrErasesIncompleteEvidence(t *testing.T) {
	journal := map[string]any{"schema": "nelvi.host-upgrade-journal/v1", "instance": "legacy-nelvi-force-4", "engine": "dind", "phase": "completed", "operationId": testOperation, "from": "26.11.0.26112011", "to": "26.11.0.26112013"}
	core := &deployment.Status{CoreVersion: "26.11.0.26112013", OperationID: testOperation, Phase: "completed", TargetRelease: "26.11.0.26112013"}
	frontend := &Diagnosis{Release: "26.11.0.26112013", NginxServedVersion: "26.11.0.26112013", Ready: true}
	ret := ClassifyRecovery("legacy-nelvi-force-4", journal, "26.11.0.26112013", core, frontend)
	if ret.SafeToUnlock || ret.Action != "reconciliation-candidate-manual-review" || len(ret.Blockers) == 0 {
		t.Fatal("insufficient evidence considered safe", ret)
	}
	for _, tc := range []struct {
		name     string
		j        map[string]any
		release  string
		core     *deployment.Status
		frontend *Diagnosis
	}{
		{"no core", journal, "26.11.0.26112013", nil, frontend},
		{"wrong instance release", journal, "26.11.0.26112011", core, frontend},
		{"missing frontend", journal, "26.11.0.26112013", core, nil},
		{"journal incomplete", map[string]any{"phase": "recovery-required:core-restarted", "operationId": testOperation, "to": "26.11.0.26112013"}, "26.11.0.26112013", core, frontend},
		{"offline authority", map[string]any{"phase": "completed", "operationId": "maintenance-0", "to": "26.11.0.26112013"}, "26.11.0.26112013", core, frontend},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := ClassifyRecovery("legacy-nelvi-force-4", tc.j, tc.release, tc.core, tc.frontend)
			if r.SafeToUnlock || r.Action == "reconciliation-candidate-manual-review" {
				t.Fatal(r)
			}
		})
	}
	none := ClassifyRecovery("legacy-nelvi-force-4", nil, "26.11.0.26112013", nil, nil)
	if none.Locked || none.Action != "none" {
		t.Fatal(none)
	}
}
