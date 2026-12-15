package egress

import (
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// What vmchamp filter says beside the errors: redundant and identical
// rules, entries twice, no resolver warning for @host.
func TestAnalyzeMore(t *testing.T) {
	rs, errs := parseG([]byte("group @dup\n  include 1.2.3.4/32\n  include 1.2.3.4/32\n\nallow name/https *.debian.org:@https\nallow name/https deb.debian.org:@https\ndeny name/https x.debian.org:@https\nallow ip/tcp @dup:22\nallow ip/tcp @dup:22\nallow ip/tcp @host:@allports\nallow ip/udp 1.1.1.1/32:@dns\n"), testSrcs)
	if errs != nil {
		t.Fatal(errs)
	}
	var got []string
	for _, s := range rs.Shadowed() {
		got = append(got, s.String())
	}
	want := []string{
		"rule 2 (allow name/https deb.debian.org:@https) is redundant: rule 1 (allow name/https *.debian.org:@https) above takes all it would, the same way",
		"rule 3 (deny name/https x.debian.org:@https) never matches: rule 1 (allow name/https *.debian.org:@https) above takes all it would",
		"rule 5 (allow ip/tcp @dup:22) is rule 4 again: it never matches, remove one",
	}
	if !slices.Equal(got, want) {
		t.Errorf("shadowed:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if d := rs.Duplicates(); len(d) != 1 || d[0] != "@dup (the global groups) lists include 1.2.3.4/32 twice" {
		t.Errorf("duplicates %q", d)
	}
	if r := rs.Resolvers(); !slices.Equal(r, []string{"allow ip/udp 1.1.1.1/32:@dns"}) {
		t.Errorf("resolvers %q", r)
	}
}

// The suggestion of a TLS flow on another port is by its name; the
// host's names get none; the flow of a suggestion for Explain.
func TestSuggestCarried(t *testing.T) {
	for _, c := range []struct {
		kind, name, addr string
		port             int
		carried, want    string
	}{
		{"tcp", "example.com", "93.184.0.7", 1012, WhatTLS, "allow name/https example.com:1012"},
		{"tcp", "example.com", "93.184.0.7", 8080, WhatHTTP, "allow name/http example.com:8080"},
		{"tcp", "example.com", "93.184.0.7", 1012, "", "allow ip/tcp example.com:1012"},
		{"tcp", "example.com", "93.184.0.7", 443, "", "allow name/https example.com:@https"},
		{"dns", "host.docker.internal", "", 0, "", ""},
		{"dns", "host.vmchamp.internal", "", 0, "", ""},
		{"tcp", "", "host", 5432, "", "allow ip/tcp @host:5432"},
		// A name is the machine's: a pattern never becomes a rule.
		{"tcp", "*", "93.184.0.7", 443, WhatTLS, ""},
		{"tcp", "*.com", "93.184.0.7", 80, WhatHTTP, ""},
		{"dns", "*.github.com", "", 0, "", ""},
		{"tcp", "*.example.com", "93.184.0.7", 5432, "", ""},
	} {
		if got := SuggestCarried(c.kind, c.name, c.addr, c.port, c.carried); got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
	}
	for line, want := range map[string]Query{
		"allow name/https pypi.org:@https":  {Proto: "tcp", Name: "pypi.org", Port: 443, Carries: WhatTLS},
		"allow name/http deb.debian.org:80": {Proto: "tcp", Name: "deb.debian.org", Port: 80, Carries: WhatHTTP},
		"allow ip/tcp 1.2.3.4/32:5432":      {Proto: "tcp", Addr: netip.MustParseAddr("1.2.3.4"), Port: 5432},
		"allow ip/tcp github.com:@ssh":      {Proto: "tcp", Name: "github.com", Port: 22},
		"allow ip/tcp @host:5432":           {Proto: "tcp", Addr: netip.MustParseAddr("127.0.0.1"), Port: 5432},
		"allow ip/icmp 1.1.1.1/32":          {Proto: "icmp", Addr: netip.MustParseAddr("1.1.1.1")},
	} {
		if q, ok := SuggestionQuery(line); !ok || q != want {
			t.Errorf("%s: %+v %v", line, q, ok)
		}
	}
	for _, line := range []string{"allow name/https *.cdn.example.com:@https", "allow ip/tcp 10.0.0.0/8:22", "allow name/https @debian:@https", "deny ip/tcp 1.2.3.4/32:22", "allow ip/tcp 1.2.3.4/32:@web"} {
		if q, ok := SuggestionQuery(line); ok {
			t.Errorf("%s: %+v", line, q)
		}
	}
}

// A shared host gets its info line however a rule allows it: by name,
// through a shipped group, through a group of the user's, by ip/ (a
// name, a name group).
func TestSharedHostsByHost(t *testing.T) {
	for _, c := range []struct{ what, rules, want string }{
		{"by name", "allow name/https gitlab.com:@https\n", "gitlab.com "},
		{"shipped group", "allow name/https @codeberg:@https\n", "codeberg.org codeberg.org"},
		{"shipped group, several", "allow name/https @github:@https\n",
			"release-assets.githubusercontent.com release-assets.githubusercontent.com;objects.githubusercontent.com objects.githubusercontent.com;raw.githubusercontent.com raw.githubusercontent.com;github.com github.com;api.github.com api.github.com;codeload.github.com codeload.github.com"},
		{"user group", "group @forges\n  include *.example.org\n  include gitlab.com\n\nallow name/https @forges:@https\n", "gitlab.com gitlab.com"},
		{"ip/ name", "allow ip/tcp codeberg.org:@ssh\n", "codeberg.org "},
		{"ip/ name group", "allow ip/tcp @gitlab:@ssh\n", "gitlab.com gitlab.com"},
		{"a registry is not shared", "allow name/https @npm:@https\nallow name/https @pypi:@https\nallow name/https @gcr:@https\n" +
			"allow name/https @docker-hub:@https\nallow name/https @ghcr:@https\nallow name/https @quay:@https\nallow name/https @mcr:@https\n" +
			"allow name/https @crates:@https\nallow name/https @rubygems:@https\nallow name/https @maven:@https\nallow name/https @go:@https\n" +
			"allow name/https registry.gitlab.com:@https\nallow name/https *.pkg.dev:@https\nallow name/https npm.pkg.github.com:@https\n", ""},
	} {
		rs, errs := parseG([]byte(c.rules), testSrcs)
		if errs != nil {
			t.Fatalf("%s: %v", c.what, errs)
		}
		var got []string
		for _, s := range rs.SharedHosts() {
			for _, h := range s.Hosts {
				got = append(got, h.Host+" "+h.Entry)
			}
		}
		if g := strings.Join(got, ";"); g != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", c.what, g, c.want)
		}
	}
}

// Which shared hosts a rule for a name takes: hosts with the region (a
// number) in the middle, wildcards, one tenant (no info), a wide rule
// (only the widest entry), each class of entry.
func TestSharedHostsByName(t *testing.T) {
	for _, c := range []struct{ name, want string }{
		// Region in the middle: every account's buckets, path-style.
		{"s3.eu-central-1.amazonaws.com", "s3.<region>.amazonaws.com"},
		{"s3-us-west-2.amazonaws.com", "s3-<region>.amazonaws.com"},
		{"s3.dualstack.us-east-1.amazonaws.com", "s3.dualstack.<region>.amazonaws.com"},
		{"*.s3.eu-central-1.amazonaws.com", "*.s3.<region>.amazonaws.com"},
		{"*.eu-central-1.amazonaws.com", "s3.<region>.amazonaws.com;s3.dualstack.<region>.amazonaws.com;*.s3.<region>.amazonaws.com"},
		{"fra1.digitaloceanspaces.com", "<datacenter>.digitaloceanspaces.com"},
		{"*.fra1.digitaloceanspaces.com", "*.<datacenter>.digitaloceanspaces.com"},
		{"s3.us-west-004.backblazeb2.com", "s3.<region>.backblazeb2.com"},
		{"f004.backblazeb2.com", "f<n>.backblazeb2.com"},
		{"s3.eu-central-2.wasabisys.com", "s3.<region>.wasabisys.com"},
		{"s3.amazonaws.com", "s3.amazonaws.com"},
		// One tenant: no info.
		{"my-bucket.s3.eu-central-1.amazonaws.com", ""},
		{"my-bucket.s3.amazonaws.com", ""},
		{"*.my-bucket.s3.eu-central-1.amazonaws.com", ""},
		{"my-space.fra1.digitaloceanspaces.com", ""},
		{"myacct.blob.core.windows.net", ""},
		{"pub-0123.r2.dev", ""},
		{"me.github.io", ""},
		{"ec2.eu-central-1.amazonaws.com", ""},
		{"api.backblazeb2.com", ""},
		// Wide rules: only the widest entry.
		{"*.amazonaws.com", "*.amazonaws.com"},
		{"*.s3.amazonaws.com", "*.s3.amazonaws.com"},
		{"*.digitaloceanspaces.com", "*.digitaloceanspaces.com"},
		{"*.backblazeb2.com", "*.backblazeb2.com"},
		{"*.wasabisys.com", "*.wasabisys.com"},
		{"*.windows.net", "*.blob.core.windows.net"},
		{"*.googleapis.com", "storage.googleapis.com;*.storage.googleapis.com;firebasestorage.googleapis.com"},
		{"*.github.com", "api.github.com;codeload.github.com;uploads.github.com;gist.github.com"},
		{"*.huggingface.co", "cdn-lfs.huggingface.co"},
		// The new hosts, a class each.
		{"*.storage.googleapis.com", "*.storage.googleapis.com"},
		{"*.r2.dev", "*.r2.dev"},
		{"*.github.io", "*.github.io"},
		{"media.githubusercontent.com", "media.githubusercontent.com"},
		{"gist.github.com", "gist.github.com"},
		{"*.gitlab.io", "*.gitlab.io"},
		{"*.codeberg.page", "*.codeberg.page"},
		{"bitbucket.org", "bitbucket.org"},
		{"huggingface.co", "huggingface.co"},
		{"*.hf.co", "*.hf.co"},
		{"cdn.jsdelivr.net", "cdn.jsdelivr.net"},
		{"unpkg.com", "unpkg.com"},
		{"esm.sh", "esm.sh"},
		{"pastebin.com", "pastebin.com"},
		{"drive.usercontent.google.com", "drive.usercontent.google.com"},
		{"*.dropboxusercontent.com", "dl.dropboxusercontent.com"},
		// Registries and one publisher's hosts: never.
		{"registry.npmjs.org", ""},
		{"crates.io", ""},
		{"rubygems.org", ""},
		{"ghcr.io", ""},
		{"quay.io", ""},
		{"registry-1.docker.io", ""},
		{"*.docker.io", ""},
		{"registry.gitlab.com", ""},
		{"plugins.gradle.org", ""},
		{"cdnjs.cloudflare.com", ""},
	} {
		rs, errs := parseG([]byte("allow name/https "+c.name+":@https\n"), testSrcs)
		if errs != nil {
			t.Fatalf("%s: %v", c.name, errs)
		}
		var got []string
		for _, s := range rs.SharedHosts() {
			for _, h := range s.Hosts {
				got = append(got, h.Host)
			}
		}
		if g := strings.Join(got, ";"); g != c.want {
			t.Errorf("%s: %q, want %q", c.name, g, c.want)
		}
	}
}

// One info line per rule, however many shared hosts it takes: one host
// by name with what it opens, several counted with one summary (a
// shipped group's, a wildcard's, their sums put together, or none: then
// a pointer to --verbose); an exclude that takes a whole entry takes it
// out, one that takes only part of it does not. Lines: one per host,
// the column aligned.
func TestSharedHostsLine(t *testing.T) {
	rs, errs := parseG([]byte(`allow name/https @github:@https
allow name/https *.eu-central-1.amazonaws.com:@https
group @s3
  include *.amazonaws.com
  exclude *.s3.amazonaws.com
allow name/https @s3:@https
group @s3eu
  include *.eu-central-1.amazonaws.com
  exclude s3.eu-central-1.amazonaws.com
allow name/https @s3eu:@https
allow name/https *.googleapis.com:@https
allow name/https raw.githubusercontent.com:@https
group @mine
  include raw.githubusercontent.com
  include *.r2.dev
  include *.dropboxusercontent.com
  include example.org
allow name/https @mine:@https
group @forges
  include gitlab.com
  include codeberg.org
  include bitbucket.org
  include huggingface.co
allow name/https @forges:@https
group @gh
  include *.githubusercontent.com
allow name/https @gh:@https
`), testSrcs)
	if errs != nil {
		t.Fatal(errs)
	}
	var got []string
	for _, s := range rs.SharedHosts() {
		got = append(got, s.String())
	}
	want := []string{
		"rule 1 (allow name/https @github:@https) opens 6 shared hosts: anyone's GitHub repos, releases and files, and pushes with any credentials in the machine; fine if you mean it",
		"rule 2 (allow name/https *.eu-central-1.amazonaws.com:@https) opens 3 shared hosts: anyone's AWS S3 buckets, uploads too; fine if you mean it",
		"rule 3 (allow name/https @s3:@https) takes *.amazonaws.com, a shared host: it opens anyone's AWS S3 buckets and AWS-hosted servers, uploads and data too; fine if you mean it",
		"rule 4 (allow name/https @s3eu:@https) opens 3 shared hosts: anyone's AWS S3 buckets, uploads too; fine if you mean it",
		"rule 5 (allow name/https *.googleapis.com:@https) opens 3 shared hosts: anyone's Google Cloud Storage and Firebase buckets, uploads too; fine if you mean it",
		"rule 6 (allow name/https raw.githubusercontent.com:@https) takes raw.githubusercontent.com, a shared host: it opens anyone's GitHub files; fine if you mean it",
		"rule 7 (allow name/https @mine:@https) opens 3 shared hosts: anyone's public Cloudflare R2 buckets; anyone's GitHub files; anyone's shared Dropbox files; fine if you mean it",
		"rule 8 (allow name/https @forges:@https) opens 4 shared hosts; fine if you mean it",
		"rule 9 (allow name/https @gh:@https) opens 5 shared hosts: anyone's GitHub files; fine if you mean it",
	}
	if len(got) != len(want) {
		t.Fatalf("SharedHosts:\n%s", strings.Join(got, "\n"))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d:\n%s\nwant\n%s", i, got[i], want[i])
		}
	}
	ss := rs.SharedHosts()
	for i, s := range ss {
		if s.Unnamed() != (i == 7) {
			t.Errorf("rule %d: Unnamed %t", s.Rule.Num, s.Unnamed())
		}
	}
	lines := map[int]string{
		0: `release-assets.githubusercontent.com  anyone's release files
objects.githubusercontent.com         anyone's older release files, LFS
raw.githubusercontent.com             anyone's files
github.com                            anyone's repositories; pushes with the ssh key or token of the machine (also to someone else's)
api.github.com                        anyone's repositories, issues, releases, gists; changes with the token of the machine
codeload.github.com                   anyone's repositories as archives`,
		2: "",
		3: `s3.<region>.amazonaws.com            anyone's S3 buckets, uploads too
s3.dualstack.<region>.amazonaws.com  anyone's S3 buckets, uploads too
*.s3.<region>.amazonaws.com          anyone's S3 buckets, uploads too`,
		5: "",
		6: `*.r2.dev                   anyone's public R2 buckets
raw.githubusercontent.com  anyone's files
dl.dropboxusercontent.com  anyone's shared files (@mine: *.dropboxusercontent.com)`,
	}
	for i, w := range lines {
		if g := strings.Join(ss[i].Lines(), "\n"); g != w {
			t.Errorf("Lines of rule %d:\n%s\nwant\n%s", ss[i].Rule.Num, g, w)
		}
	}
}

