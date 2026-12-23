package commands

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCommandParsingRejectsInjectionAndDuplicate(t *testing.T) {
	for _, a := range [][]string{{"runtime", "audit", "--instance", "../bad"}, {"instances", "list", "--home", "a\nb"}, {"instances", "list", "--json", "--lang=fr"}, {"instances", "list", "--home", "/tmp", "--home", "/etc"}} {
		r, e := Parse(a)
		if e == nil && r.Name == "instances" && r.Action == "list" && r.Home == "a\nb" {
			t.Fatal("injection accepted")
		}
		if e == nil && a[2] != "--instance" {
			t.Fatal("unexpected accept", a)
		}
	}
}
func TestGoUpdateApplyAlwaysBlocked(t *testing.T) {
	req := Request{Name: "upgrades", Action: "apply", Instance: "legacy-nelvi-force-4", Home: t.TempDir(), Confirm: true}
	res, e := (Registry{}).Execute(context.Background(), req)
	if e == nil || res.Status != "blocked" || ExitCode(res, e) == 0 {
		t.Fatal("unsafe update allowed", res, e)
	}
}
func TestVersionHelpAreStandalone(t *testing.T) {
	for _, arg := range []string{"--version", "--help"} {
		r, e := Parse([]string{arg})
		if e != nil {
			t.Fatal(e)
		}
		if _, e := (Registry{}).Execute(context.Background(), r); e != nil {
			t.Fatal(e)
		}
	}
}

func TestNativeInstancePreparationRequiresConfirmationAndNeverUsesDocker(t *testing.T) {
	home := filepath.Join(t.TempDir(), "new-home")
	for _, args := range [][]string{
		{"instances", "init", "--id", "new-one", "--engine", "docker"},
		{"instances", "init", "--id", "new-one", "--engine", "wrong", "--confirm"},
		{"instances", "init", "--id", "../invalid", "--confirm"},
	} {
		r, err := Parse(append(args, "--home", home))
		if err != nil {
			continue
		}
		result, err := (Registry{}).Execute(context.Background(), r)
		if err == nil || result.Status != "blocked" {
			t.Fatalf("accepted unsafe create: %v, %v", result, err)
		}
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatal("unsafe create should not create home")
	}
	r, err := Parse([]string{"instances", "init", "--id", "new-one", "--confirm", "--home", home})
	if err != nil {
		t.Fatal(err)
	}
	result, err := (Registry{}).Execute(context.Background(), r)
	if err != nil || result.Status != "completed" {
		t.Fatalf("creation failed: %v %v", result, err)
	}
	again, err := (Registry{}).Execute(context.Background(), r)
	if err == nil || again.Status != "blocked" {
		t.Fatal("duplicate create accepted")
	}
}

func TestRuntimeMutationsRequireConfirmationAndExpectedDaemon(t *testing.T) {
	home := t.TempDir()
	for _, action := range []string{"start", "stop", "resume"} {
		for _, args := range [][]string{
			{"runtime", action, "--instance", "example", "--home", home},
			{"runtime", action, "--instance", "example", "--home", home, "--confirm"},
		} {
			request, err := Parse(args)
			if err != nil {
				t.Fatal(err)
			}
			result, err := (Registry{}).Execute(context.Background(), request)
			if err == nil || result.Code == "OK" {
				t.Fatalf("unconfirmed mutation allowed: %v %+v", args, result)
			}
		}
	}
}

func TestEngineSelectionRemoved(t *testing.T) {
	for _, mode := range []string{"docker", "dind"} {
		if _, err := Parse([]string{"install", "--engine", mode}); err == nil {
			t.Fatalf("engine flag accepted: %s", mode)
		}
		if _, err := Parse([]string{"instances", "init", "--engine", mode}); err == nil {
			t.Fatalf("engine flag accepted: %s", mode)
		}
	}
}

// The native manager replaces the historical Node host language contract.
func TestHostLanguageSelection(t *testing.T) {
	t.Setenv("LANG", "de_DE.UTF-8")
	t.Setenv("LC_ALL", "de_DE.UTF-8")
	t.Setenv("LANGUAGE", "de")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--plain"}, "en"},
		{[]string{"--plain", "--lang=de"}, "de"},
		{[]string{"--plain", "--lang=en"}, "en"},
	} {
		got, err := Parse(tc.args)
		if err != nil || got.Lang != tc.want {
			t.Fatalf("language selection %v: got %q, err %v", tc.args, got.Lang, err)
		}
	}
}
