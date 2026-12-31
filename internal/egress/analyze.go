package egress

// What vmchamp filter and check say of rules beside their errors: lines
// that never match, shared hosts, outside resolvers, and Explain, which
// says which line decides a target and why (vmchamp filter test).

import (
	"cmp"
	"fmt"
	"net/netip"
	"path"
	"slices"
	"strconv"
	"strings"
)

// Shadow is a rule that never matches, as one above takes all it would.
type Shadow struct {
	Rule, By Rule
}

func (s Shadow) String() string {
	switch {
	case s.Rule.Text == s.By.Text:
		return fmt.Sprintf("rule %d (%s) is rule %d again: it never matches, remove one", s.Rule.Num, s.Rule.Text, s.By.Num)
	case s.Redundant():
		return fmt.Sprintf("rule %d (%s) is redundant: rule %d (%s) above takes all it would, the same way", s.Rule.Num, s.Rule.Text, s.By.Num, s.By.Text)
	}
	return fmt.Sprintf("rule %d (%s) never matches: rule %d (%s) above takes all it would", s.Rule.Num, s.Rule.Text, s.By.Num, s.By.Text)
}

// Redundant: both allow or both deny, so the rule changes nothing where
// it is or above.
func (s Shadow) Redundant() bool { return s.Rule.Allow == s.By.Allow }

// Shadowed are the rules that never match because a single rule above
// covers them (allow name/https *.google.com:@https above deny
// name/https ads.google.com:@https), or is the same.
func (rs *Rules) Shadowed() []Shadow {
	var ss []Shadow
	all := rs.all()
	for j := range all {
		for i := range j {
			if all[i].Text == all[j].Text || all[i].coversRule(&all[j]) {
				ss = append(ss, Shadow{all[j], all[i]})
				break
			}
		}
	}
	return ss
}

// Duplicates are what the user's global groups list twice, in words,
// sorted: harmless, but likely a slip.
func (rs *Rules) Duplicates() []string {
	if rs == nil || rs.groups == nil {
		return nil
	}
	var out []string
	for _, g := range rs.groups.byName {
		if g.Origin != OriginGlobal {
			continue
		}
		for _, part := range []struct {
			word string
			es   []string
		}{{"include", g.Include}, {"exclude", g.Exclude}} {
			seen := map[string]bool{}
			for _, e := range part.es {
				if seen[e] {
					out = append(out, fmt.Sprintf("%s (%s) lists %s %s twice", g.Name, originText(g.Origin, g.Line), part.word, e))
				}
				seen[e] = true
			}
		}
	}
	slices.Sort(out)
	return out
}

// nets are the networks of an address target, and its excludes.
func (t *target) nets() (in, ex []netip.Prefix) {
	if t.net.IsValid() {
		return []netip.Prefix{t.net}, nil
	}
	return t.group.nets, t.group.xnets
}

// pats are the names of a name target, and its excludes.
func (t *target) pats() (in, ex []namePat) {
	if t.group == nil {
		return []namePat{t.pat}, nil
	}
	return t.group.names, t.group.xnames
}

// internet tells whether the static address target t holds all of
// @internet.
func (t *target) internet() bool {
	if !t.isAddr() || t.broken() || t.dynamic() {
		return false
	}
	ain, aex := t.nets()
	var bex []netip.Prefix
	for _, s := range internetExcludes {
		bex = append(bex, netip.MustParsePrefix(s))
	}
	return netsCover(ain, aex, []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}, bex)
}

// coversRule tells whether r matches every flow o would.
func (r *Rule) coversRule(o *Rule) bool {
	rt, ot := &r.tgt, &o.tgt
	if rt.broken() || ot.broken() {
		return false
	}
	switch {
	case r.Kind == o.Kind && r.Proto == o.Proto:
	case r.Kind == KindIP && r.Proto == TCP && o.Kind == KindName:
		// ip/tcp takes every tcp flow to its addresses, whatever it carries.
	default:
		return false
	}
	if o.Proto != ICMP && !portsWithin(o.ports, r.ports) {
		return false
	}
	switch {
	case rt.dynamic() || ot.dynamic():
		return rt.group == ot.group
	case rt.isAddr() && ot.isAddr():
		ain, aex := rt.nets()
		bin, bex := ot.nets()
		return netsCover(ain, aex, bin, bex)
	case rt.isAddr():
		// A name's addresses are on the internet (the rebinding guard).
		return rt.internet()
	case ot.isAddr():
		return false
	}
	rin, rex := rt.pats()
	oin, oex := ot.pats()
	for _, p := range oin {
		if slices.ContainsFunc(oex, func(x namePat) bool { return x.coversPat(p) }) {
			continue // excluded again: nothing of it matches
		}
		if !slices.ContainsFunc(rin, func(q namePat) bool { return q.coversPat(p) }) ||
			slices.ContainsFunc(rex, func(x namePat) bool { return x.overlaps(p) }) {
			return false
		}
	}
	return true
}

