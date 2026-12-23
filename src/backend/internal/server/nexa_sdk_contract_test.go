package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/protocol"
)

// The Nexa SDK (src/sdk/nexa/nelvi.nxsh) declares the request of every nelvi:: function, and the
// frontend sends those fields to the Core method the generated table names. The Core decodes
// parameters strictly, so a field the SDK declares but the method does not know makes the call
// fail at run time. This test sends every declared field, with a non-zero value, to the real
// dispatcher and fails on unknown fields and on type mismatches.

var (
	nexaFunctionLine = regexp.MustCompile(`'nelvi::(\w+)': \{ method: '([^']+)', key: (null|'[^']+'), args: \[([^\]]*)\], result: '[^']*' \}`)
	nexaStructLine   = regexp.MustCompile(`^  '(\w+)': \[(.*)\],?$`)
	nexaFieldPair    = regexp.MustCompile(`\['(\w+)', '([^']+)'\]`)
)

type nexaSDKFunction struct{ name, method, key, arg string }

func loadNexaSDKTable(t *testing.T) ([]nexaSDKFunction, map[string][][2]string) {
	t.Helper()
	path := filepath.Join("..", "..", "..", "frontend", "src", "app", "apps", "nexa", "nelvi-nexa-api.generated.ts")
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		t.Skip("frontend sources are not part of this build context")
	}
	if err != nil {
		t.Fatal(err)
	}
	var functions []nexaSDKFunction
	structs := map[string][][2]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		if m := nexaFunctionLine.FindStringSubmatch(line); m != nil {
			args := strings.Split(strings.ReplaceAll(m[4], "'", ""), ",")
			arg := ""
			if strings.TrimSpace(m[4]) != "" {
				if len(args) != 1 {
					t.Fatalf("nelvi::%s: Core functions take at most one argument", m[1])
				}
				arg = strings.TrimSpace(args[0])
			}
			functions = append(functions, nexaSDKFunction{name: m[1], method: m[2], key: strings.Trim(m[3], "'"), arg: arg})
			continue
		}
		if m := nexaStructLine.FindStringSubmatch(line); m != nil {
			var fields [][2]string
			for _, pair := range nexaFieldPair.FindAllStringSubmatch(m[2], -1) {
				fields = append(fields, [2]string{pair[1], pair[2]})
			}
			structs[m[1]] = fields
		}
	}
	if len(functions) < 100 || len(structs) < 100 {
		t.Fatalf("generated SDK table not understood: %d functions, %d structs", len(functions), len(structs))
	}
	return functions, structs
}

// nexaProbeValue is a non-zero JSON value of a type in SDK source notation.
func nexaProbeValue(t *testing.T, structs map[string][][2]string, typ string, depth int) any {
	typ = strings.TrimSpace(typ)
	switch {
	case strings.HasPrefix(typ, "?"):
		return nexaProbeValue(t, structs, typ[1:], depth)
	case strings.HasSuffix(typ, "[]"):
		return []any{nexaProbeValue(t, structs, strings.TrimSuffix(typ, "[]"), depth)}
	case strings.HasPrefix(typ, "map[string,"):
		return map[string]any{"k": nexaProbeValue(t, structs, strings.TrimSuffix(strings.TrimPrefix(typ, "map[string,"), "]"), depth)}
	case typ == "string":
		return "probe"
	case typ == "int":
		return 1
	case typ == "bool":
		return true
	case typ == "float64":
		return 1.5
	}
	fields, ok := structs[typ]
	if !ok {
		t.Fatalf("unknown SDK type %q", typ)
	}
	object := map[string]any{}
	if depth > 4 {
		return object
	}
	for _, field := range fields {
		object[strings.TrimSuffix(field[0], "_")] = nexaProbeValue(t, structs, field[1], depth+1)
	}
	return object
}

// Calls whose request the frontend rewrites before sending (free-form JSON text, Compose
// documents); for them only unknown fields count.
var nexaSDKRewritten = map[string]bool{"SetServiceConfig": true, "CreateEntity": true, "UpdateEntity": true, "QueryEntities": true}

func TestNexaSDKRequestsMatchCoreParameters(t *testing.T) {
	functions, structs := loadNexaSDKTable(t)
	db := testStore(t)
	admin, ok, err := db.Authenticate(context.Background(), "admin", "AdminPass123!")
	if err != nil || !ok {
		t.Fatalf("admin: %v", err)
	}
	token, auth, err := db.CreateSession(context.Background(), admin.ID, "nexa-sdk-contract", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), StaticDir: t.TempDir(), EventReplayCapacity: 32}, db)
	if err != nil {
		t.Fatal(err)
	}
	c := &client{}
	c.setAuth(admin, token, auth)
	call := func(method string, params map[string]any) protocol.Response {
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.dispatch(&requestContext{Context: ctx, server: srv, client: c, request: protocol.Request{ID: "nexa-sdk", Method: method, Params: raw}}).response
	}
	message := func(r protocol.Response) string {
		if r.Error == nil {
			return ""
		}
		return r.Error.Message
	}
	var problems []string
	strict := 0
	for _, fn := range functions {
		if fn.arg == "" || strings.HasPrefix(fn.method, "compose.") {
			continue
		}
		var params map[string]any
		if fn.key != "" && fn.key != "null" {
			params = map[string]any{fn.key: nexaProbeValue(t, structs, fn.arg, 0)}
		} else {
			value, ok := nexaProbeValue(t, structs, fn.arg, 0).(map[string]any)
			if !ok {
				t.Fatalf("nelvi::%s: argument %s is neither a struct nor keyed", fn.name, fn.arg)
			}
			params = value
		}
		// A field nobody knows shows whether this method decodes its parameters strictly.
		probe := map[string]any{"zzNexaProbe": 1}
		for k, v := range params {
			probe[k] = v
		}
		if !strings.Contains(message(call(fn.method, probe)), `unknown field "zzNexaProbe"`) {
			continue
		}
		strict++
		got := message(call(fn.method, params))
		if strings.Contains(got, "unknown field") || (!nexaSDKRewritten[fn.name] && strings.Contains(got, "cannot unmarshal")) {
			problems = append(problems, "nelvi::"+fn.name+" ("+fn.method+"): "+got)
		}
	}
	sort.Strings(problems)
	t.Logf("%d SDK requests reached strict Core decoding", strict)
	if strict < 20 {
		t.Fatalf("only %d SDK requests reached strict decoding; the probe no longer works", strict)
	}
	if len(problems) > 0 {
		t.Fatalf("SDK requests the Core rejects:\n%s", strings.Join(problems, "\n"))
	}
}
