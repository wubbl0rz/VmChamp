package egress

// Groups: named sets of addresses, names or ports (group @x, its include
// lines, then its exclude lines). They come from levels (GroupSource):
// vmchamp's own (Shipped), the user's global groups file (ParseGroups)
// and features; a rules file has none (ErrGroupInRules).
// A name means the same everywhere: defined twice on the same side
// (user's or vmchamp's) is an error; a user's group hides vmchamp's of
// the same name (Hidden), so a vmchamp update shipping a new group never
// breaks a user's rules. A broken group never opens anything: an allow
// rule using it matches nothing, a deny rule matches whatever its
// protocol and ports take.

import (
	"cmp"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"
)

// GroupKind is what a group holds; its use decides the side of a rule
// (addresses and names left of the :, ports right of it).
type GroupKind uint8

const (
	GroupAddr GroupKind = iota + 1 // IPv4 networks (10.0.0.0/8)
	GroupName                      // names (example.com, *.example.com)
	GroupPort                      // ports (443, 8000-8100)
)

// one is an entry of kind k: "an address", "a name", "a port".
func (k GroupKind) one() string {
	switch k {
	case GroupAddr:
		return "an address"
	case GroupName:
		return "a name"
	}
	return "a port"
}

func (k GroupKind) String() string {
	switch k {
	case GroupAddr:
		return "addresses"
	case GroupName:
		return "names"
	case GroupPort:
		return "ports"
	}
	return "nothing"
}

// The origins of groups (Group.Origin); a feature's is FeatureOrigin.
const (
	OriginShipped = "vmchamp"
	OriginGlobal  = "global"
)

// FeatureOrigin is the origin of the groups of the feature name.
func FeatureOrigin(name string) string { return "feature " + name }

// Group is a group as written: its entries are literals, never other
// groups.
type Group struct {
	Name    string    // with its @: @office
	Kind    GroupKind // what it holds (set by the parser; a source may leave it 0)
	Include []string  // as written, normalised (lower case)
	Exclude []string
	Origin  string // OriginShipped, OriginGlobal or FeatureOrigin(..)
	Line    int    // while its groups file is parsed: the line of its group line; else 0
	// Note says what a shipped group is for (comments, completion).
	Note string
	// Dynamic: @lan and @host, which netd resolves when it decides (the
	// host's networks, the host's 127.0.0.1); no entries.
	Dynamic bool
	// Broken says why its source could not read it (a line of the
	// global file with an error, ParseGroups): it never opens anything.
	Broken string
	// BuiltIn: a group of one of vmchamp's own features (not the
	// user's): vmchamp's, as the shipped ones.
	BuiltIn bool
}

// Vmchamps tells whether g comes with vmchamp (shipped, or of a
// built-in feature): one of the user's of its name hides it.
func (g Group) Vmchamps() bool { return g.Origin == OriginShipped || g.BuiltIn }

// Hidden is a group of vmchamp's that one of the user's of the same
// name hides: rules with the name use the user's.
type Hidden struct {
	Group Group // vmchamp's
	By    Group // the user's
}

// whose is "the vmchamp" or "feature docker's": g's owner, before the
// name of g.
func whose(g Group) string {
	if g.Origin == OriginShipped {
		return "the vmchamp"
	}
	return g.Origin + "'s"
}

// theirs is "the vmchamp one" or "feature docker's": g, by its owner.
func theirs(g Group) string {
	if g.Origin == OriginShipped {
		return "the vmchamp one"
	}
	return g.Origin + "'s"
}

// String is the info line: "@npm: yours (the global groups) hides
// the vmchamp @npm; rename yours to use the vmchamp one".
func (h Hidden) String() string {
	return fmt.Sprintf("%s: yours (%s) hides %s %s; rename yours to use %s",
		h.By.Name, originText(h.By.Origin, h.By.Line), whose(h.Group), h.Group.Name, theirs(h.Group))
}

// GroupSource is a level of groups: vmchamp's own (Shipped), the
// user's global file, a feature's. Groups gives its groups and a
// revision that changes whenever they do (File parses the rules again
// then). err never opens anything: while a source failed, a rule with a
// group no level defines is broken. File calls Groups at every
// decision, so a source that reads a file must cache it.
type GroupSource interface {
	Groups() (groups []Group, rev uint64, err error)
}

