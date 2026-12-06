package main

import (
	"context"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// writeGlobalGroups writes the global groups file (of the isolated
// home).
func writeGlobalGroups(t *testing.T, text string) {
	t.Helper()
	gf, _ := project.GroupsFile()
	os.MkdirAll(filepath.Dir(gf), 0o700)
	if err := os.WriteFile(gf, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A global group: filter groups show says what it holds and which of
// the project's rules use it; the list without a terminal names its
// origin.
func TestFilterGroupsShowList(t *testing.T) {
	p := isolatedProject(t)
	path, _ := p.RulesFile()
	os.MkdirAll(filepath.Dir(path), 0o700)
	writeGlobalGroups(t, "group @office\n  include 10.10.0.0/16\n  include 10.20.0.0/16\n  exclude 10.10.5.0/24\n")
	os.WriteFile(path, []byte("allow ip/tcp @office:@allports\n"), 0o600)
	var out strings.Builder
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(groupsShow(context.Background(), p, &out, "@office", false))
	for _, s := range []string{"@office · addresses · global\n", "  exclude 10.10.5.0/24\n", "holds: 10.10.0.0/16, 10.20.0.0/16 without 10.10.5.0/24 = 9 networks", "used by rule 1: allow ip/tcp @office:@allports"} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("show lacks %q:\n%s", s, out.String())
		}
	}
	out.Reset()
	must(groupsShow(context.Background(), p, &out, "@office", true))
	if !strings.Contains(out.String(), "holds 9 networks:\n    10.10.0.0/22\n    10.10.4.0/24\n    10.10.6.0/23\n") {
		t.Errorf("show --verbose:\n%s", out.String())
	}
	out.Reset()
	must(groupsList(&out))
	if !strings.Contains(out.String(), "@office       addresses            global") || !strings.Contains(out.String(), "\n  vmchamp filter groups show @name\n") {
		t.Errorf("list:\n%s", out.String())
	}
}

// The global groups file: a project's rules use its groups; filter
// groups lists them (and the others) without a project.
func TestFilterGroupsGlobal(t *testing.T) {
	p := isolatedProject(t)
	gf, _ := project.GroupsFile()
	os.MkdirAll(filepath.Dir(gf), 0o700)
	os.WriteFile(gf, []byte(globalGroupsHead+"\ngroup @corp\n  include corp.example.com\n"), 0o600)
	var out strings.Builder
	if err := rulesAdd(p, &out, "allow name/https @corp:@https", "", 0, false); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := groupsShow(context.Background(), p, &out, "@corp", false); err != nil || !strings.Contains(out.String(), "@corp · names · global") {
		t.Errorf("show: %v\n%s", err, out.String())
	}
	out.Reset()
	if err := groupsList(&out); err != nil || !strings.Contains(out.String(), "@corp ") || !strings.Contains(out.String(), " corp.example.com") || strings.Contains(out.String(), "@distro") || !strings.Contains(out.String(), "@https") || strings.Contains(out.String(), "no groups of yours") {
		t.Errorf("list: %v\n%s", err, out.String())
	}
	os.Remove(gf)
	out.Reset()
	if err := groupsList(&out); err != nil || !strings.Contains(out.String(), "hint: no groups of yours yet: in a terminal this makes one\n  vmchamp filter groups\n") {
		t.Errorf("list, none: %v\n%s", err, out.String())
	}
}

// A directory that is no vmchamp project (no settings) is refused
// where a project is needed (filter groups show).
func TestFilterGroupsNoProject(t *testing.T) {
	p := isolatedProject(t)
	err := isProject(p)
	if err == nil || !strings.Contains(err.Error(), "project has no settings yet: vmchamp setup "+p.Dir) {
		t.Errorf("no project: %v", err)
	}
	set, _ := p.SettingsFile()
	os.MkdirAll(filepath.Dir(set), 0o700)
	os.WriteFile(set, []byte("backend=docker\n"), 0o600)
	if err := isProject(p); err != nil {
		t.Errorf("a project: %v", err)
	}
}

// A global group with the name of one of vmchamp's hides it: the rules
// use it, and filter, filter groups (list, show), filter test and
// status say so.
func TestFilterGroupsHidden(t *testing.T) {
	p := isolatedProject(t)
	gf, _ := project.GroupsFile()
	os.MkdirAll(filepath.Dir(gf), 0o755)
	os.WriteFile(gf, []byte("group @quay\n  include q.example\n"), 0o600)
	var out strings.Builder
	if err := rulesAdd(p, &out, "allow name/https @quay:@https", "", 0, false); err != nil {
		t.Fatal(err)
	}
	const info = "@quay: yours (the global groups) hides vmchamp's @quay; rename yours to use vmchamp's"
	if !strings.Contains(out.String(), info) {
		t.Errorf("add:\n%s", out.String())
	}
	_, _, rs, errs, err := projectRules(p)
	if err != nil || errs != nil || !rs.Resolves("q.example") || rs.Resolves("quay.io") {
		t.Fatalf("rules: %v %v", err, errs)
	}
	out.Reset()
	if err := groupsList(&out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "@quay         names                global") || !strings.Contains(out.String(), "vmchamp, hidden") ||
		!strings.Contains(out.String(), info) {
		t.Errorf("list:\n%s", out.String())
	}
	out.Reset()
	if err := groupsShow(context.Background(), p, &out, "@quay", false); err != nil ||
		!strings.Contains(out.String(), "@quay · names · global") || !strings.Contains(out.String(), info) ||
		!strings.Contains(out.String(), "vmchamp's @quay (hidden): quay.io, cdn.quay.io") {
		t.Errorf("show: %v\n%s", err, out.String())
	}
	out.Reset()
	rulesInfo(rs, &out, 0, false)
	if !strings.Contains(out.String(), info) {
		t.Errorf("filter:\n%s", out.String())
	}
	out.Reset()
	if _, err := filterTest(context.Background(), p, &out, "q.example", egress.Query{Proto: "tcp", Name: "q.example", Port: 443, Carries: egress.WhatTLS}); err != nil ||
		!strings.Contains(out.String(), info) {
		t.Errorf("filter test: %v\n%s", err, out.String())
	}
	_, items := rulesStatus(readRules(p), "")
	if !slices.ContainsFunc(items, func(i check.Item) bool { return i.Status == check.Warn && i.Detail == info }) {
		t.Errorf("status %+v", items)
	}
}

// filter test reads URLs, host:port, names and addresses.
func TestTestQuery(t *testing.T) {
	cases := []struct {
		in   string
		udp  bool
		want egress.Query
		err  string
	}{
		{"https://pypi.org/simple", false, egress.Query{Proto: "tcp", Name: "pypi.org", Port: 443, Carries: egress.WhatTLS}, ""},
		{"http://deb.debian.org/debian", false, egress.Query{Proto: "tcp", Name: "deb.debian.org", Port: 80, Carries: egress.WhatHTTP}, ""},
		{"https://x.example.com:8443/", false, egress.Query{Proto: "tcp", Name: "x.example.com", Port: 8443, Carries: egress.WhatTLS}, ""},
		{"github.com:22", false, egress.Query{Proto: "tcp", Name: "github.com", Port: 22}, ""},
		{"GitHub.com", false, egress.Query{Proto: "tcp", Name: "github.com", Port: 443, Carries: egress.WhatTLS}, ""},
		{"1.2.3.4:5432", false, egress.Query{Proto: "tcp", Addr: netip.MustParseAddr("1.2.3.4"), Port: 5432}, ""},
		{"host:5432", false, egress.Query{Proto: "tcp", Addr: netip.MustParseAddr("127.0.0.1"), Port: 5432}, ""},
		{"8.8.8.8:53", true, egress.Query{Proto: "udp", Addr: netip.MustParseAddr("8.8.8.8"), Port: 53}, ""},
		{"x.org", true, egress.Query{}, "which port"},
		{"ftp://x.org", false, egress.Query{}, "https or http"},
		{"x.org:99999", false, egress.Query{}, "1 to 65535"},
		{"localhost:80", false, egress.Query{}, "not a URL"},
	}
	for _, c := range cases {
		q, err := testQuery(c.in, c.udp)
		switch {
		case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)):
			t.Errorf("%s: %v, want %q", c.in, err, c.err)
		case c.err == "" && (err != nil || q != c.want):
			t.Errorf("%s: %+v %v, want %+v", c.in, q, err, c.want)
		}
	}
}

