package settings

import (
	"slices"
	"strings"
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

	// ssh is a tool of the row too: ticked without an ssh agent on the
	// host it warns, but saves; KEY=VALUE auth=ssh,claude sets both.
	s.Auth = nil
	warn := "ssh: no ssh agent on the host (SSH_AUTH_SOCK)"
	rows = Rows(&s, Host{Engine: true, LoginWarns: map[string]string{"ssh": warn}})
	row, ssh := rowNamed(rows, "logins"), rowNamed(rows, "ssh")
	if ssh.Move == nil || ssh.Note() != "your keys, via your ssh agent" {
		t.Fatalf("no ssh in the logins row: %+v", row)
	}
	ssh.Move(1)
	if !s.AuthSSH() || s.AuthClaude() || row.Value() != "ssh" || row.Warn() != warn || ssh.Warn() != warn {
		t.Errorf("ssh ticked: %q %q, warn %q %q", s.Auth, row.Value(), row.Warn(), ssh.Warn())
	}
	if err := s.Set(Host{}, "auth", "ssh,claude"); err != nil || !slices.Equal(s.Auth, []string{"claude", "ssh"}) {
		t.Errorf("auth=ssh,claude: %v %q", err, s.Auth)
	}
	if err := s.Set(Host{}, "ssh_agent", "true"); err == nil || !strings.Contains(err.Error(), `unknown key "ssh_agent"`) {
		t.Errorf("ssh_agent=true: %v", err)
	}
	// An old settings file with ssh_agent reads as without it, either value.
	for _, v := range []string{"true", "false"} {
		got, err := Parse([]byte("backend = \"container\"\nssh_agent = " + v + "\n"))
		if err != nil || got.AuthSSH() {
			t.Errorf("old ssh_agent = %s: %v %+v", v, err, got)
		} else if strings.Contains(string(got.Format("/p")), "ssh_agent") {
			t.Errorf("ssh_agent = %s saved again", v)
		}
	}

	// With a login: no warning.
	s.Auth = []string{"claude"}
	h.LoginWarns = nil
	rows = Rows(&s, h)
	if w := rowNamed(rows, "logins").Warn(); w != "" {
		t.Errorf("with a login: %q", w)
	}
}