type staticSource []Group

func (s staticSource) Groups() ([]Group, uint64, error) { return s, 0, nil }

// StaticSource is a GroupSource of gs, which never change.
func StaticSource(gs ...Group) GroupSource { return staticSource(gs) }

// claudeCodeHosts are what Claude Code requires in a machine
// (code.claude.com/docs/en/network-config.md, "Network access
// requirements"): the API, sign-in and token refresh, claude.ai's MCP
// connectors, its downloads and updates. Not telemetry (Datadog), what
// the host's browser loads, or optional extras (docs on claude.com,
// plugins, Homebrew, Claude in Chrome).
var claudeCodeHosts = []string{
	"api.anthropic.com",
	"claude.ai",
	"platform.claude.com",
	"mcp-proxy.anthropic.com",
	"downloads.claude.ai",
}

// codexHosts are what OpenAI's Codex CLI needs (its source, openai/codex
// 2026-12): sign-in, device auth and token refresh (auth.openai.com), the
// model in ChatGPT-plan mode (chatgpt.com/backend-api/codex, also over a
// WebSocket) and with an API key (api.openai.com), its installer's
// downloads (releases.openai.com; its fallback is @github). Not its
// telemetry (ab.chatgpt.com, Sentry); its analytics go to chatgpt.com
// and only its own setting turns them off.
var codexHosts = []string{
	"auth.openai.com",
	"chatgpt.com",
	"api.openai.com",
	"releases.openai.com",
}

// codexRunHosts are what a machine needs to run Codex with a login that
// vmchamp auth codex handed to it: the model in ChatGPT-plan mode
// (chatgpt.com) and api.openai.com. Not auth.openai.com: such a machine
// neither signs in nor refreshes (seen with Codex 0.174.0: requests
// answered, rate limits read, auth.openai.com never tried), and without
// it nothing in the machine reaches the endpoint that revokes a login.
var codexRunHosts = []string{
	"chatgpt.com",
	"api.openai.com",
}

// antigravityHosts are what Google's Antigravity CLI (agy) needs with a
// Google account (antigravity.google/docs/enterprise, its issues
// 2026-12): token refresh (oauth2.googleapis.com), sign-in and account
// checks (cloudcode-pa), the model (daily-cloudcode-pa), its install
// script (antigravity.google) and update manifests. Not its binaries:
// they come from storage.googleapis.com, which serves anyone's buckets
// (uploads too), so it is not in a shipped group. Not its telemetry
// (play.googleapis.com).
var antigravityHosts = []string{
	"oauth2.googleapis.com",
	"cloudcode-pa.googleapis.com",
	"daily-cloudcode-pa.googleapis.com",
	"antigravity.google",
	"antigravity-cli-auto-updater-974169037036.us-central1.run.app",
}

// Registry groups: what a pull from a public container registry needs
// (docker, podman, buildah, skopeo): its API and where it redirects the
// blobs. Docker Hub: docs.docker.com/desktop/setup/allow-list;
// index.docker.io is its old index name (docker login, search); not
// login.docker.com (device-code login), the group is for pulls. ghcr.io
// redirects to pkg-containers.githubusercontent.com (seen; GitHub
// documents no list). quay.io redirects to its CDN
// (access.redhat.com/articles/7084334).
var (
	dockerHubHosts = []string{"registry-1.docker.io", "auth.docker.io", "production.cloudfront.docker.com", "index.docker.io"}
	ghcrHosts      = []string{"ghcr.io", "pkg-containers.githubusercontent.com"}
	quayHosts      = []string{"quay.io", "cdn.quay.io", "cdn01.quay.io", "cdn02.quay.io", "cdn03.quay.io", "cdn04.quay.io", "cdn05.quay.io", "cdn06.quay.io"}
	gcrHosts       = []string{"gcr.io"}
	mcrHosts       = []string{"mcr.microsoft.com", "*.data.mcr.microsoft.com"}
)

