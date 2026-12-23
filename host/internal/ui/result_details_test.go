package ui

import (
	"nelvi.host/internal/commands"
	"nelvi.host/internal/update"
	"strings"
	"testing"
)

func TestBatchUpdateDetailsAreTextNotJSON(t *testing.T) {
	result := commands.Result{Code: "OK", Status: "completed", Data: []update.UpdateResult{{Instance: "legacy-nelvi-force-4", From: "26.11.0.2611212", To: "26.11.0.2611228", Phase: "committed", OperationID: "sample-operation"}}}
	got := presentTechnical(result, commands.Request{Name: "upgrades", Action: "batch"}, false)
	for _, wanted := range []string{"Ergebniscode: OK", "Instanz: legacy-nelvi-force-4", "Von: 26.11.0.2611212", "Nach: 26.11.0.2611228", "Vorgangs-ID: sample-operation"} {
		if !strings.Contains(got, wanted) {
			t.Fatalf("missing %q in %q", wanted, got)
		}
	}
	if strings.Contains(got, "\"schema\"") || strings.Contains(got, "\"operationId\"") || strings.Contains(got, "{") {
		t.Fatalf("JSON leaked to interactive details: %s", got)
	}
	summary := present(result.Data, commands.Request{Name: "upgrades", Action: "batch"}, false)
	if !strings.Contains(summary, "Update abgeschlossen") || strings.Contains(summary, "\"schema\"") {
		t.Fatalf("unreadable summary: %s", summary)
	}
}
