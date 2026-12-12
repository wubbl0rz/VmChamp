package runcfg

import (
	"strings"
	"testing"
)

// FuzzSSHConfig: an entry whose SSHHost passes Check (with a valid
// name and user, as vmchamp has them, and any setup ID) is the blocks it should be and no
// more: every line a comment, a Host line of vmchamp's aliases or an
// indented option; no line from a path or the ProxyCommand.
func FuzzSSHConfig(f *testing.F) {
	f.Add("web", "", "dev", "/home/u/.local/share/vmchamp/key", "/home/u/k root", "/home/u/known", "web.vmchamp", "/usr/bin/vmchamp internal ssh-stdio web", 2222)
	f.Add("x", "1a2b", "u", "/a b/%d/${HOME}", "", "/k\nHost *\n ProxyCommand x", "a", "", 1)
	f.Add("x", "x\nHost y", "u", "/k", "/r", "/kh", "a", "sh -c 'x'\nHost evil", 1)
	f.Fuzz(func(t *testing.T, name, setup, user, id, rootID, known, alias, proxy string, port int) {
		if !validName(name) || !validName(user) {
			return
		}
		h := SSHHost{Name: name, Setup: setup, User: user, Port: port, IdentityFile: id, RootIdentityFile: rootID,
			KnownHostsFile: known, HostKeyAlias: alias, ProxyCommand: proxy}
		if h.Check() != nil {
			return
		}
		hosts := 0
		for _, l := range strings.Split(strings.TrimSuffix(SSHConfig(h), "\n"), "\n") {
			switch {
			case l == "" || strings.HasPrefix(l, "# "):
			case strings.HasPrefix(l, "Host "):
				hosts++
				a := strings.TrimPrefix(l, "Host ")
				if a != Alias(setup, name) && a != OpenAlias(setup, name) && a != RootAlias(setup, name) {
					t.Fatalf("Host line %q", l)
				}
			case strings.HasPrefix(l, "  ") && l[2] != ' ':
			default:
				t.Fatalf("line %q in\n%s", l, SSHConfig(h))
			}
		}
		if want := 2 + min(len(rootID), 1); hosts != want {
			t.Fatalf("%d Host lines, want %d:\n%s", hosts, want, SSHConfig(h))
		}
	})
}

// validName is project.ValidName and config.ValidUser's pattern.
func validName(s string) bool {
	if s == "" || len(s) > 32 || !(s[0] >= 'a' && s[0] <= 'z' || s[0] == '_') {
		return false
	}
	return strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789_-") == ""
}
