package main

import (
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// status shows a base's source digest with --verbose, and always for a
// stale local image.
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