// portsWithin tells whether every port of a is in b.
func portsWithin(a, b []portRange) bool {
	for _, pa := range a {
		if !slices.ContainsFunc(b, func(pb portRange) bool { return pb.lo <= pa.lo && pa.hi <= pb.hi }) {
			return false
		}
	}
	return true
}

// Resolvers are the allow rules that open DNS (port 53) to outside servers: a
// way out past the rules (a DNS tunnel), even though their answers open no
// address. @host is not outside: its resolver is the user's own.
func (rs *Rules) Resolvers() []string {
	var ns []string
	for _, r := range rs.ResolverRules() {
		ns = append(ns, r.Text)
	}
	return ns
}

// ResolverRules are the rules of Resolvers.
func (rs *Rules) ResolverRules() []Rule {
	var out []Rule
	for _, r := range rs.all() {
		if r.Allow && r.Kind == KindIP && r.Proto != ICMP && !r.tgt.broken() && !r.tgt.isHost() && r.portOK(53) {
			out = append(out, r)
		}
	}
	return out
}

// sharedHosts are hosts that serve (and take uploads of) any account's files:
// a rule meant for one owner's files opens every owner's, and the machine can
// push there with any credentials it has. Not shared (notShared): one
// publisher's hosts, and package or container registries, which serve
// packages only by name. Registries that take publishes are a way out too,
// but are not marked on purpose: the info would show on almost every project.
//
// <x> is one label, for hosts that serve every account's buckets path-style
// (s3.<region>.amazonaws.com). *. in front: each tenant has its own
// subdomain, so only a rule as wide gets the info.
//
// what is short, next to the host (vmchamp filter --verbose); sum says the
// same on its own ("": what), for a rule's one line.
var sharedHosts = []sharedHost{
	// Object storage.
	sh("storage.googleapis.com", "anyone's Google Cloud Storage buckets, uploads too", ""),
	sh("*.storage.googleapis.com", "anyone's Google Cloud Storage buckets, uploads too", ""),
	sh("firebasestorage.googleapis.com", "anyone's Firebase Storage buckets, uploads too", ""),
	sh("*.amazonaws.com", "anyone's S3 buckets and AWS-hosted servers (EC2, load balancers, API Gateway), uploads and data too", "anyone's AWS S3 buckets and AWS-hosted servers, uploads and data too"),
	sh("s3.amazonaws.com", "anyone's S3 buckets, uploads too", "anyone's AWS S3 buckets, uploads too"),
	sh("*.s3.amazonaws.com", "anyone's S3 buckets, uploads too", "anyone's AWS S3 buckets, uploads too"),
	sh("s3.<region>.amazonaws.com", "anyone's S3 buckets, uploads too", "anyone's AWS S3 buckets, uploads too"),
	sh("s3-<region>.amazonaws.com", "anyone's S3 buckets, uploads too", "anyone's AWS S3 buckets, uploads too"),
	sh("s3.dualstack.<region>.amazonaws.com", "anyone's S3 buckets, uploads too", "anyone's AWS S3 buckets, uploads too"),
	sh("*.s3.<region>.amazonaws.com", "anyone's S3 buckets, uploads too", "anyone's AWS S3 buckets, uploads too"),
	sh("*.cloudfront.net", "anyone's sites and the servers behind them, data too", "anyone's CloudFront sites and the servers behind them, data too"),
	sh("*.r2.cloudflarestorage.com", "anyone's R2 buckets, uploads too", "anyone's Cloudflare R2 buckets, uploads too"),
	sh("*.r2.dev", "anyone's public R2 buckets", "anyone's public Cloudflare R2 buckets"),
	sh("*.blob.core.windows.net", "anyone's Azure Storage blobs, uploads too", ""),
	sh("*.digitaloceanspaces.com", "anyone's Spaces buckets, uploads too", "anyone's DigitalOcean Spaces buckets, uploads too"),
	sh("<datacenter>.digitaloceanspaces.com", "anyone's Spaces buckets, uploads too", "anyone's DigitalOcean Spaces buckets, uploads too"),
	sh("*.<datacenter>.digitaloceanspaces.com", "anyone's Spaces buckets, uploads too", "anyone's DigitalOcean Spaces buckets, uploads too"),
	sh("*.backblazeb2.com", "anyone's B2 buckets, uploads too", "anyone's Backblaze B2 buckets, uploads too"),
	sh("s3.<region>.backblazeb2.com", "anyone's B2 buckets, uploads too", "anyone's Backblaze B2 buckets, uploads too"),
	sh("f<n>.backblazeb2.com", "anyone's B2 buckets", "anyone's Backblaze B2 buckets"),
	sh("*.wasabisys.com", "anyone's buckets, uploads too", "anyone's Wasabi buckets, uploads too"),
	sh("s3.wasabisys.com", "anyone's buckets, uploads too", "anyone's Wasabi buckets, uploads too"),
	sh("s3.<region>.wasabisys.com", "anyone's buckets, uploads too", "anyone's Wasabi buckets, uploads too"),
	// GitHub.
	sh("release-assets.githubusercontent.com", "anyone's release files", "anyone's GitHub files"),
	sh("objects.githubusercontent.com", "anyone's older release files, LFS", "anyone's GitHub files"),
	sh("raw.githubusercontent.com", "anyone's files", "anyone's GitHub files"),
	sh("media.githubusercontent.com", "anyone's LFS files", "anyone's GitHub files"),
	sh("gist.githubusercontent.com", "anyone's gists", "anyone's GitHub files"),
	sh("github.com", "anyone's repositories; pushes with the ssh key or token of the machine (also to someone else's)", "anyone's GitHub repos, and pushes with any credentials in the machine"),
	sh("api.github.com", "anyone's repositories, issues, releases, gists; changes with the token of the machine", "anyone's GitHub repos, and changes with any token in the machine"),
	sh("codeload.github.com", "anyone's repositories as archives", "anyone's GitHub repos"),
	sh("uploads.github.com", "uploads to any release, with the token of the machine (also someone else's)", "uploads to GitHub releases with any token in the machine"),
	sh("gist.github.com", "anyone's gists; pushes with the credentials of the machine (also to someone else's)", "anyone's GitHub gists, and pushes with any credentials in the machine"),
	sh("*.github.io", "anyone's Pages sites", "anyone's GitHub Pages sites"),
	// Other forges and hubs.
	sh("gitlab.com", "anyone's repositories, release files; pushes with the ssh key or token of the machine (also to someone else's)", "anyone's GitLab repos, and pushes with any credentials in the machine"),
	sh("*.gitlab.io", "anyone's Pages sites", "anyone's GitLab Pages sites"),
	sh("codeberg.org", "anyone's repositories, release files; pushes with the ssh key or token of the machine (also to someone else's)", "anyone's Codeberg repos, and pushes with any credentials in the machine"),
	sh("*.codeberg.page", "anyone's Pages sites", "anyone's Codeberg Pages sites"),
	sh("bitbucket.org", "anyone's repositories; pushes with the ssh key or token of the machine (also to someone else's)", "anyone's Bitbucket repos, and pushes with any credentials in the machine"),
	sh("huggingface.co", "anyone's models, datasets, Spaces; uploads with the token of the machine (also someone else's)", "anyone's Hugging Face models and datasets, and uploads with any token in the machine"),
	sh("*.hf.co", "anyone's Hugging Face files (LFS, Xet)", "anyone's Hugging Face files"),
	sh("cdn-lfs.huggingface.co", "anyone's files", "anyone's Hugging Face files"),
	// Files by URL: anyone's packages and repositories as files, pastes,
	// drives.
	sh("cdn.jsdelivr.net", "anyone's npm packages and GitHub repositories as files", ""),
	sh("unpkg.com", "anyone's npm packages as files", ""),
	sh("esm.sh", "anyone's npm packages and GitHub repositories as files", ""),
	sh("pastebin.com", "anyone's pastes, new ones too (no account needed)", ""),
	sh("drive.google.com", "anyone's shared Drive files; uploads with any Google login", "anyone's shared Google Drive files, and uploads with any Google login"),
	sh("drive.usercontent.google.com", "anyone's shared Drive files", "anyone's shared Google Drive files"),
	sh("www.dropbox.com", "anyone's shared files", "anyone's shared Dropbox files"),
	sh("dl.dropboxusercontent.com", "anyone's shared files", "anyone's shared Dropbox files"),
}

