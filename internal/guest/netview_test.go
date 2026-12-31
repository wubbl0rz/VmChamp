package guest

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
)

// fakeNet makes askNet answer from views (by what), else with err.
func fakeNet(t *testing.T, views map[string]any, err error) *[]string {
	t.Helper()
	var asked []string
	old := askNet
	t.Cleanup(func() { askNet = old })
	askNet = func(what, proto, target string, v any) error {
		asked = append(asked, strings.TrimSpace(what+" "+proto+" "+target))
		if err != nil {
			return err
		}
		b, _ := json.Marshal(views[what])
		return json.Unmarshal(b, v)
	}
	return &asked
}

var testRules = &NetRules{Network: "filtered", Rules: []NetRule{
	{Num: 1, Text: "allow name/https example.com:@https", Words: "HTTPS to example.com (name checked)"},
	{Num: 2, Text: "allow ip/tcp github.com:@ssh", Words: "tcp to the addresses netd hands out for github.com on port 22 (no name check: whatever answers there)"},
	{Num: 3, Text: "allow name/http @distro:@http", Words: "plain HTTP to the names of @distro (name checked)"},
	{Num: 4, Text: "allow name/https @distro:@https", Words: "HTTPS to the names of @distro (name checked)"},
}, Groups: []NetGroup{{Name: "@distro", Kind: "names", Origin: "vmchamp", Content: "deb.debian.org"}}}

// Plain vmchamp-info in filtered: the count on the network line, no
// rule list; without a bridge it says so; --json has the rules.
func TestInfoFilterCount(t *testing.T) {
	in := &Info{Name: "m", Kind: "vm", Kernel: InfoKernelOwn, Version: "v1"}
	setNetwork(in, "filtered", "", "10.0.3.1")
	fakeNet(t, map[string]any{bridge.NetRules: testRules, bridge.NetBlocked: &NetBlocked{Live: true, Targets: []NetBlock{{Target: "x.org:443", Count: 2}}}}, nil)
	AskFilter(in, true)
	var b bytes.Buffer
	WriteInfo(&b, in, false, false, false)
	if l := firstLine(b.String(), "network"); l != "network     filtered · 4 rules · on the host: vmchamp filter" {
		t.Errorf("network line %q", l)
	}
	if strings.Contains(b.String(), "allow ") {
		t.Errorf("plain vmchamp-info lists rules:\n%s", b.String())
	}
	b.Reset()
	WriteInfo(&b, in, true, false, false)
	if !strings.Contains(b.String(), `"text": "allow ip/tcp github.com:@ssh"`) || !strings.Contains(b.String(), `"target": "x.org:443"`) {
		t.Errorf("--json lacks the rules or blocked:\n%s", b.String())
	}

	in = &Info{Name: "m", Kind: "vm", Kernel: InfoKernelOwn, Version: "v1"}
	setNetwork(in, "filtered", "", "10.0.3.1")
	fakeNet(t, nil, ErrNoBridge)
	AskFilter(in, false)
	b.Reset()
	WriteInfo(&b, in, false, false, false)
	if l := firstLine(b.String(), "rules"); l != "rules       no live data: not connected to the host; run vmchamp start there" {
		t.Errorf("without a bridge: %q\n%s", l, b.String())
	}
	// Not filtered: nothing asked.
	in = &Info{}
	setNetwork(in, "internet", "", "")
	asked := fakeNet(t, nil, nil)
	AskFilter(in, true)
	if len(*asked) != 0 || in.Filter != nil {
		t.Errorf("asked in internet: %v", *asked)
	}
}

func firstLine(s, prefix string) string {
	for _, l := range strings.Split(s, "\n") {
		if strings.HasPrefix(strings.TrimLeft(l, " "), prefix) {
			return strings.TrimLeft(l, " ")
		}
	}
	return ""
}