// filter test names the deciding rule, the group entry, the exclude
// that kept a rule from it, and a suggestion with the group.
func TestFilterTest(t *testing.T) {
	p := isolatedProject(t)
	path, _ := p.RulesFile()
	os.MkdirAll(filepath.Dir(path), 0o755)
	writeGlobalGroups(t, "group @office\n  include 10.10.0.0/16\n  exclude 10.10.5.0/24\n")
	os.WriteFile(path, []byte("allow ip/tcp @office:@allports\nallow name/http @debian:@http\nallow ip/tcp github.com:@ssh\nallow name/https httpbin.org:8443\n"), 0o600)
	run := func(arg string, allow bool, want ...string) {
		t.Helper()
		q, err := testQuery(arg, false)
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		allowed, err := filterTest(context.Background(), p, &out, arg, q)
		if err != nil {
			t.Fatal(err)
		}
		// allowed (exit 0) if any answer shown allows it, else exit 1.
		if allowed != allow {
			t.Errorf("%s: allowed %t, want %t:\n%s", arg, allowed, allow, out.String())
		}
		for _, w := range want {
			if !strings.Contains(out.String(), w) {
				t.Errorf("%s: lacks %q:\n%s", arg, w, out.String())
			}
		}
	}
	run("10.10.6.1:22", true, "allowed by rule 1 (line 1): allow ip/tcp @office:@allports", "by @office's entry 10.10.0.0/16")
	run("10.10.5.1:22", false, "rule 1 (allow ip/tcp @office:@allports) would take it by @office's entry 10.10.0.0/16, but exclude 10.10.5.0/24 takes it out",
		"denied: no rule allows it", "vmchamp filter add allow ip/tcp 10.10.5.1/32:@ssh")
	run("http://deb.debian.org/x", true, "allowed by rule 2", "by @debian's entry deb.debian.org")
	run("https://deb.debian.org", false, "denied", "vmchamp filter add allow name/https deb.debian.org:@https", "deb.debian.org is in @debian: vmchamp filter add allow name/https @debian:@https")
	run("github.com:22", true, "allowed by rule 3", "the addresses netd hands out for github.com")
	run("httpbin.org:9999", false, "denied: no rule allows it")
	run("httpbin.org:8443", true, "the answer depends on what it carries", "  as HTTPS (TLS server name httpbin.org):\n    allowed by rule 4", "  without a name (ssh, a database …):\n    denied: no rule allows it")
}