// sharedSummaries say in one text what a rule taking exactly these
// sharedHosts opens, where the joined sums would not read well (a test
// makes sure each shipped group with several has one).
var sharedSummaries = []struct {
	hosts []string
	text  string
}{
	// @github.
	{[]string{"release-assets.githubusercontent.com", "objects.githubusercontent.com", "raw.githubusercontent.com", "github.com", "api.github.com", "codeload.github.com"},
		"anyone's GitHub repos, releases and files, and pushes with any credentials in the machine"},
	// *.github.com.
	{[]string{"api.github.com", "codeload.github.com", "uploads.github.com", "gist.github.com"},
		"anyone's GitHub repos, releases and gists, and changes with any token in the machine"},
	// *.googleapis.com.
	{[]string{"storage.googleapis.com", "*.storage.googleapis.com", "firebasestorage.googleapis.com"},
		"anyone's Google Cloud Storage and Firebase buckets, uploads too"},
}

// sharedHost is an entry of sharedHosts. labels are from the right (the
// name's order reversed), each a literal or, with an <x>, a pattern of
// path.Match (placeholders); wild: *. in front.
type sharedHost struct {
	pat    string // as written, for the info
	labels []string
	wild   bool
	what   string
	sum    string
}

// placeholders are the <x> of sharedHosts, as patterns of path.Match:
// an AWS-style region (eu-central-1, us-west-004), a DigitalOcean
// datacenter (fra1), a number.
var placeholders = map[string]string{"<region>": "*-*[0-9]", "<datacenter>": "[a-z]*[0-9]", "<n>": "[0-9]*"}