func TestWriteNetRules(t *testing.T) {
	r := *testRules
	r.Warnings = []string{"line 5: allow name/https: want a target", "the rules file has errors: netd keeps the last good version (from 15:04) until it reads"}
	var b bytes.Buffer
	WriteNetRules(&b, &r)
	want := `network rules · 4 · change them on the host: vmchamp filter
  1  allow name/https example.com:@https  HTTPS to example.com (name checked)
  2  allow ip/tcp github.com:@ssh         tcp to the addresses netd hands out for github.com on port 22 (no name check: whatever answers there)
  3  allow name/http @distro:@http        plain HTTP to the names of @distro (name checked)
  4  allow name/https @distro:@https      HTTPS to the names of @distro (name checked)
groups used
  @distro  names · vmchamp · deb.debian.org
which rule decides: vmchamp-info filter test <target>; refused lately: vmchamp-info filter blocked
warning: line 5: allow name/https: want a target
warning: the rules file has errors: netd keeps the last good version (from 15:04) until it reads
`
	if b.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", b.String(), want)
	}
	b.Reset()
	WriteNetRules(&b, &NetRules{Network: "internet"})
	if !strings.Contains(b.String(), "network rules · 0 ·") || !strings.Contains(b.String(), "none: nothing is reachable") ||
		!strings.HasSuffix(b.String(), "warning: network mode is internet; these rules apply only in mode filtered\n") {
		t.Errorf("no rules:\n%s", b.String())
	}
}

func TestWriteNetTest(t *testing.T) {
	var b bytes.Buffer
	WriteNetTest(&b, &NetTest{Target: "https://pypi.org", Query: "tcp to pypi.org:443, HTTPS (TLS server name pypi.org)", Answers: []NetAnswer{
		{NoDNS: true, Ask: "allow name/https pypi.org:@https", Group: "@pypi", AskGroup: "allow name/https @pypi:@https"},
	}}, false)
	want := `https://pypi.org: tcp to pypi.org:443, HTTPS (TLS server name pypi.org)
  denied: no rule allows it
    the machine DNS does not resolve that name either: no allow rule mentions it
    ask for: allow name/https pypi.org:@https (or the group @pypi: allow name/https @pypi:@https)
`
	if b.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", b.String(), want)
	}
	b.Reset()
	r := &NetRule{Num: 1, Text: "allow name/https example.com:@https", Words: "HTTPS to example.com (name checked)"}
	d := &NetRule{Num: 2, Text: "deny name/https *:@https", Words: "no HTTPS to any name (name checked)"}
	WriteNetTest(&b, &NetTest{Target: "example.com:8443", Query: "tcp to example.com:8443", Answers: []NetAnswer{
		{Carries: "as HTTPS (TLS server name example.com)", NetOutcome: NetOutcome{Allowed: true, Rule: r}},
		{Carries: "without a name (ssh, a database …)", NetOutcome: NetOutcome{Rule: d}, Ask: "allow ip/tcp example.com:8443", Above: 2},
	}}, false)
	want = `example.com:8443: tcp to example.com:8443, the answer depends on what it carries:
  as HTTPS (TLS server name example.com):
    allowed by rule 1: allow name/https example.com:@https · HTTPS to example.com (name checked)
  without a name (ssh, a database …):
    denied by rule 2: deny name/https *:@https · no HTTPS to any name (name checked)
      ask for: allow ip/tcp example.com:8443 (above rule 2, which denies it)
`
	if b.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", b.String(), want)
	}
	// The answer depends on the address; a name that is allowed; the host.
	b.Reset()
	WriteNetTest(&b, &NetTest{Target: "x.org", Query: "HTTPS to x.org:443", Answers: []NetAnswer{
		{ByAddress: []NetOutcome{{Allowed: true, Rule: r, Entry: "e"}, {}}, Ask: "allow name/https x.org:@https"}}}, false)
	WriteNetTest(&b, &NetTest{Target: "x.org", Query: "q", Answers: []NetAnswer{{NetOutcome: NetOutcome{Allowed: true, Rule: r}, Unless: "not if x"}}}, false)
	WriteNetTest(&b, &NetTest{Target: "10.0.0.1:22", Query: "q", Answers: []NetAnswer{{Refused: "an address of the host"}}}, false)
	want = `x.org: HTTPS to x.org:443
  depends on the address the name resolves to, which is not looked up:
    allowed by rule 1: allow name/https example.com:@https · HTTPS to example.com (name checked)
      by e
    denied at any other address: no rule allows it
    ask for: allow name/https x.org:@https
x.org: q
  allowed by rule 1: allow name/https example.com:@https · HTTPS to example.com (name checked)
    not if x
10.0.0.1:22: q
  denied: an address of the host
`
	if b.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", b.String(), want)
	}
}

