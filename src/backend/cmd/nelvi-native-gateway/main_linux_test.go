package main

import (
	"strings"
	"testing"
)

func TestGatewayConfinedStatus(t *testing.T) {
	valid := "NoNewPrivs:\t1\nSeccomp:\t2\nSeccomp_filters:\t1\nCapEff:\t0000000000000001\nCapPrm:\t0000000000000001\nCapBnd:\t0000000000000001\nCapInh:\t0000000000000000\nCapAmb:\t0000000000000000\n"
	if !confinedStatus(valid) {
		t.Fatal("valid evidence rejected")
	}
	for _, v := range []string{"", strings.Replace(valid, "Seccomp_filters:\t1\n", "", 1), strings.Replace(valid, "NoNewPrivs:\t1", "NoNewPrivs:\t0", 1), strings.Replace(valid, "CapEff:\t0000000000000001", "CapEff:\t0000000000200001", 1)} {
		if confinedStatus(v) {
			t.Fatal("unsafe evidence accepted")
		}
	}
}