// sh makes an entry of sharedHosts.
func sh(pat, what, sum string) sharedHost {
	e := sharedHost{pat: pat, what: what, sum: cmp.Or(sum, what)}
	s, wild := strings.CutPrefix(pat, "*.")
	e.wild = wild
	ls := strings.Split(s, ".")
	slices.Reverse(ls)
	for _, l := range ls {
		for x, g := range placeholders {
			l = strings.Replace(l, x, g, 1)
		}
		e.labels = append(e.labels, l)
	}
	return e
}

// takenBy tells whether the name pattern p takes at least one host of e
// (*.amazonaws.com takes s3.<region>.amazonaws.com). Without glob an <x> of e
// is only itself: whether p takes all of e.
func (e sharedHost) takenBy(p namePat, glob bool) bool {
	if p.any {
		return true
	}
	ls := strings.Split(p.name, ".")
	slices.Reverse(ls)
	switch {
	case !p.wild && (e.wild || len(ls) != len(e.labels)):
		return false
	case p.wild && (len(ls) > len(e.labels) || len(ls) == len(e.labels) && !e.wild):
		return false
	}
	for i, l := range ls {
		if e.labels[i] == l {
			continue
		}
		if ok, _ := path.Match(e.labels[i], l); !glob || !ok {
			return false
		}
	}
	return true
}

// takes tells whether e takes every host of o.
func (e sharedHost) takes(o sharedHost) bool {
	if !e.wild && o.wild {
		return false
	}
	ls := slices.Clone(e.labels)
	slices.Reverse(ls)
	return o.takenBy(namePat{name: strings.Join(ls, "."), wild: e.wild}, false)
}

// notShared are the hosts of vmchamp's own name groups that are not shared,
// each with why: a test makes sure every host of a shipped group is in one of
// the two lists, so a new host is decided on.
var notShared = map[string]string{
	// One publisher.
	"api.anthropic.com": "Anthropic", "claude.ai": "Anthropic", "platform.claude.com": "Anthropic",
	"mcp-proxy.anthropic.com": "Anthropic", "downloads.claude.ai": "Anthropic",
	"auth.openai.com": "OpenAI", "chatgpt.com": "OpenAI", "api.openai.com": "OpenAI", "releases.openai.com": "OpenAI",
	"oauth2.googleapis.com": "Google", "cloudcode-pa.googleapis.com": "Google", "daily-cloudcode-pa.googleapis.com": "Google",
	"antigravity.google": "Google",
	// A run.app subdomain is one service's: this one is Antigravity's updater.
	"antigravity-cli-auto-updater-974169037036.us-central1.run.app": "Google",
	"nodejs.org":   "the Node.js project",
	"sh.rustup.rs": "the Rust project", "static.rust-lang.org": "the Rust project",
	"services.gradle.org": "Gradle", "downloads.gradle.org": "Gradle",
	"sum.golang.org": "the Go checksum database",
	// Package registries.
	"pypi.org": "a package registry", "files.pythonhosted.org": "a package registry",
	"registry.npmjs.org": "a package registry", "registry.yarnpkg.com": "a package registry",
	"proxy.golang.org": "a package registry (Go modules)",
	"crates.io":        "a package registry", "index.crates.io": "a package registry", "static.crates.io": "a package registry",
	"rubygems.org": "a package registry", "index.rubygems.org": "a package registry",
	"repo.maven.apache.org": "a package registry", "repo1.maven.org": "a package registry",
	"plugins.gradle.org": "a package registry (Gradle plugins)", "plugins-artifacts.gradle.org": "a package registry (Gradle plugins)",
	// Container registries.
	"registry-1.docker.io": "a container registry", "auth.docker.io": "a container registry",
	"production.cloudfront.docker.com": "a container registry",
	"index.docker.io":                  "a container registry",
	"ghcr.io":                          "a container registry", "pkg-containers.githubusercontent.com": "a container registry",
	"quay.io": "a container registry", "cdn.quay.io": "a container registry",
	"cdn01.quay.io": "a container registry", "cdn02.quay.io": "a container registry", "cdn03.quay.io": "a container registry",
	"cdn04.quay.io": "a container registry", "cdn05.quay.io": "a container registry", "cdn06.quay.io": "a container registry",
	"gcr.io":            "a container registry",
	"mcr.microsoft.com": "a container registry (Microsoft's)", "*.data.mcr.microsoft.com": "a container registry (Microsoft's)",
}