// The blocked record names the group a host is in, with its rule.
func TestBlockedGroups(t *testing.T) {
	rs, _ := egress.Parse(nil, testSources)
	ts := groupsOfTargets(rs, []blocks.Target{
		{Target: "deb.debian.org", Allow: "allow name/https deb.debian.org:@https"},
		{Target: "api.anthropic.com", Allow: "allow name/https api.anthropic.com:@https"},
		{Target: "1.2.3.4:22", Allow: "allow ip/tcp 1.2.3.4/32:@ssh"},
		{Target: "pypi.org", Allow: "allow name/https pypi.org:@https"},
		{Target: "example.org", Allow: "allow name/https example.org:@https"},
	})
	want := [][2]string{{"", ""}, {"@claude-code", "allow name/https @claude-code:@https"}, {"", ""}, {"@pypi", "allow name/https @pypi:@https"}, {"", ""}}
	for i, w := range want {
		if ts[i].Group != w[0] || ts[i].GroupAllow != w[1] {
			t.Errorf("%s: %q %q, want %q", ts[i].Target, ts[i].Group, ts[i].GroupAllow, w)
		}
	}
	rs, _ = egress.Parse(nil, []egress.GroupSource{egress.Shipped(distroGroups(), "debian")})
	if g, alt := groupSuggestion(rs, "deb.debian.org", "allow name/http deb.debian.org:@http"); g != "@debian" || alt != "allow name/http @debian:@http" {
		t.Errorf("debian: %s %s", g, alt)
	}
}

