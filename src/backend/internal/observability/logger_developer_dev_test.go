//go:build nelvi_dev

package observability

import (
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func TestDeveloperLogsScopeAndBoundedDelivery(t *testing.T) {
	l := NewLogger(io.Discard, "json", "node")
	records, dropped, stop := l.SubscribeDeveloperLogs("org-a")
	defer stop()
	l.Log("info", "ws.request", map[string]any{"organizationId": "org-b"})
	l.Log("info", "ws.request", map[string]any{"organizationId": "org-a", "token": "private-token", "message": "private-content"})
	l.Log("warn", "health.dependency_degraded", nil)
	for _, want := range []string{"ws.request", "health.dependency_degraded"} {
		select {
		case r := <-records:
			if r.Event != want {
				t.Fatalf("unexpected event: %s", r.Event)
			}
			raw, _ := json.Marshal(r)
			if strings.Contains(string(raw), "private-") {
				t.Fatal("private fields leaked")
			}
		default:
			t.Fatalf("missing %s", want)
		}
	}
	for i := 0; i < 130; i++ {
		l.Log("info", "ws.request", map[string]any{"organizationId": "org-a"})
	}
	if len(records) != 128 || dropped() != 2 || dropped() != 0 {
		t.Fatal("bounded subscriber contract violated")
	}
	stop()
	for range records {
	}
	l.Log("info", "ws.request", map[string]any{"organizationId": "org-a"})
}
