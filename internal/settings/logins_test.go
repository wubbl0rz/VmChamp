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
	h := Host{Engine: true, LoginWarns: map[string]string{"claude": "claude: no login yet: vmchamp auth claude login"}}
	rows := Rows(&s, h)
	row, claude := rowNamed(rows, "logins"), rowNamed(rows, "claude")
	if row.Sub == nil || claude.Move == nil {
		t.Fatalf("no logins row with claude: %+v", row)
	}
	if row.Value() != "none" || claude.Value() != "no" || row.Warn() != "" || claude.Warn() != "" {
		t.Errorf("off: %q %q, warns %q %q", row.Value(), claude.Value(), row.Warn(), claude.Warn())
	}
	// The note counts the ticked tools, as the features row.
	if n := row.Note(); n != "0 of 3" {
		t.Errorf("off: note %q", n)
	}
	claude.Move(0)
	if n := row.Note(); n != "1 of 3" {
		t.Errorf("ticked: note %q", n)
	}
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

	// ssh is a tool of the row too; KEY=VALUE auth=ssh,claude sets both;
	// ssh-host is gone.
	s.Auth = nil
	rows = Rows(&s, Host{Engine: true})
	row, ssh := rowNamed(rows, "logins"), rowNamed(rows, "ssh")
	if ssh.Move == nil || ssh.Note() != "keys of the vmchamp ssh agent" {
		t.Fatalf("no ssh in the logins row: %+v", row)
	}
	ssh.Move(1)
	if !s.AuthSSH() || row.Value() != "ssh" || row.Warn() != "" {
		t.Errorf("ssh ticked: %q %q, warn %q", s.Auth, row.Value(), row.Warn())
	}
	if err := s.Set(Host{}, "auth", "ssh,claude"); err != nil || !slices.Equal(s.Auth, []string{"claude", "ssh"}) {
		t.Errorf("auth=ssh,claude: %v %q", err, s.Auth)
	}
	if err := s.Set(Host{}, "auth", "ssh-host"); err == nil {
		t.Error("auth=ssh-host taken")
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

// ssh_keys: NAME or NAME:confirm, sorted, each name once; written back as
// a list. The ssh_agent line of the first betas' files is skipped and
// left out at the next save.
func TestSSHKeys(t *testing.T) {
	ks, err := ParseSSHKeys("signing:confirm, github,signing")
	if err != nil || !slices.Equal(ks, []string{"github", "signing:confirm"}) {
		t.Fatalf("%q %v", ks, err)
	}
	for _, bad := range []string{"Github", "-x", "a:b", "a/b", strings.Repeat("a", 33)} {
		if _, err := ParseSSHKeys(bad); err == nil {
			t.Errorf("%q taken", bad)
		}
	}
	var s Settings
	s.SetSSHKey(SSHKey{Name: "b", Confirm: true})
	s.SetSSHKey(SSHKey{Name: "a"})
	s.SetSSHKey(SSHKey{Name: "b"})
	if !slices.Equal(s.SSHKeys, []string{"a", "b"}) {
		t.Errorf("set: %q", s.SSHKeys)
	}
	if !s.DropSSHKey("a") || s.DropSSHKey("a") || !slices.Equal(s.SSHKeys, []string{"b"}) {
		t.Errorf("drop: %q", s.SSHKeys)
	}
	if err := s.Set(Host{}, "ssh_keys", "x:confirm,y"); err != nil || !slices.Equal(s.Keys(), []SSHKey{{"x", true}, {"y", false}}) {
		t.Errorf("ssh_keys=: %v %v", err, s.Keys())
	}

	p, err := Parse([]byte("backend = \"container\"\nssh_agent = false\nauth = [\"ssh\"]\nssh_keys = [\"github:confirm\"]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !p.AuthSSH() || !slices.Equal(p.SSHKeys, []string{"github:confirm"}) {
		t.Errorf("parsed: %q %q", p.Auth, p.SSHKeys)
	}
	out := string(p.Format("/src/x"))
	if strings.Contains(out, "ssh_agent") || !strings.Contains(out, "ssh_keys = [\"github:confirm\"]\n") {
		t.Errorf("written:\n%s", out)
	}
}