// Forge and package groups: what a client needs to fetch from the
// forge or registry, as seen in a filtered machine (e2e TestGroupsLive
// checks them). None includes another group: that goes into the note
// ("also needs @github"). Not yet: storage.googleapis.com users (go
// toolchains, flutter), ECR Public, Hugging Face, NuGet, conda,
// per-tool installers (uv, poetry, bun, deno).
var (
	// GitHub: the site and git over https (github.com), the API, archives
	// (codeload), raw files, release downloads (release-assets; objects
	// for older releases and LFS).
	githubHosts = []string{"github.com", "api.github.com", "codeload.github.com", "raw.githubusercontent.com",
		"release-assets.githubusercontent.com", "objects.githubusercontent.com"}
	gitlabHosts   = []string{"gitlab.com"}
	codebergHosts = []string{"codeberg.org"}
	// PyPI: the index (pypi.org) and the files (files.pythonhosted.org).
	pypiHosts = []string{"pypi.org", "files.pythonhosted.org"}
	// npm's registry serves the metadata and the tarballs; yarn's default
	// name for it is registry.yarnpkg.com.
	npmHosts    = []string{"registry.npmjs.org", "registry.yarnpkg.com"}
	nodejsHosts = []string{"nodejs.org"}
	// Go modules: the module proxy and the checksum database. With
	// GOPROXY=direct, GOPRIVATE or GONOPROXY, go fetches a module from
	// its own host (its VCS: github.com, ...), which the group lacks.
	goHosts = []string{"proxy.golang.org", "sum.golang.org"}
	// crates.io: the API (crates.io), the sparse index, the crate files.
	cratesHosts = []string{"crates.io", "index.crates.io", "static.crates.io"}
	// rustup: its installer script and the toolchains.
	rustupHosts = []string{"sh.rustup.rs", "static.rust-lang.org"}
	// RubyGems: the API and .gem files (rubygems.org), the compact index.
	rubygemsHosts = []string{"rubygems.org", "index.rubygems.org"}
	mavenHosts    = []string{"repo.maven.apache.org", "repo1.maven.org"}
	// Gradle: distributions (services, downloads: both send the wrapper
	// on to GitHub releases), the plugin portal and its files.
	gradleHosts = []string{"services.gradle.org", "downloads.gradle.org", "plugins.gradle.org", "plugins-artifacts.gradle.org"}
)

// internetExcludes are what @internet takes out of 0.0.0.0/0: what is
// not on the internet. Static: a host's LAN in public space is not
// excluded (deny … @lan above covers it).
var internetExcludes = []string{
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
	"172.16.0.0/12", "192.168.0.0/16", "224.0.0.0/4", "240.0.0.0/4",
}