// What filter completes, by the words typed.
func TestFilterComplete(t *testing.T) {
	p := isolatedProject(t)
	t.Chdir(p.Dir)
	path, _ := p.RulesFile()
	os.MkdirAll(filepath.Dir(path), 0o755)
	writeGlobalGroups(t, "group @office\n  include 10.10.0.0/16\n")
	os.WriteFile(path, []byte("allow ip/tcp @office:@allports\n"), 0o600)
	comp := func(words ...string) []string {
		var b strings.Builder
		filterComplete(context.Background(), &b, words)
		var ws []string
		for l := range strings.Lines(b.String()) {
			w, _, _ := strings.Cut(l, "\t")
			ws = append(ws, w)
		}
		return ws
	}
	has := func(got []string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !slices.Contains(got, w) {
				t.Errorf("no %s in %q", w, got)
			}
		}
	}
	has(comp(""), "add", "groups", "test")
	has(comp("add", ""), "allow", "deny")
	has(comp("add", "allow", ""), "ip/tcp", "name/https")
	has(comp("add", "allow", "name/https", ""), "@debian:", "*:")
	if got := comp("add", "allow", "name/https", "@"); slices.Contains(got, "@office:") || slices.Contains(got, "@https:") {
		t.Errorf("name/https offers an address or port group: %q", got)
	}
	has(comp("add", "allow", "ip/tcp", "@o"), "@office:")
	has(comp("add", "allow", "ip/tcp", "x.org:@s"), "x.org:@ssh")
	has(comp("rm", ""), "1")
	// rm: the numbers only, not the rule's words, nothing after one.
	for _, words := range [][]string{{"rm", ""}, {"rm", "allow", ""}, {"rm", "1", ""}, {"rm", "t1", ""}} {
		if got := comp(words...); slices.Contains(got, "allow") || slices.Contains(got, "ip/tcp") || len(words) > 2 && len(got) > 0 {
			t.Errorf("filter %q: %q", words, got)
		}
	}
	has(comp("groups", ""), "show")
	for _, gone := range []string{"add", "rm", "edit"} {
		if slices.Contains(comp("groups", ""), gone) || slices.Contains(comp(""), gone) && gone == "edit" {
			t.Errorf("filter groups %s offered", gone)
		}
	}
	has(comp("groups", "show", "@"), "@office", "@internet")
	if got := comp("groups", "--"); slices.Contains(got, "--global") || slices.Contains(got, "--verbose") {
		t.Errorf("filter groups offers %q", got)
	}
	if got := comp("groups", ""); slices.Contains(got, "plain") {
		t.Errorf("filter groups offers a machine: %q", got)
	}
	has(comp("test", "--"), "--udp")
	has(comp("blocked", "--kind", ""), "dns", "tcp")
}

