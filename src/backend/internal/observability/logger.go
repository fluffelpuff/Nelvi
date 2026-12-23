package observability

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type Logger struct {
	developerLogState
	mu     sync.Mutex
	out    io.Writer
	format string
	nodeID string
}

var (
	credentialPattern = regexp.MustCompile(`(?i)(password|passwd|token|secret|authorization|cookie|access[_-]?key|private[_-]?key)=([^\s&]+)`)
	userinfoPattern   = regexp.MustCompile(`://[^/@\s:]+:[^/@\s]+@`)
)

func NewLogger(out io.Writer, format, nodeID string) *Logger {
	format = strings.ToLower(strings.TrimSpace(format))
	if format != "json" {
		format = "text"
	}
	return &Logger{out: out, format: format, nodeID: strings.TrimSpace(nodeID)}
}

func sensitiveKey(key string) bool {
	k := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(key, "-", "_"), ".", "_"))
	for _, part := range []string{"password", "passwd", "authorization", "cookie", "token", "secret", "private_key", "access_key", "idempotency_key"} {
		if strings.Contains(k, part) {
			return true
		}
	}
	return false
}

func redactURL(value string) string {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme == "" {
		return value
	}
	if parsed.User != nil {
		parsed.User = url.User("[REDACTED]")
	}
	query := parsed.Query()
	changed := false
	for key := range query {
		if sensitiveKey(key) {
			query.Set(key, "[REDACTED]")
			changed = true
		}
	}
	if changed {
		parsed.RawQuery = query.Encode()
	}
	return parsed.String()
}

func sanitizeValue(key string, value any) any {
	if sensitiveKey(key) {
		return "[REDACTED]"
	}
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			out[k] = sanitizeValue(k, item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = sanitizeValue("", item)
		}
		return out
	case string:
		v = redactURL(v)
		v = credentialPattern.ReplaceAllString(v, "$1=[REDACTED]")
		v = userinfoPattern.ReplaceAllString(v, "://[REDACTED]@")
		return v
	default:
		return value
	}
}

func (l *Logger) Log(level, event string, fields map[string]any) {
	if l == nil || l.out == nil {
		return
	}
	payload := map[string]any{
		"time":  time.Now().UTC().Format(time.RFC3339Nano),
		"level": strings.ToLower(strings.TrimSpace(level)),
		"event": strings.TrimSpace(event),
	}
	if l.nodeID != "" {
		payload["nodeId"] = l.nodeID
	}
	for k, v := range fields {
		payload[k] = sanitizeValue(k, v)
	}
	l.publishDeveloperLog(level, event, fields)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.format == "json" {
		raw, _ := json.Marshal(payload)
		_, _ = fmt.Fprintln(l.out, string(raw))
		return
	}
	_, _ = fmt.Fprintf(l.out, "%s %s", strings.ToUpper(payload["level"].(string)), payload["event"])
	keys := make([]string, 0, len(payload))
	for k := range payload {
		if k != "time" && k != "level" && k != "event" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		_, _ = fmt.Fprintf(l.out, " %s=%v", k, payload[k])
	}
	_, _ = fmt.Fprintln(l.out)
}

func (l *Logger) Info(event string, fields map[string]any)  { l.Log("info", event, fields) }
func (l *Logger) Warn(event string, fields map[string]any)  { l.Log("warn", event, fields) }
func (l *Logger) Error(event string, fields map[string]any) { l.Log("error", event, fields) }