// SharedHost is an allow rule for shared hosts: an info, never an
// error.
type SharedHost struct {
	Rule  Rule
	Hosts []SharedTake // the shared hosts it takes, none taking another
}

// SharedTake is a shared host a rule takes.
type SharedTake struct {
	Host  string // the shared host (*.domain; <x>: any one label)
	Entry string // the entry of the rule's group that takes it ("": no group)
	What  string // what it opens, short, said next to Host
	Sum   string // the same without Host beside it
}

// sharedLineMax is how long the one line of a rule that takes several
// shared hosts may get with their sums put together (Summary); longer,
// it only counts them.
const sharedLineMax = 180

// via is " (@group: entry)" for the group's entry that takes t ("":
// none, or t itself).
func (s SharedHost) via(t SharedTake) string {
	g, _ := s.Rule.Group()
	if t.Entry == "" || t.Entry == t.Host {
		return ""
	}
	return fmt.Sprintf(" (%s: %s)", g.Name, t.Entry)
}

// Summary is what the shared hosts of s open, as one text: for one host its
// Sum; for several sharedSummaries' text for exactly them, else their Sums if
// the line stays short (sharedLineMax); "" if not.
func (s SharedHost) Summary() string {
	if len(s.Hosts) == 1 {
		return s.Hosts[0].Sum
	}
	pats := make([]string, len(s.Hosts))
	for i, t := range s.Hosts {
		pats[i] = t.Host
	}
	for _, m := range sharedSummaries {
		if len(m.hosts) == len(pats) && !slices.ContainsFunc(pats, func(p string) bool { return !slices.Contains(m.hosts, p) }) {
			return m.text
		}
	}
	var sums []string
	for _, t := range s.Hosts {
		if !slices.Contains(sums, t.Sum) {
			sums = append(sums, t.Sum)
		}
	}
	text := strings.Join(sums, "; ")
	if len(s.line(text)) > sharedLineMax {
		return ""
	}
	return text
}

// line is the one line of s with the summary text of its hosts.
func (s SharedHost) line(text string) string {
	return fmt.Sprintf("%s (%s) opens %d shared hosts: %s; fine if you mean it", s.Rule.Label(), s.Rule.Text, len(s.Hosts), text)
}

// String is the one line for the rule: the host it takes and what it opens,
// or for several how many and what they open (Summary); without one only
// Lines name them (Unnamed).
func (s SharedHost) String() string {
	if len(s.Hosts) == 1 {
		t := s.Hosts[0]
		return fmt.Sprintf("%s (%s) takes %s%s, a shared host: it opens %s; fine if you mean it", s.Rule.Label(), s.Rule.Text, t.Host, s.via(t), t.Sum)
	}
	if text := s.Summary(); text != "" {
		return s.line(text)
	}
	return fmt.Sprintf("%s (%s) opens %d shared hosts; fine if you mean it", s.Rule.Label(), s.Rule.Text, len(s.Hosts))
}

// Unnamed tells whether String names neither s's hosts nor what they
// open: several without a Summary, which only Lines show.
func (s SharedHost) Unnamed() bool {
	return len(s.Hosts) > 1 && s.Summary() == ""
}

// Lines are a line per shared host of s, for vmchamp filter --verbose, with
// the group's entry that takes it unless all are taken by the same; none for
// one host (String says it all).
func (s SharedHost) Lines() []string {
	if len(s.Hosts) < 2 {
		return nil
	}
	width, once := 0, s.via(s.Hosts[0])
	for _, t := range s.Hosts {
		width = max(width, len(t.Host))
		if s.via(t) != once {
			once = ""
		}
	}
	out := make([]string, len(s.Hosts))
	for i, t := range s.Hosts {
		via := s.via(t)
		if once != "" {
			via = ""
		}
		out[i] = fmt.Sprintf("%-*s  %s%s", width, t.Host, t.What, via)
	}
	return out
}

