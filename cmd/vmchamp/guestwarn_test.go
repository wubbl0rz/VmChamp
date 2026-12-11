package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The setup script's plan.WarnMarker lines are warnings that stay (also
// without a terminal); the rest stays for the error of a failed setup.
func TestGuestWarnings(t *testing.T) {
	var phases, log bytes.Buffer
	task := ui.NewLineTask("app", time.Now(), &phases, &log)
	rest := guestWarnings(task, "mkdir: oops\n"+plan.WarnMarker+"seeding the home /home/u in the machine failed\n\n")
	got := log.String()
	if !strings.Contains(got, "warning") || !strings.Contains(got, "seeding the home /home/u in the machine failed") || strings.Contains(got, plan.WarnMarker) {
		t.Errorf("shown %q, want the warning without its marker", got)
	}
	if rest != "mkdir: oops" {
		t.Errorf("rest %q", rest)
	}
}
