package guest

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// -v: each rule to ask for as the host command, alone on its line with
// nothing in front (a triple-click copies exactly it), its label on the
// line above (F102).
func TestWriteNetTestVerbose(t *testing.T) {
	fakeMachineName(t, "myapp")
	var b bytes.Buffer
	WriteNetTest(&b, &NetTest{Target: "https://pypi.org", Query: "q", Answers: []NetAnswer{
		{Ask: "allow name/https pypi.org:@https", Group: "@pypi", AskGroup: "allow name/https @pypi:@https"},
	}}, true)
	want := `  denied: no rule allows it
    ask for: allow name/https pypi.org:@https (or the group @pypi: allow name/https @pypi:@https)
on the host:
vmchamp filter add -m myapp "allow name/https pypi.org:@https"
or the group @pypi:
vmchamp filter add -m myapp "allow name/https @pypi:@https"
`
	if !strings.HasSuffix(b.String(), want) {
		t.Errorf("got:\n%s\nwant the end:\n%s", b.String(), want)
	}
	// Allowed: nothing to paste; without -v: no command.
	b.Reset()
	WriteNetTest(&b, &NetTest{Target: "x", Allowed: true, Answers: []NetAnswer{{NetOutcome: NetOutcome{Allowed: true, Rule: &NetRule{Num: 1}}}}}, true)
	if strings.Contains(b.String(), "vmchamp filter add") {
		t.Errorf("allowed:\n%s", b.String())
	}
	b.Reset()
	WriteNetTest(&b, &NetTest{Target: "x", Answers: []NetAnswer{{Ask: "allow ip/tcp x:22"}}}, false)
	if strings.Contains(b.String(), "vmchamp filter add") || strings.Contains(b.String(), "on the host") {
		t.Errorf("without -v:\n%s", b.String())
	}
	// Two answers, one rule: once; a deny rule above: --at.
	b.Reset()
	WriteNetTest(&b, &NetTest{Target: "x:8443", Answers: []NetAnswer{
		{Carries: "a", Ask: "allow ip/tcp x:8443", Above: 2},
		{Carries: "b", Ask: "allow ip/tcp x:8443", Above: 2},
	}}, true)
	if n := strings.Count(b.String(), "\nvmchamp filter add -m myapp --at 2 \"allow ip/tcp x:8443\"\n"); n != 1 {
		t.Errorf("%d commands:\n%s", n, b.String())
	}
}

func TestWriteNetBlockedVerbose(t *testing.T) {
	fakeMachineName(t, "myapp")
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	var b bytes.Buffer
	WriteNetBlocked(&b, &NetBlocked{Live: true, Targets: []NetBlock{
		{Target: "pypi.org", Kinds: []string{"dns"}, Count: 4, Last: now, Ask: "allow name/https pypi.org:@https", Group: "@pypi", AskGroup: "allow name/https @pypi:@https"},
		{Target: "ads.example.net", Kinds: []string{"dns"}, Count: 1, Last: now, Ask: "allow name/https ads.example.net:@https", DeniedBy: &NetRule{Num: 3, Text: "deny name/https ads.example.net:@https"}},
		{Target: "example.com", Kinds: []string{"dns"}, Count: 1, Last: now, Ask: "allow name/https example.com:@https", AllowedBy: &NetRule{Num: 1}},
		{Target: "host:22", Kinds: []string{"tcp"}, Count: 1, Last: now},
	}}, now, true)
	want := `
pypi.org, on the host:
vmchamp filter add -m myapp "allow name/https pypi.org:@https"
or the group @pypi:
vmchamp filter add -m myapp "allow name/https @pypi:@https"
ads.example.net, on the host:
vmchamp filter add -m myapp --at 3 "allow name/https ads.example.net:@https"
`
	s := b.String()
	if !strings.Contains(s, want) {
		t.Errorf("got:\n%s\nwant in it:\n%s", s, want)
	}
	if strings.Contains(s, "example.com:@https\"") || strings.Contains(s, "host:22, on the host") {
		t.Errorf("a command for an allowed target or one without a rule:\n%s", s)
	}
	b.Reset()
	WriteNetBlocked(&b, &NetBlocked{Targets: []NetBlock{{Target: "pypi.org", Ask: "allow name/https pypi.org:@https"}}}, now, false)
	if strings.Contains(b.String(), "vmchamp filter add") {
		t.Errorf("without -v:\n%s", b.String())
	}
}

