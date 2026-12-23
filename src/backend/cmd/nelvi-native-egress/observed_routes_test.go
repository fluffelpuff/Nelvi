package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestObservedRoutePrefixes(t *testing.T) {
	var out bytes.Buffer
	src := `[{"dst":"default"},{"dst":"10.0.0.0/8"},{"dst":"8.8.8.0/24","table":200},{"dst":"8.8.8.0/24"},{"dst":"9.9.9.9"},{"dst":"0.0.0.0/0"}]`
	if err := observedRoutePrefixes(strings.NewReader(src), &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "10.0.0.0/8\n8.8.8.0/24\n9.9.9.9/32\n" {
		t.Fatal(out.String())
	}
	for _, bad := range []string{`null`, `{}`, `[{}]`, `[{"dst":"8.8.8.1/24"}]`, `[{"dst":"::/64"}]`} {
		if err := observedRoutePrefixes(strings.NewReader(bad), &out); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}
