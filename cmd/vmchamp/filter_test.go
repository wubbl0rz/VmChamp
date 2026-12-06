package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// The first argument names the machine unless it starts a rule or is a
// rule's number.
func TestFilterTarget(t *testing.T) {
	cases := []struct {
		sub  string
		args []string
		tgt  string
		rest []string
	}{
		{"", nil, "", nil},
		{"", []string{"app"}, "app", []string{}},
		{"add", []string{"allow", "tcp", "github.com:22"}, "", []string{"allow", "tcp", "github.com:22"}},
		{"add", []string{"Deny", "x.com"}, "", []string{"Deny", "x.com"}},
		{"add", []string{"app", "allow", "x.com"}, "app", []string{"allow", "x.com"}},
		// Quoted, as the features' suggestions print it.
		{"add", []string{"allow name/https @mise:@https  # mise"}, "", []string{"allow name/https @mise:@https  # mise"}},
		{"add", []string{"app", "allow name/https x.com:@https"}, "app", []string{"allow name/https x.com:@https"}},
		{"rm", []string{"3"}, "", []string{"3"}},
		{"rm", []string{"app", "3"}, "app", []string{"3"}},
		{"rm", []string{"allow", "x.com"}, "", []string{"allow", "x.com"}},
		{"rm", []string{"app", "allow", "x.com"}, "app", []string{"allow", "x.com"}},
		{"rm", []string{"app"}, "", []string{"app"}},
	}
	for _, c := range cases {
		tgt, rest := filterTarget(c.sub, c.args)
		if tgt != c.tgt || !slices.Equal(rest, c.rest) {
			t.Errorf("filterTarget(%q, %q) = %q, %q; want %q, %q", c.sub, c.args, tgt, rest, c.tgt, c.rest)
		}
	}
}

// add's options go anywhere among the words, -- ends them.
func TestFilterFlagsInterspersed(t *testing.T) {
	fl, o := filterFlags()
	top, at := o.top, o.at
	pos := parseInterspersed(fl, []string{"app", "--top", "allow", "--at", "2", "x.com"})
	if !slices.Equal(pos, []string{"app", "allow", "x.com"}) || !*top || *at != 2 {
		t.Errorf("pos %q top %v at %d", pos, *top, *at)
	}
	fl, o = filterFlags()
	top = o.top
	if pos := parseInterspersed(fl, []string{"allow", "--", "--top"}); !slices.Equal(pos, []string{"allow", "--top"}) || *top {
		t.Errorf("after --: %q top %v", pos, *top)
	}
}

// testSources are the groups rules of a test may use: vmchamp's.
var testSources = []egress.GroupSource{egress.Shipped(nil, "")}

const rulesFile = `# head
allow name/https a.com:443   # first

# about b
allow name/https b.com:443
deny name/https c.com:443`

// addRule puts the rule last, or before rule N, every other line kept.
func TestAddRule(t *testing.T) {
	cases := []struct {
		at   int
		want string
	}{
		{0, rulesFile + "\nallow name/https n.com:443\n"},
		{4, rulesFile + "\nallow name/https n.com:443\n"},
		{1, "# head\nallow name/https n.com:443\nallow name/https a.com:443   # first\n\n# about b\nallow name/https b.com:443\ndeny name/https c.com:443"},
		{3, "# head\nallow name/https a.com:443   # first\n\n# about b\nallow name/https b.com:443\nallow name/https n.com:443\ndeny name/https c.com:443"},
	}
	for _, c := range cases {
		got, err := addRule([]byte(rulesFile), "allow name/https n.com:443", c.at, testSources)
		if err != nil || string(got) != c.want {
			t.Errorf("at %d: %v\n%s\nwant\n%s", c.at, err, got, c.want)
		}
	}
	if _, err := addRule([]byte(rulesFile), "allow name/https n.com:443", 5, testSources); err == nil || !strings.Contains(err.Error(), "at most 4") {
		t.Errorf("at 5: %v", err)
	}
	if got, _ := addRule(nil, "allow name/https n.com:443", 1, testSources); string(got) != "allow name/https n.com:443\n" {
		t.Errorf("into nothing: %q", got)
	}
}

func TestRemoveRules(t *testing.T) {
	got := string(removeRules([]byte(rulesFile), []int{1, 3}, testSources))
	if want := "# head\n\n# about b\nallow name/https b.com:443"; got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// NETD-9: an allow of a wildcard name says, in one line, that the
// machine can send data to the domain's name servers; other rules do
// not. Timed ones (--for) too.
func TestRulesAddWildcardHint(t *testing.T) {
	p := isolatedProject(t)
	const hint = "*.example.org lets the machine send data to example.org's name servers through DNS lookups"
	for _, c := range []struct {
		rule string
		want bool
	}{
		{"allow name/https *.example.org:@https", true},
		{"allow name/https example.org:@https", false},
		{"deny name/http *.example.org:@http", false},
		{"allow name/https *:@https", false},
	} {
		var out strings.Builder
		if err := rulesAdd(p, &out, c.rule, "", 0, false); err != nil {
			t.Fatal(err)
		}
		if got := strings.Count(out.String(), hint); got != map[bool]int{true: 1, false: 0}[c.want] {
			t.Errorf("%s: hint %d times:\n%s", c.rule, got, out.String())
		}
	}
	var out strings.Builder
	if err := timedAdd(p, &out, "allow name/http *.example.org:@http", 10*time.Minute, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), hint) {
		t.Errorf("timed:\n%s", out.String())
	}
}