// The one line of a rule for each of vmchamp's groups with shared hosts
// has a summary (sharedSummaries for several) and stays short.
func TestSharedHostsShippedLine(t *testing.T) {
	n := 0
	for _, g := range ShippedGroups(nil, "") {
		if g.Kind != GroupName {
			continue
		}
		rs, errs := parseG([]byte("allow name/https "+g.Name+":@https\n"), testSrcs)
		if errs != nil {
			t.Fatalf("%s: %v", g.Name, errs)
		}
		for _, s := range rs.SharedHosts() {
			n++
			if len(s.Hosts) > 1 && !slices.ContainsFunc(sharedSummaries, func(m struct {
				hosts []string
				text  string
			}) bool {
				return m.text == s.Summary()
			}) {
				t.Errorf("%s: no summary in sharedSummaries for %d hosts", g.Name, len(s.Hosts))
			}
			if l := s.String(); len(l) > sharedLineMax || strings.Contains(l, "--verbose") {
				t.Errorf("%s: %d long: %s", g.Name, len(l), l)
			}
		}
	}
	if n == 0 {
		t.Error("no shipped group with shared hosts")
	}
	// Every entry's texts: short, never naming a host.
	for _, e := range sharedHosts {
		for _, s := range []string{e.what, e.sum} {
			if len(s) > 110 || strings.Contains(s, ".com") || !strings.HasPrefix(s, "anyone's ") && !strings.HasPrefix(s, "uploads ") {
				t.Errorf("%s: %q", e.pat, s)
			}
		}
	}
}