// SharedHosts are the allow rules for shared hosts, one each; * is left out:
// it is wider than any. Of two shared hosts a rule takes, one taking the
// other, only the wider counts (*.amazonaws.com, not also s3.amazonaws.com).
func (rs *Rules) SharedHosts() []SharedHost {
	var out []SharedHost
	for _, r := range rs.active() {
		t := &r.tgt
		if !r.Allow || t.broken() || t.isAddr() || t.pat.any {
			continue
		}
		in, ex := t.pats()
		var taken []sharedHost
		var hosts []SharedTake
		for _, e := range sharedHosts {
			if slices.ContainsFunc(ex, func(x namePat) bool { return e.takenBy(x, false) }) {
				continue // excluded again, all of it
			}
			i := slices.IndexFunc(in, func(p namePat) bool { return !p.any && e.takenBy(p, true) })
			if i < 0 {
				continue
			}
			st := SharedTake{Host: e.pat, What: e.what, Sum: e.sum}
			if t.group != nil {
				st.Entry = t.group.Include[i]
			}
			taken, hosts = append(taken, e), append(hosts, st)
		}
		s := SharedHost{Rule: r}
		for i, e := range taken {
			if !slices.ContainsFunc(taken, func(o sharedHost) bool { return o.pat != e.pat && o.takes(e) }) {
				s.Hosts = append(s.Hosts, hosts[i])
			}
		}
		if len(s.Hosts) > 0 {
			out = append(out, s)
		}
	}
	return out
}

// Query is what Explain is asked about: a connection by Proto ("tcp", "udp",
// "icmp") to Name (at any address netd's DNS may hand out for it; "": none)
// or Addr (invalid: none; 127.0.0.1: @host) at Port, carrying Name as Carries
// (WhatTLS, WhatHTTP; "": no name, as ssh).
type Query struct {
	Proto   string
	Name    string
	Addr    netip.Addr
	Port    int
	Carries string
}

// Exclusion is a rule whose target took the query but for an exclude of
// its group.
type Exclusion struct {
	Rule    Rule
	Entry   string // the include that took it
	Exclude string // the exclude that took it out again
}

// Outcome is what the rules decide for a connection.
type Outcome struct {
	Allowed bool
	// Rule is the line that decides (nil: none matched, denied); Entry
	// the entry of its group that took the target ("": no group, or
	// @host, @lan's network otherwise).
	Rule  *Rule
	Entry string
	// Broken: Rule is a deny with a broken group (Rule.Broken), which
	// takes everything.
	Broken bool
}

// Explanation is what the rules say of a Query.
type Explanation struct {
	Outcome
	// Excluded are the rules above Rule an exclude kept from matching.
	Excluded []Exclusion
	// Resolves: netd's DNS answers for Name (Rules.Resolves); a name it
	// does not answer is not reached by name at all.
	Resolves bool
	// ByAddr: the answer depends on the address Name resolves to, which
	// Explain does not look up: the outcomes there are, by rule, the one
	// without a rule last. Allowed is false then and Rule nil. Allowed for
	// a Name holds for the addresses on the internet: Filter.Answer leaves
	// out the host's, and private ones that no ip/ rule allows.
	ByAddr []Outcome
	// Refused is why netd refuses the connection whatever the rules say:
	// Addr is one of the host's own ("": it does not).
	Refused string
}

// Depends tells whether the answer depends on the address the name
// resolves to (ByAddr).
func (e Explanation) Depends() bool { return len(e.ByAddr) > 0 }

// Outcomes are ByAddr, or the one there is.
func (e Explanation) Outcomes() []Outcome {
	if e.Depends() {
		return e.ByAddr
	}
	return []Outcome{e.Outcome}
}

// Same tells whether o gives the same answer as e, by the same rules.
func (e Explanation) Same(o Explanation) bool {
	return slices.EqualFunc(e.Outcomes(), o.Outcomes(), func(a, b Outcome) bool {
		return a.Allowed == b.Allowed && a.ref() == b.ref()
	})
}

// ref is the number of o's rule, 0 for none.
func (o Outcome) ref() int {
	if o.Rule == nil {
		return 0
	}
	return o.Rule.Num
}

// explainHost are the host's addresses for Explain, as Filter has them; a
// var for tests.
var explainHost = &internet{addrs: hostAddrs}