// add writes the file (the template first), keeps comments, refuses a
// bad rule and one there already, warns of a rule that never matches;
// rm takes a number or the text; list numbers the rules.
func TestRulesAddRmList(t *testing.T) {
	p := isolatedProject(t)
	path, _ := p.RulesFile()
	var out strings.Builder
	if err := rulesAdd(p, &out, "allow name/https GitHub.com:@https", "code", 0, false); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(b), rulesTemplate(p)) || !strings.HasSuffix(string(b), "\nallow name/https github.com:@https  # code\n") {
		t.Fatalf("file:\n%s", b)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	if !strings.Contains(out.String(), "added rule 1: allow name/https github.com:@https") || !strings.Contains(out.String(), "only in network mode filtered") {
		t.Errorf("output:\n%s", out.String())
	}

	if err := rulesAdd(p, &out, "allow bad host!", "", 0, false); err == nil || !strings.Contains(err.Error(), "allow bad host!: ") {
		t.Errorf("bad rule: %v", err)
	}
	if err := rulesAdd(p, &out, "allow name/https github.com:@https", "", 0, false); err == nil || !strings.Contains(err.Error(), "there already: rule 1") {
		t.Errorf("twice: %v", err)
	}

	out.Reset()
	if err := rulesAdd(p, &out, "allow ip/tcp @internet:@allports", "", 0, false); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := rulesAdd(p, &out, "deny name/https ads.example.com:@https", "", 0, false); err != nil {
		t.Fatal(err)
	}
	if o := out.String(); !strings.Contains(o, "rule 3 (deny name/https ads.example.com:@https) never matches: rule 2 (allow ip/tcp @internet:@allports) above") ||
		!strings.Contains(o, "hint: put it above rule 2\n  vmchamp filter rm 3 && vmchamp filter add --at 2 deny name/https ads.example.com:@https\n") {
		t.Errorf("never matches:\n%s", o)
	}
	out.Reset()
	if err := rulesAdd(p, &out, "allow ip/udp 8.8.8.8/32:@dns", "", 1, false); err != nil {
		t.Fatal(err)
	}
	if o := out.String(); !strings.Contains(o, "added rule 1: allow ip/udp 8.8.8.8/32:@dns") || !strings.Contains(o, "outside resolver") {
		t.Errorf("at 1:\n%s", o)
	}
	// Now: 8.8.8.8, github.com, any, ads.example.com.

	out.Reset()
	if err := rulesList(context.Background(), p, &out, false); err != nil {
		t.Fatal(err)
	}
	o := out.String()
	for _, s := range []string{
		"  1  allow ip/udp 8.8.8.8/32:@dns            udp to 8.8.8.8 on port 53\n",
		"  2  allow name/https github.com:@https      HTTPS to github.com (name checked)  # code\n",
		"  3  allow ip/tcp @internet:@allports        tcp to the internet (@internet) on any port\n",
		"  4  deny name/https ads.example.com:@https  no HTTPS to ads.example.com (name checked)\n",
		// The problems after a blank line.
		"  groups used: @internet (vmchamp)\n\nwarning: rule 4 (deny name/https ads.example.com:@https) never matches", "outside resolver",
	} {
		if !strings.Contains(o, s) {
			t.Errorf("list lacks %q:\n%s", s, o)
		}
	}
	if strings.Contains(o, "One rule per line") {
		t.Errorf("list shows comment lines:\n%s", o)
	}

	out.Reset()
	if err := rulesRm(p, &out, "4"); err != nil || !strings.Contains(out.String(), "removed rule 4: deny name/https ads.example.com:@https") {
		t.Errorf("rm 4: %v\n%s", err, out.String())
	}
	if err := rulesRm(p, &out, "IP/UDP 8.8.8.8/32:@dns"); err == nil {
		t.Error("rm of a rule not there (no allow)")
	}
	out.Reset()
	if err := rulesRm(p, &out, "allow  IP/UDP 8.8.8.8/32:@dns"); err != nil || !strings.Contains(out.String(), "removed rule 1: allow ip/udp 8.8.8.8/32:@dns") {
		t.Errorf("rm by text: %v\n%s", err, out.String())
	}
	if err := rulesRm(p, &out, "3"); err == nil || !strings.Contains(err.Error(), "no rule 3: there are 2") {
		t.Errorf("rm 3: %v", err)
	}
	b, _ = os.ReadFile(path)
	if want := rulesTemplate(p) + "allow name/https github.com:@https  # code\nallow ip/tcp @internet:@allports\n"; string(b) != want {
		t.Errorf("file after rm:\n%s", b)
	}
	if m, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".*")); len(m) > 0 {
		t.Errorf("temp files left: %q", m)
	}
}

