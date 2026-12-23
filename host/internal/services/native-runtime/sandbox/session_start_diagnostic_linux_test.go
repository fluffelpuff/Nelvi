package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func TestSessionStartDiagnosticCodes(t *testing.T) {
	cause := errors.Join(fmt.Errorf("NATIVE_DIRECT_ROOT_TARGET_SYS: /private/root/sys: %w", syscall.EACCES), errors.New("untrusted raw output"))
	w := httptest.NewRecorder()
	writeSessionStartDiagnostic(w, cause)
	var v struct {
		Codes []string `json:"codes"`
	}
	if w.Code != 503 || w.Header().Get("Content-Type") != "application/json" || json.Unmarshal(w.Body.Bytes(), &v) != nil || !slices.Equal(v.Codes, []string{"NATIVE_DIRECT_ROOT_TARGET_SYS", "NATIVE_DIRECT_ERRNO_13"}) || strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "untrusted") {
		t.Fatalf("unsafe/missing diagnosis: %d %s", w.Code, w.Body.String())
	}
	if got := sessionStartDiagnosticCodes(errors.New("unexpected raw error")); !slices.Equal(got, []string{"NATIVE_START_PREPARATION_FAILED"}) {
		t.Fatal(got)
	}
	d := diagnosticFor("session-"+strings.Repeat("a", 24), "constructing", cause)
	if d.Component != "storage" || d.Code != "NATIVE_RUNTIME_STORAGE_FAILED" || !d.valid(d.ID) {
		t.Fatal(d)
	}
}
