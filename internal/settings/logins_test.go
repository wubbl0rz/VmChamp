package settings

import (
	"slices"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// The logins row ticks each tool of AuthTools in its Sub, as the features;
// a ticked tool without a shared login warns (on the row and the tool's),
// an unticked one does not. The setting changes all the same.
func TestLoginsRow(t *testing.T) {
	s := Settings{Backend: engine.BackendContainer}
	h := Host{Engine: true, LoginWarns: map[string]string{"claude": "claude: no shared login yet: vmchamp auth claude login"}}
	rows := Rows(&s, h)
	row, claude := rowNamed(rows, "logins"), rowNamed(rows, "claude")
	if row.Sub == nil || claude.Move == nil {
		t.Fatalf("no logins row with claude: %+v", row)
	}
	if row.Value() != "none" || claude.Value() != "no" || row.Warn() != "" || claude.Warn() != "" {
		t.Errorf("off: %q %q, warns %q %q", row.Value(), claude.Value(), row.Warn(), claude.Warn())
	}
	claude.Move(0)
	if !slices.Equal(s.Auth, []string{"claude"}) || row.Value() != "claude" || claude.Value() != "yes" {
		t.Fatalf("ticked: %q %q %q", s.Auth, row.Value(), claude.Value())
	}
	for _, w := range []string{row.Warn(), claude.Warn()} {
		if w != h.LoginWarns["claude"] {
			t.Errorf("ticked without a login warns %q", w)
		}
	}
	if first, last := claude.Ends(); first || !last {
		t.Errorf("ends %v %v", first, last)
	}
	claude.Move(-1)
	if s.Auth != nil || row.Warn() != "" {
		t.Errorf("unticked: %q, warn %q", s.Auth, row.Warn())
	}

	// With a login: no warning.
	s.Auth = []string{"claude"}
	h.LoginWarns = nil
	rows = Rows(&s, h)
	if w := rowNamed(rows, "logins").Warn(); w != "" {
		t.Errorf("with a login: %q", w)
	}
}