// An empty list says there are no rules; a file that is a symlink
// stays one.
func TestRulesListEmptySymlink(t *testing.T) {
	p := isolatedProject(t)
	var out strings.Builder
	if err := rulesList(context.Background(), p, &out, false); err != nil || !strings.Contains(out.String(), "\n\nhint: no rules yet") {
		t.Errorf("%v\n%s", err, out.String())
	}
	path, _ := p.RulesFile()
	real := filepath.Join(t.TempDir(), "real.rules")
	os.WriteFile(real, []byte("allow name/https a.com:443\n"), 0o600)
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.Symlink(real, path); err != nil {
		t.Fatal(err)
	}
	if err := rulesAdd(p, &out, "allow name/https b.com:443", "", 0, false); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(path); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("not a symlink any more: %v", err)
	}
	if b, _ := os.ReadFile(real); string(b) != "allow name/https a.com:443\nallow name/https b.com:443\n" {
		t.Errorf("real file: %q", b)
	}
}

// A rule taking several shared hosts: one hint line; --verbose adds a
// line per host (add and list), not for a rule taking one.
func TestRulesSharedVerbose(t *testing.T) {
	p := isolatedProject(t)
	var out strings.Builder
	if err := rulesAdd(p, &out, "allow name/https @github:@https", "", 0, false); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "rule 1 (allow name/https @github:@https) opens 6 shared hosts: anyone's GitHub repos") || strings.Contains(s, "      github.com") {
		t.Errorf("output:\n%s", s)
	}
	out.Reset()
	if err := rulesAdd(p, &out, "allow ip/tcp github.com:@ssh", "", 0, true); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "rule 2 (allow ip/tcp github.com:@ssh) takes github.com, a shared host") || strings.Contains(s, "      github.com") {
		t.Errorf("output:\n%s", s)
	}
	out.Reset()
	if err := rulesList(context.Background(), p, &out, true); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "\n      github.com                            anyone's repositories; pushes with the machine's ssh key or token (also to someone else's)\n") ||
		!strings.Contains(s, "\n      objects.githubusercontent.com         anyone's older release files, LFS\n") {
		t.Errorf("output:\n%s", s)
	}
}

// The rules file's and the global groups file's errors: each a warning
// with the command that fixes it on the next line.
func TestWarnRuleErrorsFix(t *testing.T) {
	defer func(f func(context.Context, *project.Project) map[string]time.Time) { netdFiles = f }(netdFiles)
	netdFiles = func(context.Context, *project.Project) map[string]time.Time { return nil }
	errs := []error{
		&egress.LineError{Line: 1, Msg: egress.ErrGroupInRules.Error(), Err: egress.ErrGroupInRules},
		&egress.LineError{Line: 3, Text: "x!", Msg: "bad"},
		&egress.GroupsFileError{What: "the global groups (g)", Errs: []error{errors.New("line 2: y")}},
	}
	var out strings.Builder
	warnRuleErrors(context.Background(), isolatedProject(t), &out, errs, "vmchamp filter")
	if !strings.HasPrefix(out.String(), "error: rules file line 1: groups go in the global groups file\n  vmchamp filter groups\nwarning: line 3: x!: bad\n") {
		t.Errorf("a group block in the rules file:\n%s", out.String())
	}
	for _, want := range []string{
		"\nwarning: the rules file has errors: no machine runs in filtered: one started now denies everything until it reads (netd keeps no last good version over a restart)\n  vmchamp filter\n",
		"\nwarning: the global groups file has errors: no machine of this project runs in filtered: one started now counts its groups as broken until it reads (netd keeps no last good version over a restart)\n  vmchamp filter groups\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("lacks %q:\n%s", want, out.String())
		}
	}
}

// A rule taking shared hosts its line does not name: the command that
// lists them as the fix, without --verbose; with it, a line per host.
func TestSharedHostHintFix(t *testing.T) {
	long := strings.Repeat("anyone's files ", 8)
	s := egress.SharedHost{Rule: egress.Rule{Num: 2, Text: "allow name/https @x:@https"}, Hosts: []egress.SharedTake{
		{Host: "a.example", What: "a " + long, Sum: "a " + long},
		{Host: "b.example", What: "b " + long, Sum: "b " + long},
	}}
	if !s.Unnamed() {
		t.Fatalf("named: %s", s)
	}
	var out strings.Builder
	sharedHostHint(&out, s, false)
	if want := "hint: rule 2 (allow name/https @x:@https) opens 2 shared hosts; fine if you mean it\n  vmchamp filter --verbose · shows them\n"; out.String() != want {
		t.Errorf("%q, want %q", out.String(), want)
	}
	out.Reset()
	sharedHostHint(&out, s, true)
	if o := out.String(); !strings.HasPrefix(o, "hint: rule 2 (allow name/https @x:@https) opens 2 shared hosts; fine if you mean it\n      a.example  a anyone's") || strings.Contains(o, "--verbose") {
		t.Errorf("verbose:\n%s", o)
	}
}
