package server

import "context"

import (
	"strings"
	"testing"
	"time"

	"nelvi/internal/servicecontroller"
	"nelvi/internal/store"
)

func TestTerminalLogicalPathStaysVirtual(t *testing.T) {
	cases := []struct{ cwd, name, want string }{
		{"/", "", "/"},
		{"/Documents", "note.txt", "/Documents/note.txt"},
		{"/Documents", "../Pictures", "/Pictures"},
		{"/Documents", "/Music", "/Music"},
		{"not-an-absolute-path", "hello", "/hello"},
	}
	for _, c := range cases {
		if got := terminalLogicalPath(c.cwd, c.name); got != c.want {
			t.Errorf("path(%q,%q) = %q, want %q", c.cwd, c.name, got, c.want)
		}
	}
	if got := terminalLogicalPath("/"+strings.Repeat("a", 1025), "hello"); got != "/hello" {
		t.Errorf("unbounded cwd accepted: %s", got)
	}
}

func TestTerminalCompletionUsesAuthorizedFileListing(t *testing.T) {
	s, db, admin := fileTestServer(t)
	if _, err := db.SetSetting(context.Background(), store.SettingScopeUser, admin.ID, "ui", "locale", "de-DE"); err != nil {
		t.Fatal(err)
	}
	token, _, err := db.CreateSession(context.Background(), admin.ID, "terminal-test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	user, auth, ok, readErr39 := db.ResolveSession(context.Background(), token)
	if readErr39 != nil {
		t.Fatal(readErr39)
	}
	if !ok {
		t.Fatal("session unavailable")
	}
	owner := &client{}
	owner.setAuth(user, token, auth)
	session := &terminalSession{owner: owner, userID: user.ID, orgID: user.OrganizationID, authSessionID: auth.ID}
	f := servicecontroller.TerminalFrame{Command: "complete", CWD: "/", Args: []string{"ls", "Bil"}}
	if result := s.terminalCommand(session, f); result.Status != 0 || result.Output != "Bilder/\n" {
		t.Fatalf("completion: %+v", result)
	}
	f.Args = []string{"ls", "/../../Bil"}
	if result := s.terminalCommand(session, f); result.Status != 0 || result.Output != "/../../Bilder/\n" {
		t.Fatalf("virtual root completion: %+v", result)
	}
	if _, err := db.SetSetting(context.Background(), store.SettingScopeUser, admin.ID, "ui", "locale", "en-US"); err != nil {
		t.Fatal(err)
	}
	f.Args = []string{"ls", "Pic"}
	if result := s.terminalCommand(session, f); result.Status != 0 || result.Output != "Pictures/\n" {
		t.Fatalf("English completion: %+v", result)
	}
	if result := s.terminalCommand(session, servicecontroller.TerminalFrame{Command: "cd", CWD: "/", Args: []string{"Pictures"}}); result.Status != 0 || result.Output != "/Bilder" {
		t.Fatalf("canonical cwd: %+v", result)
	}
	if result := s.terminalCommand(session, servicecontroller.TerminalFrame{Command: "pwd", CWD: "/Bilder"}); result.Status != 0 || result.Output != "/Pictures\n" {
		t.Fatalf("English pwd: %+v", result)
	}
	session.userID = "another-user"
	if result := s.terminalCommand(session, f); result.Status == 0 || result.Output != "" {
		t.Fatalf("foreign session completed: %+v", result)
	}
}
func TestTerminalCommandArgumentsRejectControlChars(t *testing.T) {
	for _, arg := range []string{"evil\x00value", "line\nbreak", "carriage\rreturn", strings.Repeat("x", 1025)} {
		if err := terminalArgs(servicecontroller.TerminalFrame{Args: []string{arg}}, 1); err == nil {
			t.Fatalf("accepted control characters or oversized argument: %q", arg)
		}
	}
	if err := terminalArgs(servicecontroller.TerminalFrame{Args: []string{"Documents"}}, 1); err != nil {
		t.Fatal(err)
	}
	if err := terminalArgs(servicecontroller.TerminalFrame{}, 1); err == nil {
		t.Fatal("accepted missing argument")
	}
}

func TestTerminalCompletionUsesVirtualPaths(t *testing.T) {
	for _, c := range []struct{ cwd, word, directory, prefix, leaf string }{
		{"/", "Bil", "/", "", "Bil"},
		{"/", "/Bil", "/", "/", "Bil"},
		{"/", "Bilder/Ho", "/Bilder", "Bilder/", "Ho"},
		{"/Bilder", "../Dok", "/", "../", "Dok"},
		{"/", "../../Dok", "/", "../../", "Dok"},
		{"/Bilder", "", "/Bilder", "", ""},
	} {
		d, p, l := terminalCompletionPath(c.cwd, c.word)
		if d != c.directory || p != c.prefix || l != c.leaf {
			t.Errorf("completion(%q,%q) = %q,%q,%q", c.cwd, c.word, d, p, l)
		}
	}
	if got := terminalLogicalPath("/", "../../.."); got != "/" {
		t.Fatalf("virtual root escaped: %q", got)
	}
}

func TestTerminalCompletionSharesListingNames(t *testing.T) {
	out := FileListView{Items: []FileView{
		{Name: "Bilder", Kind: "folder"},
		{Name: "Bild mit Leerzeichen.png", Kind: "file"},
		{Name: "Dokumente", Kind: "folder"},
		{Name: "Bild\nunsafe", Kind: "file"},
	}}
	if got := strings.Join(terminalFileNames(out, "../", "Bil", false, true), "|"); got != "../Bild mit Leerzeichen.png|../Bilder/" {
		t.Fatalf("unexpected candidates %q", got)
	}
	if got := strings.Join(terminalFileNames(out, "", "Bil", true, true), "|"); got != "Bilder/" {
		t.Fatalf("unexpected folder candidates %q", got)
	}
}