// Explain says which rule decides q and why, with lan the host's
// networks (@lan): the core of vmchamp filter test. It says what Filter
// does, so allowed for a name only if netd lets q through at every address on
// the internet its DNS may hand out for it; no name is looked up.
func (rs *Rules) Explain(q Query, lan []netip.Prefix) Explanation {
	var e Explanation
	fl := flow{proto: protoOf(q.Proto), addr: q.Addr.Unmap(), port: q.Port, peeked: true}
	if n, ok := normName(q.Name); ok {
		fl.names = []string{n}
		e.Resolves = rs.Resolves(n)
		switch q.Carries {
		case WhatTLS:
			fl.carried, fl.name = HTTPS, n
		case WhatHTTP:
			fl.carried, fl.name = HTTP, n
		}
	}
	if fl.addr.IsValid() && !fl.addr.IsLoopback() {
		if e.Refused = explainHost.hostAddr(fl.addr); e.Refused != "" {
			return e
		}
	}
	lanOf := func() []netip.Prefix { return lan }
	at := func(a netip.Addr) (o Outcome, ex []Exclusion) {
		fl.addr = a
		v, st := walk(rs, fl, lanOf, func(*Rule) {}, func(s step) {
			ex = append(ex, Exclusion{*s.rule, s.entry, s.excl})
		})
		return Outcome{Allowed: v == vAllow, Rule: st.rule, Entry: st.entry, Broken: st.rule != nil && st.rule.tgt.broken()}, ex
	}
	if fl.addr.IsValid() || !e.Resolves {
		e.Outcome, e.Excluded = at(fl.addr)
		return e
	}
	// A name: every address its DNS answer may have, a range the rules
	// treat alike at a time.
	type outcome struct {
		Outcome
		ex   []Exclusion
		size uint64 // addresses on the internet
	}
	var outs []outcome
	var yes, no, special bool // on the internet: some allowed, some denied; elsewhere: some allowed
	for _, r := range rs.answerRanges(fl, lan) {
		o, ex := at(r.first)
		i := slices.IndexFunc(outs, func(x outcome) bool { return x.ref() == o.ref() })
		if i < 0 {
			outs, i = append(outs, outcome{Outcome: o, ex: ex}), len(outs)
		}
		if r.special {
			special = special || o.Allowed
			continue
		}
		outs[i].size += r.size
		yes, no = yes || o.Allowed, no || !o.Allowed
	}
	if len(outs) == 0 {
		// The host's addresses cannot be listed: netd refuses all.
		e.Refused = explainHost.hostAddr(numAddr(1 << 24))
		return e
	}
	if !no || !yes && !special {
		// One answer: by the rule that takes most addresses.
		most := slices.MaxFunc(outs, func(a, b outcome) int { return cmp.Compare(a.size, b.size) })
		e.Outcome, e.Excluded = most.Outcome, most.ex
		return e
	}
	slices.SortFunc(outs, func(a, b outcome) int {
		// 0 (no rule) wraps round to the last place.
		return cmp.Compare(uint(a.ref())-1, uint(b.ref())-1)
	})
	for _, o := range outs {
		e.ByAddr = append(e.ByAddr, o.Outcome)
	}
	return e
}

// addrRange is a run of addresses, by its first; special: not on the
// internet (Special).
type addrRange struct {
	first   netip.Addr
	size    uint64
	special bool
}

// answerRanges are the addresses netd's DNS may hand out (Filter.Answer:
// not the host's, nor Special ones no ip/ allow opens), in ranges in which
// every rule that applies to fl takes all addresses or none; a single one if
// no rule for fl goes by the address.
func (rs *Rules) answerRanges(fl flow, lan []netip.Prefix) []addrRange {
	all := rs.active()
	byAddr := slices.ContainsFunc(all, func(r Rule) bool {
		return r.Kind == KindIP && r.tgt.isAddr() && !r.tgt.isHost() && r.applies(fl.proto, fl.port)
	})
	cuts := []uint64{0, 1 << 32}
	cut := func(ps ...netip.Prefix) {
		for _, p := range ps {
			if p.Addr().Is4() {
				first := uint64(addrNum(p.Masked().Addr()))
				cuts = append(cuts, first, first+1<<(32-p.Bits()))
			}
		}
	}
	for _, s := range internetExcludes {
		cut(netip.MustParsePrefix(s))
	}
	cut(reserved...)
	cut(documentation...)
	for i := range all {
		r := &all[i]
		if !byAddr || r.Kind != KindIP || !r.tgt.isAddr() || r.tgt.broken() || r.tgt.isHost() {
			continue
		}
		// Of a rule for other flows only what it opens for answers counts.
		if !r.Allow && !r.applies(fl.proto, fl.port) {
			continue
		}
		if r.tgt.dynamic() {
			cut(lan...)
			continue
		}
		in, ex := r.tgt.nets()
		cut(in...)
		cut(ex...)
	}
	host, _ := explainHost.list()
	for _, a := range host {
		if a.Is4() {
			cut(netip.PrefixFrom(a, 32))
		}
	}
	slices.Sort(cuts)
	cuts = slices.Compact(cuts)
	var out []addrRange
	for i, c := range cuts[:len(cuts)-1] {
		a := numAddr(uint32(c))
		special := Special(a) != ""
		if a.IsLoopback() || explainHost.hostAddr(a) != "" || special && !(byAddr && rs.Opens(a, lan)) {
			continue
		}
		out = append(out, addrRange{a, cuts[i+1] - c, special})
		if !byAddr {
			break
		}
	}
	return out
}

