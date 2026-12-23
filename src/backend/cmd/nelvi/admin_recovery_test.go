package main

import "context"

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"nelvi/internal/store"
)

func TestAdminResetPasswordFromFile(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	if _, _, err := store.Open(dataDir, "admin", "OldAdminPass123!"); err != nil {
		t.Fatal(err)
	}
	passwordFile := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(passwordFile, []byte("NewAdminPass123!\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NELVI_DATA_DIR", dataDir)
	t.Setenv("NELVI_ADDR", ":0")
	if err := runAdminResetPassword([]string{"admin", "--password-file", passwordFile}); err != nil {
		t.Fatal(err)
	}
	reopened, _, err := store.Open(dataDir, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, readErr32 := reopened.Authenticate(context.Background(), "admin", "OldAdminPass123!"); readErr32 != nil || (ok) {
		t.Fatal("old password still authenticates after CLI recovery")
	}
	if _, ok, readErr35 := reopened.Authenticate(context.Background(), "admin", "NewAdminPass123!"); readErr35 != nil || (!ok) {
		t.Fatal("new password does not authenticate after CLI recovery")
	}
	raw, err := os.ReadFile(filepath.Join(dataDir, "nelvi-state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "OldAdminPass123!") || strings.Contains(string(raw), "NewAdminPass123!") {
		t.Fatal("plaintext password leaked into state")
	}
}

func TestAdminResetPasswordRefusesRunningCore(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	t.Setenv("NELVI_ADDR", ":"+strconv.Itoa(port))
	if err := runAdminResetPassword([]string{"admin", "--password-file", "/does/not/matter"}); err == nil {
		t.Fatal("online reset was not refused")
	}
}