// The scripts hand the words to vmchamp internal complete and take its
// candidates whole: bash after a :, a target's : without a space.
func TestDynamicCompletionShells(t *testing.T) {
	dir := t.TempDir()
	old := compExe
	t.Cleanup(func() { compExe = old })
	compExe = filepath.Join(dir, "vmchamp")
	// Prints its words, then candidates for the last one.
	os.WriteFile(compExe, []byte("#!/bin/sh\n[ \"$1 $2 $3\" = 'internal complete filter' ] || exit 1\nshift 3\necho \"$*\" >>"+dir+"/words\nprintf 'x.org:@ssh\\tssh\\n@debian:\\tmirrors\\n'\n"), 0o755)
	cmds := []compCommand{{name: "filter", summary: "rules", dynamic: "internal complete filter"}}
	var b strings.Builder
	if err := bashCompletion(&b, cmds); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("bash", "--norc", "--noprofile", "-c", b.String()+`
COMP_LINE='vmchamp filter add allow ip/tcp x.org:@s'; COMP_POINT=${#COMP_LINE}
COMP_WORDS=(vmchamp filter add allow ip/tcp x.org : @s); COMP_CWORD=7
_vmchamp; printf '[%s]' "${COMPREPLY[@]}"`).CombinedOutput()
	if err != nil || string(out) != "[@ssh      (ssh)][@debian:  (mirrors)]" {
		t.Errorf("bash: %v %q", err, out)
	}
	words, _ := os.ReadFile(filepath.Join(dir, "words"))
	if string(words) != "add allow ip/tcp x.org:@s\n" {
		t.Errorf("bash gave %q", words)
	}
	if fish, err := exec.LookPath("fish"); err == nil {
		b.Reset()
		fishCompletion(&b, cmds)
		script := filepath.Join(dir, "v.fish")
		os.WriteFile(script, []byte(b.String()), 0o644)
		out, err := exec.Command(fish, "--no-config", "-c", "source $argv[1]; complete -C $argv[2]", script, "vmchamp filter add allow ip/tcp x.org:@s").CombinedOutput()
		if err != nil || !strings.Contains(string(out), "x.org:@ssh\tssh") {
			t.Errorf("fish: %v %q", err, out)
		}
	}
	b.Reset()
	zshCompletion(&b, cmds)
	if !strings.Contains(b.String(), "_vmchamp_dynamic "+dynamicCommand("internal complete filter")+" && ret=0") {
		t.Errorf("zsh:\n%s", b.String())
	}
}

// vmchamp filter groups without a terminal lists the groups in a
// directory that is no vmchamp project too; show fails there (exit 1);
// --global is gone.
func TestFilterGroupsCLI(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "plain")
	os.Mkdir(dir, 0o755)
	gf := filepath.Join(home, ".config", "vmchamp", "groups")
	os.MkdirAll(filepath.Dir(gf), 0o700)
	os.WriteFile(gf, []byte("group @corp\n  include corp.example.com\n"), 0o600)
	run := func(args ...string) (string, int) {
		cmd := exec.Command(os.Args[0], args...)
		cmd.Env = append(os.Environ(), "VMCHAMP_TEST_MAIN=1", "HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
			"XDG_CACHE_HOME="+filepath.Join(home, ".cache"), "XDG_DATA_HOME="+filepath.Join(home, ".local", "share"), "VMCHAMP_DIR=")
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		code := 0
		if e, ok := err.(*exec.ExitError); ok {
			code = e.ExitCode()
		}
		return string(out), code
	}
	if out, code := run("filter", "groups"); code != 0 || !strings.Contains(out, "@corp") || !strings.Contains(out, "@https") {
		t.Errorf("filter groups outside a project: exit %d\n%s", code, out)
	}
	if out, code := run("filter", "groups", "show", "@corp"); code != 1 || !strings.Contains(out, "error: plain has no settings yet\n  vmchamp setup\n") {
		t.Errorf("filter groups show outside a project: exit %d\n%s", code, out)
	}
	for _, args := range [][]string{{"filter", "groups", "--global"}, {"filter", "groups", "@corp"}, {"filter", "edit"}, {"filter", "groups", "add", "@x", "1.2.3.4/32"}, {"filter", "groups", "rm", "@x"}, {"filter", "groups", "edit"}} {
		if _, code := run(args...); code == 0 {
			t.Errorf("vmchamp %q works still", args)
		}
	}
}
