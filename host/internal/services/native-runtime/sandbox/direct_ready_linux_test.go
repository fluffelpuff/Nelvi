package sandbox

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestDirectInitReady(t *testing.T) {
	if err := readDirectInitReady(bytes.NewReader([]byte{1})); err != nil {
		t.Fatal(err)
	}
	var frame bytes.Buffer
	cause := fmt.Errorf("NATIVE_DIRECT_PROC: /private/test: %w", syscall.EPERM)
	if err := reportDirectInitFailure(&frame, "NATIVE_DIRECT_INIT_BOOTSTRAP", cause); err != nil {
		t.Fatal(err)
	}
	if err := readDirectInitReady(&frame); !errors.Is(err, syscall.EPERM) || !strings.Contains(err.Error(), "NATIVE_DIRECT_PROC,NATIVE_DIRECT_ERRNO_1") || strings.Contains(err.Error(), "/private/test") {
		t.Fatalf("unsafe or missing failure evidence: %v", err)
	}
	if err := reportDirectInitFailure(&frame, "NATIVE_DIRECT_EXEC_BOOTSTRAP", syscall.EACCES); err != nil {
		t.Fatal(err)
	}
	if err := readDirectInitReady(&frame); !errors.Is(err, syscall.EACCES) || !strings.Contains(err.Error(), "NATIVE_DIRECT_EXEC_BOOTSTRAP,NATIVE_DIRECT_ERRNO_13") {
		t.Fatalf("missing fallback: %v", err)
	}
	for _, input := range [][]byte{nil, {2}, {0}, {0, 0, 0, 0}, {0, 1, 0, 0, 'x'}, {0, 115, 0, 0}} {
		if err := readDirectInitReady(bytes.NewReader(input)); err == nil {
			t.Fatalf("accepted malformed frame %v", input)
		}
	}
}

func TestDirectOverlayUpperTraversal(t *testing.T) {
	bundle := filepath.Join(t.TempDir(), "bundle")
	if err := os.Mkdir(bundle, 0700); err != nil {
		t.Fatal(err)
	}
	upper := filepath.Join(bundle, "upper")
	if err := createDirectOverlayUpper(upper); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(upper)
	if err != nil || st.Mode().Perm() != 0755 {
		t.Fatalf("upper is not traversable: %v %v", st, err)
	}
	if st, err = os.Stat(bundle); err != nil || st.Mode().Perm()&0077 != 0 {
		t.Fatalf("bundle lost privacy: %v %v", st, err)
	}
	if os.Geteuid() != 0 {
		return
	}
	if err = verifyDirectRootTraversal(upper); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(upper, 0700); err != nil {
		t.Fatal(err)
	}
	if err = verifyDirectRootTraversal(upper); err == nil {
		t.Fatal("accepted inaccessible root")
	}
}