func TestWriteNetBlocked(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	var b bytes.Buffer
	WriteNetBlocked(&b, &NetBlocked{Live: true, More: 3, Targets: []NetBlock{
		{Target: "pypi.org:443", Kinds: []string{"dns", "tcp"}, Count: 4, Last: now.Add(-2 * time.Minute), Ask: "allow name/https pypi.org:@https", Group: "@pypi", AskGroup: "allow name/https @pypi:@https"},
		{Target: "example.com:443", Kinds: []string{"dns"}, Count: 1, Last: now.Add(-time.Hour), Ask: "allow name/https example.com:@https", AllowedBy: &NetRule{Num: 1, Text: "allow name/https example.com:@https"}},
	}}, now, false)
	s := b.String()
	for _, w := range []string{
		"blocked lately · live",
		"target",
		"pypi.org:443 (in @pypi)",
		"allow name/https pypi.org:@https or allow name/https @pypi:@https",
		"already allowed (rule 1: allow name/https example.com:@https)",
		"… 3 more",
		"ask the user for the rule you need",
	} {
		if !strings.Contains(s, w) {
			t.Errorf("no %q in:\n%s", w, s)
		}
	}
	b.Reset()
	WriteNetBlocked(&b, &NetBlocked{}, now, false)
	if !strings.Contains(b.String(), "from the record saved on the host") || !strings.Contains(b.String(), "nothing blocked yet") {
		t.Errorf("empty:\n%s", b.String())
	}
}

// vmchamp-info filter's subcommands, what they ask and their exit codes.
func TestInfoFilter(t *testing.T) {
	allowed := &NetTest{Target: "example.com", Query: "q", Allowed: true, Answers: []NetAnswer{{NetOutcome: NetOutcome{Allowed: true, Rule: &NetRule{Num: 1, Text: "allow name/https example.com:@https"}}}}}
	for _, c := range []struct {
		args   []string
		view   any
		err    error
		code   int
		asked  string
		out    string
		errOut string
	}{
		{nil, testRules, nil, 0, "rules", "network rules · 4 ·", ""},
		{[]string{"--json"}, testRules, nil, 0, "rules", `"num": 4`, ""},
		{[]string{"test", "example.com"}, allowed, nil, 0, "test tcp example.com", "allowed by rule 1", ""},
		{[]string{"test", "--udp", "10.0.0.1:53"}, &NetTest{Answers: []NetAnswer{{}}}, nil, 1, "test udp 10.0.0.1:53", "denied", ""},
		{[]string{"test", "x.org"}, &NetTest{Depends: true, Answers: []NetAnswer{{ByAddress: []NetOutcome{{Allowed: true, Rule: &NetRule{Num: 1}}, {}}}}}, nil, 2, "test tcp x.org", "depends on the address", ""},
		{[]string{"test", "--json", "x.org"}, &NetTest{Answers: []NetAnswer{{}}}, nil, 1, "test tcp x.org", `"allowed": false`, ""},
		{[]string{"test", "x.org"}, nil, errors.New("x.org: not a URL"), 2, "test tcp x.org", "", "not a URL"},
		{[]string{"test"}, nil, nil, 2, "", "", "error: filter test wants one target, as in: vmchamp-info filter test https://pypi.org\n  vmchamp-info filter --help\n"},
		{[]string{"test", "a b"}, nil, nil, 2, "", "", "printable ASCII"},
		{[]string{"blocked"}, &NetBlocked{Live: true}, nil, 0, "blocked", "nothing blocked yet", ""},
		{[]string{"blocked"}, nil, ErrNoBridge, 2, "blocked", "", "error: no live data: not connected to the host"},
		{[]string{"rules"}, nil, nil, 2, "", "", "error: rules: unknown view; want test, blocked or ask\n  vmchamp-info filter --help\n"},
		{[]string{"--udp"}, nil, nil, 2, "", "", "error: --udp works only with filter test\n  vmchamp-info filter --help\n"},
		{[]string{"--help"}, nil, nil, 0, "", "usage: vmchamp-info filter", ""},
		{[]string{"--bogus"}, nil, nil, 2, "", "", "error: unknown option --bogus\n  vmchamp-info filter --help\n"},
	} {
		what := ""
		if len(c.args) > 0 && (c.args[0] == "test" || c.args[0] == "blocked") {
			what = c.args[0]
		} else {
			what = bridge.NetRules
		}
		asked := fakeNet(t, map[string]any{what: c.view}, c.err)
		var out, eout bytes.Buffer
		code := InfoFilter(&out, &eout, c.args)
		if code != c.code || !strings.Contains(out.String(), c.out) || !strings.Contains(eout.String(), c.errOut) || strings.Join(*asked, ",") != c.asked {
			t.Errorf("%q: exit %d, asked %q\n%s%s", c.args, code, *asked, out.String(), eout.String())
		}
	}
}