// A rule with what the shell takes in double quotes is single-quoted:
// the text comes from names the machine looked up.
func TestHostAddCommand(t *testing.T) {
	for _, c := range []struct {
		rule  string
		above int
		want  string
	}{
		{"allow name/https @pypi:@https", 0, `vmchamp filter add -m myapp "allow name/https @pypi:@https"`},
		{"allow name/https *.cdn.example.com:@https", 0, `vmchamp filter add -m myapp "allow name/https *.cdn.example.com:@https"`},
		{"allow ip/tcp 1.2.3.4/32:5432", 4, `vmchamp filter add -m myapp --at 4 "allow ip/tcp 1.2.3.4/32:5432"`},
		{"allow name/https $(touch x).org:@https", 0, `vmchamp filter add -m myapp 'allow name/https $(touch x).org:@https'`},
		{"allow name/https `id`.org:@https", 0, "vmchamp filter add -m myapp 'allow name/https `id`.org:@https'"},
		{`allow name/https a"b'c!.org:@https`, 0, `vmchamp filter add -m myapp 'allow name/https a"b'\''c!.org:@https'`},
	} {
		if got := HostAddCommand("myapp", c.rule, c.above); got != c.want {
			t.Errorf("%q: %s, want %s", c.rule, got, c.want)
		}
	}
	// No name recorded: no -m; a name the shell would take: quoted.
	if got := HostAddCommand("", "allow ip/tcp x:22", 0); got != `vmchamp filter add "allow ip/tcp x:22"` {
		t.Errorf("no name: %s", got)
	}
	if got := HostAddCommand("my app", "allow ip/tcp x:22", 0); got != `vmchamp filter add -m 'my app' "allow ip/tcp x:22"` {
		t.Errorf("odd name: %s", got)
	}
}

// fakeMachineName sets the project name the host commands carry.
func fakeMachineName(t *testing.T, name string) {
	old := machineName
	machineName = func() string { return name }
	t.Cleanup(func() { machineName = old })
}

// The name comes from InfoFile's name= line.
func TestMachineName(t *testing.T) {
	root := t.TempDir()
	old := Root
	Root = root
	t.Cleanup(func() { Root = old })
	if got := machineName(); got != "" {
		t.Errorf("no file: %q", got)
	}
	os.MkdirAll(filepath.Join(root, "etc/vmchamp"), 0o755)
	os.WriteFile(filepath.Join(root, InfoFile), []byte("name=myapp\nkind=vm\n"), 0o644)
	if got := machineName(); got != "myapp" {
		t.Errorf("got %q", got)
	}
}

// -v goes with test and blocked only.
func TestInfoFilterVerbose(t *testing.T) {
	fakeMachineName(t, "myapp")
	fakeNet(t, map[string]any{"blocked": &NetBlocked{Live: true, Targets: []NetBlock{{Target: "pypi.org", Ask: "allow name/https pypi.org:@https"}}}}, nil)
	var out, eout bytes.Buffer
	if code := InfoFilter(&out, &eout, []string{"blocked", "-v"}); code != 0 || !strings.Contains(out.String(), "\npypi.org, on the host:\nvmchamp filter add -m myapp \"allow name/https pypi.org:@https\"\n") {
		t.Errorf("blocked -v: exit %d\n%s%s", code, out.String(), eout.String())
	}
	out.Reset()
	fakeNet(t, map[string]any{"test": &NetTest{Answers: []NetAnswer{{Ask: "allow ip/tcp x.org:22"}}}}, nil)
	if code := InfoFilter(&out, &eout, []string{"test", "--verbose", "x.org:22"}); code != 1 || !strings.Contains(out.String(), "\non the host:\nvmchamp filter add -m myapp \"allow ip/tcp x.org:22\"\n") {
		t.Errorf("test -v: exit %d\n%s%s", code, out.String(), eout.String())
	}
	eout.Reset()
	if code := InfoFilter(&out, &eout, []string{"-v"}); code != 2 || eout.String() != "error: -v works only with filter test and filter blocked\n  vmchamp-info filter --help\n" {
		t.Errorf("filter -v: exit %d %q", code, eout.String())
	}
}
