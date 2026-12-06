package main

import (
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// status shows the digest a base was built from with --verbose, and a
// base of a stale local image always.
func TestFromText(t *testing.T) {
	const from = "docker.io/library/debian@sha256:8aa5"
	if got := fromText(engine.Base{}, true); got != "" {
		t.Errorf("unknown: %q", got)
	}
	if got := fromText(engine.Base{From: from}, false); got != "" {
		t.Errorf("not verbose: %q", got)
	}
	if got := fromText(engine.Base{From: from}, true); got != " · from "+from {
		t.Errorf("verbose: %q", got)
	}
	if got := fromText(engine.Base{From: from, Local: true}, false); !strings.Contains(got, from) || !strings.Contains(got, "pull had failed") {
		t.Errorf("local: %q", got)
	}
}