// Every host of every name group vmchamp ships is decided on: shared
// (sharedHosts) or not (notShared), never both. The distros' mirrors
// are one publisher's each: never shared.
func TestSharedDecided(t *testing.T) {
	shared := func(h string) bool {
		p, err := parseName(h, false)
		if err != nil {
			t.Fatalf("%s: %v", h, err)
		}
		return slices.ContainsFunc(sharedHosts, func(s sharedHost) bool { return s.takenBy(p, true) })
	}
	seen := map[string]bool{}
	for _, g := range ShippedGroups(nil, "") {
		if g.Kind != GroupName {
			continue
		}
		for _, h := range slices.Concat(g.Include, g.Exclude) {
			seen[h] = true
			_, not := notShared[h]
			switch {
			case shared(h) && not:
				t.Errorf("%s (%s) is in sharedHosts and in notShared", h, g.Name)
			case !shared(h) && !not:
				t.Errorf("%s (%s): decide whether it is shared (sharedHosts) or not (notShared)", h, g.Name)
			}
		}
	}
	for h := range notShared {
		if !seen[h] {
			t.Errorf("notShared has %s, which no shipped group has", h)
		}
	}
	for _, d := range slices.Concat(plan.Distros, plan.MoreDistros) {
		for _, a := range []string{"amd64", "arm64"} {
			for _, h := range d.RepoHostsFor(a) {
				if shared(h) {
					t.Errorf("%s (mirror of %s) is in sharedHosts", h, d.Name)
				}
			}
		}
	}
}
