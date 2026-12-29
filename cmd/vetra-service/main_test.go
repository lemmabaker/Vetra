package main

import (
	"strings"
	"testing"

	"vetra/internal/core"
)

func TestStrictProbeInput(t *testing.T) {
	for _, s := range []string{"", "[]", "null", "{} {}", "{}garbage", `{"op":"other"}`, `{"watch":["local.internal"]}`, `{"exclude":["invalid/path"]}`, `{"watch":["example.org"],"exclude":["example.org"]}`, "{}" + strings.Repeat(" ", core.MaxRequest)} {
		if _, err := probeOptions(strings.NewReader(s)); err == nil || err.Error() != "invalid probe parameters" {
			t.Fatal("expected a constant rejection without reflecting input")
		}
	}
	o, err := probeOptions(strings.NewReader(`{"profileOnly":true,"watch":["example.org"],"exclude":["example.com"]}` + "\n"))
	if err != nil || !o.ProfileOnly || len(o.Watch) != 1 || len(o.Exclude) != 1 {
		t.Fatal("valid probe request rejected")
	}
}
