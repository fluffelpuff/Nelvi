package compatibility

import (
	"strings"
	"testing"

	"nelvi/internal/nar"
)

// app builds a package whose program imports the named functions; the imports of
// a really compiled program are covered by the CLI tests.
func app(functions []string, permissions ...string) *nar.Document {
	program := "NXBF"
	for _, name := range functions {
		program += "\x0b\x05nelvi\x0b" + string(rune(len(name))) + name
	}
	d := nar.NewDocument(nar.FormatApp, "org.example.demo", "0.1.0", "Demo")
	d.Permissions = permissions
	d.Resources = []nar.Resource{nar.NewResource("ui.main", nar.ResourceTypeNexa, "application/vnd.nexa.nxbf", []byte(program))}
	d.App = &nar.AppSpec{LaunchPermission: "org.example.demo.launch", Windows: []nar.WindowDefinition{{ID: "main", Title: "Main", UI: "ui.main", Initial: true}}}
	return d
}

func TestIssues(t *testing.T) {
	const launch = "org.example.demo.launch"
	for name, test := range map[string]struct {
		functions, permissions []string
		code                   string
	}{
		"declared permission": {[]string{"SystemInfo", "Notify"}, []string{launch, "nelvi.system.read"}, ""},
		"missing permission":  {[]string{"SystemInfo"}, []string{launch}, "missing-permission"},
		"Try variant":         {[]string{"TrySystemInfo"}, []string{launch}, "missing-permission"},
		"not app callable":    {[]string{"CurrentUser"}, []string{launch}, "method-not-app-callable"},
		"resource check":      {[]string{"QueryEntities"}, []string{launch}, "dynamic-authorization"},
		"launch permission":   {nil, nil, "launch-permission-undeclared"},
	} {
		t.Run(name, func(t *testing.T) {
			report, err := Check(app(test.functions, test.permissions...), ProductVersion)
			if err != nil {
				t.Fatal(err)
			}
			if test.code == "" && len(report.Issues) == 0 {
				return
			}
			if len(report.Issues) != 1 || report.Issues[0].Code != test.code {
				t.Fatalf("want %q, got %+v", test.code, report)
			}
		})
	}
	if _, err := Check(app(nil), "2.0.0"); err == nil || !strings.Contains(err.Error(), "unsupported target") {
		t.Fatalf("unsupported target allowed: %v", err)
	}
}
