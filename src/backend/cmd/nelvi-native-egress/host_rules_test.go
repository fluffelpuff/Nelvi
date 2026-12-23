package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRenderHostRulesCLI(t *testing.T) {
	var out bytes.Buffer
	if err := renderHostRules(&out, []string{"lab-in", "lab-out", "10.90.0.2", "11.90.0.2", "12.90.0.0/24"}); err != nil || !strings.HasPrefix(out.String(), "create table inet nelvi_native_egress\n") {
		t.Fatalf("render: %v", err)
	}
	out.Reset()
	if err := renderHostRules(&out, []string{"lab-in", "lab-out", "10.90.0.2", "11.90.0.2", "bad"}); err == nil || out.Len() != 0 {
		t.Fatal("invalid config produced rules")
	}
}
