package composepage

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nelvi/internal/nexarelease"
	"nelvi/internal/store"
)

// TestMain lets the test binary stand in for the Core, which starts itself with
// SandboxCommand to run the compiler.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == SandboxCommand {
		fmt.Fprintln(os.Stderr, RunSandboxed(os.Args[2:]))
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func amount(n int) *int { return &n }

func everything() store.ComposePublishedPage {
	text := func(value string) store.ComposeNode {
		return store.ComposeNode{Type: "text", Template: "text.body", Text: value}
	}
	return store.ComposePublishedPage{Path: "/", Title: "Start", Document: store.ComposeDocument{Version: 3,
		Logic: &store.ComposeLogic{
			State: map[string]json.RawMessage{"open": json.RawMessage("false"), "count": json.RawMessage("3"), "name": json.RawMessage(`"a\"b"`)},
			Actions: map[string][]store.ComposeLogicStep{
				"go":   {{Type: "toggle", Key: "open"}, {Type: "increment", Key: "count", Amount: amount(-2)}, {Type: "increment", Key: "count", Amount: amount(5)}},
				"back": {{Type: "reset", Key: "name"}, {Type: "set", Key: "count", Value: json.RawMessage("7")}},
			},
		},
		Nodes: []store.ComposeNode{
			{Type: "section", Template: "section.wide", Children: []store.ComposeNode{
				{Type: "heading", Template: "heading.hero", Level: 1, Text: "Title"},
				{Type: "text", Template: "text.body", Text: "Count: ", StateKey: "count"},
				{Type: "text", Template: "text.body", Text: "Open: ", StateKey: "open", VisibleWhen: "open"},
				{Type: "button", Template: "button.primary", Label: "Go", Action: "go"},
				{Type: "link", Template: "link.default", Label: "More", Href: "/more"},
			}},
			{Type: "layout", Template: "layout.grid", Columns: 3, Gap: "small", Children: []store.ComposeNode{
				{Type: "card", Template: "card.default", Children: []store.ComposeNode{text("card")}},
				{Type: "container", Tone: "muted", VisibleWhen: "open", Children: []store.ComposeNode{text("inside")}},
				{Type: "card", Template: "card.default"},
			}},
			{Type: "form", Template: "form.local", Label: "Send", Action: "back", Children: []store.ComposeNode{
				{Type: "input", Template: "input.default", Label: "Name", StateKey: "name", InputKind: "text"},
			}},
			{Type: "image", Src: "https://example.org/a.png", Alt: "A"}, {Type: "divider"}, {Type: "navigation"},
			{Type: "submission-form", SubmissionForm: &store.ComposeSubmissionForm{Kind: "contact", Title: "Contact", Fields: []store.ComposeEntityFormField{{Key: "mail", Label: "Mail", Kind: "email"}}}},
			{Type: "interactive", Interaction: &store.ComposeInteraction{Kind: "dialog", Items: []store.ComposeInteractionItem{{Label: "L", Text: "T"}}}},
			{Type: "public-collection", PublicTitle: "Items", PublicItems: []store.ComposePublicItem{{Title: "One", Href: "/one"}}},
			{Type: "app", AppID: "secret.app", Display: "inline", Template: "app.inline"},
		}}}
}

func compiler(t *testing.T) *Compiler {
	t.Helper()
	if _, err := nexarelease.Compiler(); err != nil {
		t.Skip("nexac is not installed")
	}
	return &Compiler{}
}

func TestSourceNamesOnlyThePlaceOfAnApp(t *testing.T) {
	source, err := Source(everything(), store.ComposeTemplates{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(source, "secret.app") {
		t.Fatal("app ID in a public program")
	}
	for _, want := range []string{`position={"9"}`, `<if slot="content" when={v2}>`, "on:change={i0}", "s2 > 1000000"} {
		if !strings.Contains(source, want) {
			t.Errorf("missing %s in\n%s", want, source)
		}
	}
}

func TestEveryElementCompiles(t *testing.T) {
	c := compiler(t)
	programs, err := c.Compile(context.Background(), []store.ComposePublishedPage{everything(), everything()}, store.ComposeTemplates{})
	if err != nil {
		t.Fatal(err)
	}
	if len(programs) != 2 || !strings.HasPrefix(string(programs[1]), "NXBF") {
		t.Fatalf("no programs: %d", len(programs))
	}
	if version, err := c.Version(); err != nil || !strings.HasPrefix(version, "nexa-") {
		t.Fatalf("version %q %v", version, err)
	}
}

// User text never becomes source: whatever a page contains stays one literal.
func TestUserTextStaysText(t *testing.T) {
	c := compiler(t)
	marker := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(marker, []byte("FILE-CONTENT-MARKER"), 0o600); err != nil {
		t.Fatal(err)
	}
	texts := []string{
		"#embed \"" + marker + "\"", "\n#embed " + marker + "\n", "#embedl(" + marker + ")", `" /> <pageText slot="content" value={"x`,
		`"}` + "\n\t}\n\tfn evil() {", `\`, `\\"`, "{v0}", "${v0}", "/** */", "</pageRoot>", "\u2028\u0000\u0007", "#end\n#registry", "äöü 🎉 العربية",
	}
	page := store.ComposePublishedPage{Path: "/", Document: store.ComposeDocument{Version: 3}}
	for _, text := range texts {
		page.Document.Nodes = append(page.Document.Nodes, store.ComposeNode{Type: "text", Text: text}, store.ComposeNode{Type: "button", Label: text, Href: text})
	}
	programs, err := c.Compile(context.Background(), []store.ComposePublishedPage{page}, store.ComposeTemplates{})
	if err != nil {
		t.Fatal(err)
	}
	program := string(programs[0])
	if strings.Contains(program, "FILE-CONTENT-MARKER") {
		t.Fatal("a page embedded a file of the server")
	}
	for _, want := range []string{"#embed \"" + marker + "\"", `" /> <pageText slot="content" value={"x`, "äöü 🎉 العربية", "#end\n#registry"} {
		if !strings.Contains(program, want) {
			t.Errorf("text is not in the program: %q", want)
		}
	}
}

func TestFailureNamesThePage(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "nexac")
	script := "#!/bin/sh\ncase \"$*\" in *1.nxsh*) echo 'bad page' >&2; exit 1;; esac\n[ \"$1\" = fmt ] || printf NXBF > \"$3\"\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(nexarelease.CompilerEnv, fake)
	pages := []store.ComposePublishedPage{{Path: "/"}, {Path: "/broken"}}
	_, err := (&Compiler{}).Compile(context.Background(), pages, store.ComposeTemplates{})
	if err == nil || !strings.Contains(err.Error(), "page /broken") || !strings.Contains(err.Error(), "bad page") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCompilerRunsWithoutTheEnvironmentOfTheCore(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "nexac")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho \"token=[$NELVI_SERVICE_TOKEN]\"; ls; exit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(nexarelease.CompilerEnv, fake)
	t.Setenv("NELVI_SERVICE_TOKEN", "very-secret")
	_, err := (&Compiler{}).Compile(context.Background(), []store.ComposePublishedPage{{Path: "/"}}, store.ComposeTemplates{})
	if err == nil || strings.Contains(err.Error(), "very-secret") || !strings.Contains(err.Error(), "token=[]") {
		t.Fatalf("unexpected: %v", err)
	}
}
