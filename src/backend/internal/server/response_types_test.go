package server

import (
	"encoding/json"
	"testing"
)

// jsonObject returns a typed response the way a client sees it on the wire.
func jsonObject(t testing.TB, value any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// resultObject returns a response result as the generic wire object.
func resultObject(t testing.TB, result any) map[string]any {
	t.Helper()
	return jsonObject(t, result)
}

// objectList reads a JSON array of objects, whether it is still typed or decoded.
func objectList(value any) []map[string]any {
	switch list := value.(type) {
	case []map[string]any:
		return list
	case []any:
		out := make([]map[string]any, 0, len(list))
		for _, raw := range list {
			if item, ok := raw.(map[string]any); ok {
				out = append(out, item)
			}
		}
		return out
	}
	return nil
}

// stringList reads a JSON array of strings, whether typed or decoded.
func stringList(value any) []string {
	switch list := value.(type) {
	case []string:
		return list
	case []any:
		out := make([]string, 0, len(list))
		for _, raw := range list {
			if item, ok := raw.(string); ok {
				out = append(out, item)
			}
		}
		return out
	}
	return nil
}
