package main

import "testing"

func TestNodeIDValidation(t *testing.T) {
	for _, v := range []string{"compose-1", "compose.node_2"} {
		if !safeNodeID(v) {
			t.Fatal(v)
		}
	}
	for _, v := range []string{"", "bad id", "x/y", "x\nSet-Cookie:bad"} {
		if safeNodeID(v) {
			t.Fatal(v)
		}
	}
}