// shippedGroups are vmchamp's own groups but the distros'.
var shippedGroups = []Group{
	{Name: "@allports", Kind: GroupPort, Include: []string{"1-65535"}, Note: "every port"},
	{Name: "@http", Kind: GroupPort, Include: []string{"80"}, Note: "HTTP"},
	{Name: "@https", Kind: GroupPort, Include: []string{"443"}, Note: "HTTPS"},
	{Name: "@web", Kind: GroupPort, Include: []string{"80", "443"}, Note: "HTTP and HTTPS"},
	{Name: "@dns", Kind: GroupPort, Include: []string{"53"}, Note: "DNS"},
	{Name: "@ssh", Kind: GroupPort, Include: []string{"22"}, Note: "ssh"},
	{Name: "@internet", Kind: GroupAddr, Include: []string{"0.0.0.0/0"}, Exclude: internetExcludes, Note: "the internet: 0.0.0.0/0 but the special networks"},
	{Name: "@private", Kind: GroupAddr, Include: []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"}, Note: "private networks"},
	{Name: "@loopback", Kind: GroupAddr, Include: []string{"127.0.0.0/8"}, Note: "loopback (the host is @host)"},
	{Name: "@link-local", Kind: GroupAddr, Include: []string{"169.254.0.0/16"}, Note: "link-local"},
	{Name: "@cgnat", Kind: GroupAddr, Include: []string{"100.64.0.0/10"}, Note: "carrier-grade NAT, Tailscale"},
	{Name: "@multicast", Kind: GroupAddr, Include: []string{"224.0.0.0/4"}, Note: "multicast"},
	{Name: "@metadata", Kind: GroupAddr, Include: []string{"169.254.169.254/32"}, Note: "cloud metadata service"},
	{Name: "@lan", Kind: GroupAddr, Dynamic: true, Note: "the host's networks (now)"},
	{Name: "@host", Kind: GroupAddr, Dynamic: true, Note: "the host's 127.0.0.1, at the address vmchamp-info shows"},
	{Name: "@claude-code", Kind: GroupName, Include: claudeCodeHosts, Note: "what Claude Code requires (no telemetry)"},
	{Name: "@codex", Kind: GroupName, Include: codexHosts, Note: "what OpenAI's Codex CLI needs: sign-in, the model, its installer (no telemetry; its fallback downloads need @github)"},
	{Name: "@codex-run", Kind: GroupName, Include: codexRunHosts, Note: "what a machine needs to run OpenAI's Codex CLI with a login handed to it (vmchamp auth codex): the model, no sign-in"},
	{Name: "@antigravity", Kind: GroupName, Include: antigravityHosts, Note: "what Google's Antigravity CLI (agy) needs: sign-in, the model, its install script (no telemetry; its downloads need storage.googleapis.com, anyone's buckets: add it yourself only to install or update)"},
	{Name: "@docker-hub", Kind: GroupName, Include: dockerHubHosts, Note: "pulls from Docker Hub (docker, podman, buildah, skopeo)"},
	{Name: "@ghcr", Kind: GroupName, Include: ghcrHosts, Note: "pulls from GitHub's ghcr.io (docker, podman, buildah, skopeo)"},
	{Name: "@quay", Kind: GroupName, Include: quayHosts, Note: "pulls from quay.io (docker, podman, buildah, skopeo)"},
	{Name: "@gcr", Kind: GroupName, Include: gcrHosts, Note: "pulls from Google's gcr.io (docker, podman, buildah, skopeo; gcr.io serves the layers too)"},
	{Name: "@mcr", Kind: GroupName, Include: mcrHosts, Note: "pulls from Microsoft's mcr.microsoft.com (docker, podman, buildah, skopeo; layers from *.data.mcr.microsoft.com)"},
	{Name: "@github", Kind: GroupName, Include: githubHosts, Note: "GitHub: git over https and gh (github.com, api.github.com), archives (codeload), raw files (raw.githubusercontent.com), release downloads (release-assets, objects.githubusercontent.com)"},
	{Name: "@gitlab", Kind: GroupName, Include: gitlabHosts, Note: "GitLab: git over https, archives, release files, the API (all gitlab.com)"},
	{Name: "@codeberg", Kind: GroupName, Include: codebergHosts, Note: "Codeberg: git over https, archives, release files, the API (all codeberg.org)"},
	{Name: "@pypi", Kind: GroupName, Include: pypiHosts, Note: "PyPI for pip, uv, poetry, pipx: the index (pypi.org) and the packages (files.pythonhosted.org)"},
	{Name: "@npm", Kind: GroupName, Include: npmHosts, Note: "the npm registry for npm, pnpm, yarn and bun: metadata and packages (registry.npmjs.org; yarn asks registry.yarnpkg.com)"},
	{Name: "@nodejs", Kind: GroupName, Include: nodejsHosts, Note: "Node.js itself: downloads of node (nodejs.org/dist; mise's node, nvm, n)"},
	{Name: "@go", Kind: GroupName, Include: goHosts, Note: "Go modules: the module proxy (proxy.golang.org) and the checksum database (sum.golang.org); not Go toolchains; GOPROXY=direct (or a private module) needs the module's own host instead (git: @github, ...)"},
	{Name: "@crates", Kind: GroupName, Include: cratesHosts, Note: "crates.io for cargo: the index (index.crates.io), the crates (static.crates.io), the API (crates.io); rustup is @rustup"},
	{Name: "@rustup", Kind: GroupName, Include: rustupHosts, Note: "rustup: its installer (sh.rustup.rs), Rust toolchains and rustup's updates (static.rust-lang.org)"},
	{Name: "@rubygems", Kind: GroupName, Include: rubygemsHosts, Note: "RubyGems for gem and bundler: the gems and the API (rubygems.org), the compact index (index.rubygems.org)"},
	{Name: "@maven", Kind: GroupName, Include: mavenHosts, Note: "Maven Central for mvn, gradle, sbt: repo.maven.apache.org and repo1.maven.org"},
	{Name: "@gradle", Kind: GroupName, Include: gradleHosts, Note: "Gradle: distributions for the wrapper (services, downloads.gradle.org), the plugin portal (plugins, plugins-artifacts.gradle.org); also needs @github (the wrapper's downloads come from GitHub releases) and @maven (dependencies)"},
}

// ShippedGroups are vmchamp's own groups: the fixed ones, one per
// distro family of distros (its name without @: its package mirrors,
// plan.Distro.RepoHostsFor, which the caller hands in), and @distro, a
// copy of own's (none if own is not in distros).
func ShippedGroups(distros map[string][]string, own string) []Group {
	gs := slices.Clone(shippedGroups)
	for _, name := range slices.Sorted(maps.Keys(distros)) {
		gs = append(gs, Group{Name: "@" + name, Kind: GroupName, Include: slices.Clone(distros[name]),
			Note: "the package mirrors of the vmchamp " + name + " bases"})
	}
	if hosts, ok := distros[own]; ok {
		gs = append(gs, Group{Name: "@distro", Kind: GroupName, Include: slices.Clone(hosts),
			Note: "the Linux of this machine: @" + own})
	}
	for i := range gs {
		gs[i].Origin = OriginShipped
	}
	return gs
}

// Shipped is ShippedGroups as a GroupSource.
func Shipped(distros map[string][]string, own string) GroupSource {
	return staticSource(ShippedGroups(distros, own))
}

// namePat is a name, *.name (its subdomains, any depth, not name) or *
// (any name).
type namePat struct {
	name string
	wild bool
	any  bool
}

func (p namePat) String() string {
	switch {
	case p.any:
		return "*"
	case p.wild:
		return "*." + p.name
	}
	return p.name
}

// covers tells whether p takes the name n (normalised).
func (p namePat) covers(n string) bool {
	switch {
	case p.any:
		return true
	case p.wild:
		return strings.HasSuffix(n, "."+p.name)
	}
	return n == p.name
}

// coversPat tells whether p takes every name o takes.
func (p namePat) coversPat(o namePat) bool {
	switch {
	case p.any:
		return true
	case o.any:
		return false
	case !p.wild:
		return !o.wild && o.name == p.name
	}
	return o.wild && o.name == p.name || p.covers(o.name)
}

func (p namePat) overlaps(o namePat) bool { return p.coversPat(o) || o.coversPat(p) }

// rgroup is a group read: its entries parsed. broken says why it cannot
// be used ("": it can).
type rgroup struct {
	Group
	broken string
	nets   []netip.Prefix // GroupAddr, static
	xnets  []netip.Prefix
	names  []namePat // GroupName
	xnames []namePat
	ports  []portRange // GroupPort: the includes without the excludes
}

func (g *rgroup) isHost() bool { return g.Dynamic && g.Name == "@host" }
func (g *rgroup) isLAN() bool  { return g.Dynamic && g.Name == "@lan" }

// literal is an entry of a group, read.
type literal struct {
	kind  GroupKind
	net   netip.Prefix
	name  namePat
	ports portRange
}

// parseLiteral reads an entry of a group: a network (with its prefix), a
// name or *.name, a port or a range.
func parseLiteral(s string) (literal, error) {
	switch {
	case s == "":
		return literal{}, fmt.Errorf("an entry that cannot be read")
	case strings.HasPrefix(s, "@"):
		return literal{}, fmt.Errorf("%s: a group holds only literals (networks, names or ports), no groups: write the entries out", s)
	case s == "*":
		return literal{}, fmt.Errorf("* in a group: write a rule with * instead")
	case strings.Trim(s, "0123456789-") == "" && s != "":
		pr, err := parsePortRange(s)
		return literal{kind: GroupPort, ports: pr}, err
	}
	if p, err := parseNet(s); p.IsValid() || err != nil {
		return literal{kind: GroupAddr, net: p}, err
	}
	n, err := parseName(s, false)
	return literal{kind: GroupName, name: n}, err
}

// groupErr is an error of a group: of the line of the groups file
// being parsed it is on, or (line 0) of a group of another level.
type groupErr struct {
	line int    // 0: not in the groups file being parsed
	text string // the line as written
	msg  string
	err  error // a level's own error (line 0), as it gave it
}

// compileGroup reads g; inLines and exLines are the lines of its
// entries in the groups file being parsed (nil: not of it). Any error
// makes the group broken.
func compileGroup(g Group, inLines, exLines []int, texts map[int]string) (*rgroup, []groupErr) {
	rg := &rgroup{Group: g}
	var errs []groupErr
	fail := func(line int, msg string) {
		if line == 0 {
			msg = fmt.Sprintf("%s (%s): %s", g.Name, originText(g.Origin, 0), msg)
		}
		errs = append(errs, groupErr{line: line, text: texts[line], msg: msg})
	}
	lineOf := func(ls []int, i int) int {
		if i < len(ls) {
			return ls[i]
		}
		return 0
	}
	if g.Dynamic {
		rg.Kind = GroupAddr
		return rg, nil
	}
	if g.Broken != "" {
		// Its source said why already.
		rg.broken = g.Broken
		return rg, nil
	}
	if len(g.Include) == 0 {
		fail(g.Line, fmt.Sprintf("%s includes nothing: a group needs include lines right below it", g.Name))
	}
	var kind GroupKind
	var first string
	var pin, pex []portRange
	add := func(e string, line int, ex bool) {
		l, err := parseLiteral(e)
		if err != nil {
			fail(line, err.Error())
			return
		}
		if kind == 0 {
			kind, first = l.kind, e
		} else if l.kind != kind {
			fail(line, fmt.Sprintf("%s is %s, %s %s: a group holds one kind (addresses, names or ports)", e, l.kind.one(), first, kind.one()))
			return
		}
		switch {
		case l.kind == GroupAddr && !ex:
			rg.nets = append(rg.nets, l.net)
		case l.kind == GroupAddr:
			rg.xnets = append(rg.xnets, l.net)
		case l.kind == GroupName && !ex:
			rg.names = append(rg.names, l.name)
		case l.kind == GroupName:
			rg.xnames = append(rg.xnames, l.name)
		case !ex:
			pin = append(pin, l.ports)
		default:
			pex = append(pex, l.ports)
		}
	}
	for i, e := range g.Include {
		add(e, lineOf(inLines, i), false)
	}
	for i, e := range g.Exclude {
		add(e, lineOf(exLines, i), true)
	}
	rg.Kind = kind
	// An exclude that removes nothing is a typo, one that removes
	// everything leaves a group that matches nothing.
	nothing := func(i int) {
		fail(lineOf(exLines, i), fmt.Sprintf("exclude %s removes nothing from %s (a typo?)", g.Exclude[i], g.Name))
	}
	if len(errs) == 0 && len(g.Exclude) > 0 {
		switch kind {
		case GroupAddr:
			for i, x := range rg.xnets {
				if !slices.ContainsFunc(rg.nets, x.Overlaps) {
					nothing(i)
				}
			}
			if len(errs) == 0 && netsCover(rg.xnets, nil, rg.nets, nil) {
				fail(lineOf(exLines, 0), fmt.Sprintf("the excludes of %s remove everything it includes", g.Name))
			}
		case GroupName:
			for i, x := range rg.xnames {
				if !slices.ContainsFunc(rg.names, x.overlaps) {
					nothing(i)
				}
			}
			if len(errs) == 0 && !slices.ContainsFunc(rg.names, func(n namePat) bool {
				return !slices.ContainsFunc(rg.xnames, func(x namePat) bool { return x.coversPat(n) })
			}) {
				fail(lineOf(exLines, 0), fmt.Sprintf("the excludes of %s remove everything it includes", g.Name))
			}
		case GroupPort:
			pin = mergePorts(pin)
			for i, x := range pex {
				if !portsOverlap([]portRange{x}, pin) {
					nothing(i)
				}
			}
			if len(errs) == 0 && len(portsSub(pin, pex)) == 0 {
				fail(lineOf(exLines, 0), fmt.Sprintf("the excludes of %s remove everything it includes", g.Name))
			}
		}
	}
	rg.ports = portsSub(mergePorts(pin), pex)
	if len(errs) > 0 {
		rg.broken = errs[0].msg
	}
	return rg, errs
}

// originText is where a group of origin is defined, for errors: line N
// of the groups file being parsed, the global groups, a feature,
// vmchamp.
func originText(origin string, line int) string {
	if line > 0 {
		return fmt.Sprintf("line %d", line)
	}
	switch origin {
	case OriginGlobal:
		return "the global groups"
	case OriginShipped:
		return "the vmchamp groups"
	}
	return origin
}

// matchAddr tells whether the address group g takes a (lan: the host's
// networks, for @lan), the entry that took it and, if an exclude took
// it out again, that exclude (ok false).
func (g *rgroup) matchAddr(a netip.Addr, lan func() []netip.Prefix) (ok bool, entry, excl string) {
	switch {
	case g.isHost():
		return a.IsLoopback(), "", ""
	case g.isLAN():
		if lan == nil {
			return false, "", ""
		}
		for _, p := range lan() {
			if p.Contains(a) {
				return true, p.String(), ""
			}
		}
		return false, "", ""
	}
	i := slices.IndexFunc(g.nets, func(p netip.Prefix) bool { return p.Contains(a) })
	if i < 0 {
		return false, "", ""
	}
	if j := slices.IndexFunc(g.xnets, func(p netip.Prefix) bool { return p.Contains(a) }); j >= 0 {
		return false, g.Include[i], g.Exclude[j]
	}
	return true, g.Include[i], ""
}

// matchName is matchAddr for a name of a name group.
func (g *rgroup) matchName(n string) (ok bool, entry, excl string) {
	i := slices.IndexFunc(g.names, func(p namePat) bool { return p.covers(n) })
	if i < 0 {
		return false, "", ""
	}
	if j := slices.IndexFunc(g.xnames, func(p namePat) bool { return p.covers(n) }); j >= 0 {
		return false, g.Include[i], g.Exclude[j]
	}
	return true, g.Include[i], ""
}

// groupSet are the groups a rules file can use: every level's, by name
// (or those of a groups file being parsed).
type groupSet struct {
	byName map[string]*rgroup
	// failed: a source did not read; a group no level defines may be
	// one of its.
	failed []string
	// hidden: vmchamp's groups the user's hide, in order of levels.
	hidden []Hidden
}

type level struct {
	groups []Group
	rev    uint64
	err    error
}

func fetch(srcs []GroupSource) []level {
	ls := make([]level, len(srcs))
	for i, s := range srcs {
		ls[i].groups, ls[i].rev, ls[i].err = s.Groups()
	}
	return ls
}

// def is a group of the groups file being read, with its lines.
type def struct {
	Group
	inLines, exLines []int
}

// resolve reads the groups of the levels and of the groups file being
// read (defs); errors are that file's by line and the levels' (line 0).
func resolve(levels []level, defs []def, texts map[int]string) (*groupSet, []groupErr) {
	gs := &groupSet{byName: map[string]*rgroup{}}
	var errs []groupErr
	where := map[string][]Group{} // a name's definitions, in order
	var order []string
	for _, l := range levels {
		if l.err != nil {
			gs.failed = append(gs.failed, l.err.Error())
			errs = append(errs, groupErr{msg: l.err.Error(), err: l.err})
		}
		for _, g := range l.groups {
			if where[g.Name] == nil {
				order = append(order, g.Name)
			}
			where[g.Name] = append(where[g.Name], g)
		}
	}
	lines := map[string]def{}
	for _, d := range defs {
		if where[d.Name] == nil {
			order = append(order, d.Name)
		}
		where[d.Name] = append(where[d.Name], d.Group)
		if _, ok := lines[d.Name]; !ok {
			lines[d.Name] = d
		}
	}
	for _, name := range order {
		// The user's hide vmchamp's; each side's collisions are errors.
		var ours, yours []Group
		for _, g := range where[name] {
			if g.Vmchamps() {
				ours = append(ours, g)
			} else {
				yours = append(yours, g)
			}
		}
		ds := yours
		if len(yours) == 0 {
			ds = ours
		} else if len(ours) > 0 {
			gs.hidden = append(gs.hidden, Hidden{Group: ours[0], By: yours[0]})
			for _, o := range ours[1:] {
				errs = append(errs, groupErr{msg: collision(name, ours[0], o)})
			}
		}
		d := lines[name]
		var inL, exL []int
		if ds[0].Line > 0 {
			inL, exL = d.inLines, d.exLines
		}
		rg, ges := compileGroup(ds[0], inL, exL, texts)
		errs = append(errs, ges...)
		for _, o := range ds[1:] {
			msg := collision(name, ds[0], o)
			line := 0
			if o.Line > 0 {
				line = o.Line
			} else if ds[0].Line > 0 {
				line = ds[0].Line
			}
			errs = append(errs, groupErr{line: line, text: texts[line], msg: msg})
			if ds[0].Origin != OriginShipped {
				// vmchamp's own stays what it is; others are broken.
				rg.broken = cmp.Or(rg.broken, msg)
			}
		}
		gs.byName[name] = rg
	}
	return gs, errs
}

// collision is the error of a group a and o both define (both the
// user's, or both vmchamp's).
func collision(name string, a, o Group) string {
	if a.Line > 0 && o.Line > 0 {
		return fmt.Sprintf("%s is defined twice, lines %d and %d: a name means the same everywhere", name, a.Line, o.Line)
	}
	return fmt.Sprintf("%s is defined twice, in %s and %s: a name means the same everywhere, name one differently", name, originText(a.Origin, a.Line), originText(o.Origin, o.Line))
}

// netsCover tells whether every address of bin without bex is in ain
// without aex.
func netsCover(ain, aex, bin, bex []netip.Prefix) bool {
	for _, p := range bin {
		if !regionCovered(p, ain, aex, bex) {
			return false
		}
	}
	return true
}

func regionCovered(p netip.Prefix, ain, aex, bex []netip.Prefix) bool {
	inside := func(q netip.Prefix) bool { return q.Bits() > p.Bits() && p.Contains(q.Addr()) }
	if slices.ContainsFunc(ain, inside) || slices.ContainsFunc(aex, inside) || slices.ContainsFunc(bex, inside) {
		lo, hi := halves(p)
		return regionCovered(lo, ain, aex, bex) && regionCovered(hi, ain, aex, bex)
	}
	// Every network of the lists now holds all of p or none of it.
	holds := func(q netip.Prefix) bool { return q.Bits() <= p.Bits() && q.Contains(p.Addr()) }
	if slices.ContainsFunc(bex, holds) {
		return true
	}
	return slices.ContainsFunc(ain, holds) && !slices.ContainsFunc(aex, holds)
}

// halves are the two halves of p (not a /32).
func halves(p netip.Prefix) (netip.Prefix, netip.Prefix) {
	b := p.Addr().As4()
	v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	v |= 1 << (31 - p.Bits())
	hi := netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
	return netip.PrefixFrom(p.Addr(), p.Bits()+1), netip.PrefixFrom(hi, p.Bits()+1)
}

// portsSub is a without b; both sorted and merged.
func portsSub(a, b []portRange) []portRange {
	out := slices.Clone(a)
	for _, x := range b {
		var next []portRange
		for _, r := range out {
			if x.hi < r.lo || x.lo > r.hi {
				next = append(next, r)
				continue
			}
			if x.lo > r.lo {
				next = append(next, portRange{r.lo, x.lo - 1})
			}
			if x.hi < r.hi {
				next = append(next, portRange{x.hi + 1, r.hi})
			}
		}
		out = next
	}
	return out
}

// portsOverlap tells whether a and b share a port.
func portsOverlap(a, b []portRange) bool {
	for _, x := range a {
		for _, y := range b {
			if x.lo <= y.hi && y.lo <= x.hi {
				return true
			}
		}
	}
	return false
}
