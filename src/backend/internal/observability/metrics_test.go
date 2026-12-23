package observability

import (
	"bytes"
	"strings"
	"testing"
)

func TestMetricsPrometheus(t *testing.T) {
	r := NewRegistry()
	r.AddCounter("nelvi_requests_total", "requests", map[string]string{"method": "system.ping"}, 2)
	r.SetGauge("nelvi_connections", "connections", nil, 3)
	text := string(r.Prometheus())
	if !strings.Contains(text, `nelvi_requests_total{method="system.ping"} 2`) || !strings.Contains(text, "nelvi_connections 3") {
		t.Fatalf("unexpected output: %s", text)
	}
}

func TestLoggerRedactsSecrets(t *testing.T) {
	var b bytes.Buffer
	l := NewLogger(&b, "json", "node-1")
	l.Info("test", map[string]any{"password": "hunter2", "url": "https://user:pass@example.test/?token=abc&ok=1", "error": "connect failed dsn=https://dbuser:dbpass@example.test/?password=oops"})
	text := b.String()
	if strings.Contains(text, "hunter2") || strings.Contains(text, "abc") || strings.Contains(text, "user:pass") || strings.Contains(text, "dbpass") || strings.Contains(text, "oops") {
		t.Fatalf("secret leaked: %s", text)
	}
	if !strings.Contains(text, "[REDACTED]") {
		t.Fatalf("missing redaction: %s", text)
	}
}