func addrNum(a netip.Addr) uint32 {
	b := a.As4()
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

func numAddr(v uint32) netip.Addr {
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}

// SuggestionQuery is the flow a suggested rule (Suggest) would allow, to ask
// Explain whether the rules allow it by now; ok false: the line is no such
// rule (a wildcard, a group, a wider network).
func SuggestionQuery(line string) (q Query, ok bool) {
	r, err := shippedOnly().ParseLine(line)
	if err != nil || !r.Allow {
		return Query{}, false
	}
	q.Proto = r.Proto.String()
	switch r.Proto {
	case HTTPS:
		q.Proto, q.Carries = "tcp", WhatTLS
	case HTTP:
		q.Proto, q.Carries = "tcp", WhatHTTP
	}
	if r.Proto != ICMP {
		if len(r.ports) != 1 || r.ports[0].lo != r.ports[0].hi {
			return Query{}, false
		}
		q.Port = int(r.ports[0].lo)
	}
	t := &r.tgt
	switch {
	case t.isHost():
		q.Addr = netip.AddrFrom4([4]byte{127, 0, 0, 1})
	case t.net.IsValid() && t.net.Bits() == 32:
		q.Addr = t.net.Addr()
	case t.group == nil && t.pat.name != "" && !t.pat.wild:
		q.Name = t.pat.name
	default:
		return Query{}, false
	}
	return q, true
}

// GroupsOf are the name groups that take the name n (their includes
// without their excludes), but broken ones, sorted by name: what
// the filter view names for a host ("in @debian").
func (rs *Rules) GroupsOf(n string) []Group {
	n, ok := normName(n)
	if !ok || rs == nil || rs.groups == nil {
		return nil
	}
	var gs []Group
	for _, g := range rs.groups.byName {
		if g.Kind != GroupName || g.broken != "" {
			continue
		}
		if ok, _, _ := g.matchName(n); ok {
			gs = append(gs, g.Group)
		}
	}
	slices.SortFunc(gs, func(a, b Group) int { return strings.Compare(a.Name, b.Name) })
	return gs
}

// Content is what the group name holds, computed: networks and ports without
// the excluded ones (@lan: the host's networks lan, @host: none), the names
// no exclude takes whole (the excludes of a name group stay as written:
// Group.Exclude). ok false: no such group.
func (rs *Rules) Content(name string, lan []netip.Prefix) (content []string, ok bool) {
	if rs == nil || rs.groups == nil {
		return nil, false
	}
	g, ok := rs.groups.byName[name]
	if !ok {
		return nil, false
	}
	switch {
	case g.isLAN():
		for _, p := range lan {
			content = append(content, p.String())
		}
	case g.isHost():
	case g.Kind == GroupAddr:
		var out []netip.Prefix
		for _, p := range g.nets {
			out = append(out, netsSub(p, g.xnets)...)
		}
		slices.SortFunc(out, func(a, b netip.Prefix) int {
			if c := a.Addr().Compare(b.Addr()); c != 0 {
				return c
			}
			return a.Bits() - b.Bits()
		})
		for i, p := range out {
			// Includes may overlap: one already holding it.
			if !slices.ContainsFunc(out[:i], func(q netip.Prefix) bool { return q.Bits() <= p.Bits() && q.Contains(p.Addr()) }) {
				content = append(content, p.String())
			}
		}
	case g.Kind == GroupPort:
		for _, pr := range g.ports {
			if pr.lo == pr.hi {
				content = append(content, strconv.Itoa(int(pr.lo)))
			} else {
				content = append(content, fmt.Sprintf("%d-%d", pr.lo, pr.hi))
			}
		}
	case g.Kind == GroupName:
		for i, n := range g.names {
			if !slices.ContainsFunc(g.xnames, func(x namePat) bool { return x.coversPat(n) }) {
				content = append(content, g.Include[i])
			}
		}
	}
	return content, true
}

// netsSub is p without the networks of ex, as networks.
func netsSub(p netip.Prefix, ex []netip.Prefix) []netip.Prefix {
	if slices.ContainsFunc(ex, func(x netip.Prefix) bool { return x.Bits() <= p.Bits() && x.Contains(p.Addr()) }) {
		return nil // all of it is excluded
	}
	if !slices.ContainsFunc(ex, func(x netip.Prefix) bool { return x.Bits() > p.Bits() && p.Contains(x.Addr()) }) {
		return []netip.Prefix{p} // none of it
	}
	lo, hi := halves(p)
	return append(netsSub(lo, ex), netsSub(hi, ex)...)
}
