// Package egress is what a machine may reach outside: the rules of
// network mode filtered (Rules, File), the addresses that are not on the
// internet (Special, HostAddrs), and the policies built of them, which
// netd asks before it dials a destination (Internet, All, and Filter for
// network mode filtered). A denial goes to the log through a Limiter.
//
// A rules file is one list, top to bottom, first match wins, nothing
// matched is denied:
//
//	allow|deny ip/tcp|ip/udp|ip/icmp|name/https|name/http <target>:<ports>
//
// ip/ goes by the destination address (a network with its prefix, an
// address group, or a name: the addresses netd's DNS gave out for it);
// name/ by the name the connection carries (TLS server name, HTTP Host):
// a name, *.name, * or a name group. Ports are mandatory (a port, a
// range or a port group) but for ip/icmp. A rules file has rules only:
// groups come from levels (GroupSource), the user's own from the global
// groups file, as blocks:
//
//	group @office
//	  include 10.10.0.0/16
//	  exclude 10.10.5.0/24
//
// all includes first, then the excludes; a blank line or the next
// group line ends one. A group block in a rules file is an error
// (ErrGroupInRules).
package egress

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Kind is how a rule decides: by address (ip/) or by name (name/).
type Kind uint8

const (
	KindIP   Kind = iota + 1 // ip/: the destination address
	KindName                 // name/: the name the connection carries
)

func (k Kind) String() string {
	if k == KindName {
		return "name"
	}
	return "ip"
}

// Proto is a rule's protocol.
type Proto uint8

const (
	TCP Proto = iota + 1
	UDP
	ICMP
	HTTPS // name/https: TLS, its server name
	HTTP  // name/http: HTTP, its Host
)

func (p Proto) String() string {
	return [...]string{"", "tcp", "udp", "icmp", "https", "http"}[p]
}

func protoOf(s string) Proto {
	switch s {
	case "tcp":
		return TCP
	case "udp":
		return UDP
	case "icmp":
		return ICMP
	}
	return 0
}

// portRange is lo to hi, both in.
type portRange struct{ lo, hi uint16 }

// target is what a rule's target is: a network, a name pattern or a
// group.
type target struct {
	net   netip.Prefix
	pat   namePat
	group *rgroup
}

func (t *target) isName() bool  { return t.pat.any || t.pat.name != "" }
func (t *target) broken() bool  { return t.group != nil && t.group.broken != "" }
func (t *target) isHost() bool  { return t.group != nil && t.group.isHost() }
func (t *target) dynamic() bool { return t.group != nil && t.group.Dynamic }

// isAddr: a network or an address group.
func (t *target) isAddr() bool {
	return t.net.IsValid() || t.group != nil && t.group.Kind == GroupAddr
}

// matchAddr tells whether the address target t takes a, the group entry
// that did, and the exclude that took it out again (ok false).
func (t *target) matchAddr(a netip.Addr, lan func() []netip.Prefix) (ok bool, entry, excl string) {
	if t.net.IsValid() {
		return t.net.Contains(a), "", ""
	}
	return t.group.matchAddr(a, lan)
}

// matchName is matchAddr for a name target and the name n.
func (t *target) matchName(n string) (ok bool, entry, excl string) {
	if t.group != nil {
		return t.group.matchName(n)
	}
	return t.pat.covers(n), "", ""
}

// Rule is one rule of the rules file.
type Rule struct {
	Line   int    // in the file, from 1
	Num    int    // its place among the rules, from 1 (vmchamp filter)
	Text   string // as written (lower case, single spaces), without its comment
	Allow  bool
	Kind   Kind
	Proto  Proto  // TCP, UDP, ICMP (ip/); HTTPS, HTTP (name/)
	Target string // as written: 10.0.0.0/8, example.com, *.example.com, *, @group
	Ports  string // as written: 443, 8000-8100, @https; "" for ip/icmp

	tgt   target
	ports []portRange // sorted, merged; nil for ip/icmp
	// wide: an ip/ allow whose addresses hold all of @internet: every
	// name resolves (its addresses are open anyway, on the rule's own
	// protocol and ports; a name/ allow still takes only the addresses
	// handed out for its own names).
	wide bool
}

// Broken tells why the rule cannot be used as written ("": it can): a
// group of it is broken. As an allow it matches nothing, as a deny
// whatever its protocol and ports take.
func (r *Rule) Broken() string {
	if r.tgt.broken() {
		return r.tgt.group.broken
	}
	return ""
}

// Group is the group of the rule's target, if any.
func (r *Rule) Group() (Group, bool) {
	if r.tgt.group == nil {
		return Group{}, false
	}
	return r.tgt.group.Group, true
}

// portOK tells whether the rule takes port (any for ip/icmp).
func (r *Rule) portOK(port int) bool {
	if r.Proto == ICMP {
		return true
	}
	for _, pr := range r.ports {
		if int(pr.lo) <= port && port <= int(pr.hi) {
			return true
		}
	}
	return false
}

// applies tells whether the rule takes a flow by proto (TCP, UDP, ICMP)
// to port.
func (r *Rule) applies(proto Proto, port int) bool {
	if r.Kind == KindName {
		return proto == TCP && r.portOK(port)
	}
	return r.Proto == proto && r.portOK(port)
}

// Rules are the parsed rules of network mode filtered, in order, with
// the groups they could use.
type Rules struct {
	rules  []Rule
	groups *groupSet
	revs   []uint64 // of the levels read
}

// active is what decides: the rules, in order.
func (rs *Rules) active() []Rule {
	if rs == nil {
		return nil
	}
	return rs.rules
}

// Ref is the rule's name as vmchamp filter numbers it: "3".
func (r *Rule) Ref() string { return strconv.Itoa(r.Num) }

// Label is "rule 3".
func (r *Rule) Label() string { return "rule " + r.Ref() }

// Key is r in one form for every way of writing it, to tell whether two
// rules are the same: the name without a trailing dot, lower case, the
// ports as numbers (443 for @https, 0443 or 443-443), ranges merged.
// Not a rule to write (a port group of several ports gives 80,443).
func (r *Rule) Key() string {
	var b strings.Builder
	if r.Allow {
		b.WriteString("allow ")
	} else {
		b.WriteString("deny ")
	}
	b.WriteString(r.Kind.String() + "/" + r.Proto.String() + " ")
	switch {
	case r.tgt.group != nil:
		b.WriteString(r.tgt.group.Name)
	case r.tgt.net.IsValid():
		b.WriteString(r.tgt.net.String())
	case r.tgt.isName():
		b.WriteString(r.tgt.pat.String())
	default:
		b.WriteString(strings.ToLower(r.Target))
	}
	if r.Proto != ICMP {
		b.WriteString(":" + r.PortNumbers())
	}
	return b.String()
}

// PortNumbers are r's ports as numbers, whatever way written: 443 for
// @https, 80,443 for @web, 1-65535 for @allports; "" for ip/icmp.
func (r *Rule) PortNumbers() string {
	var b strings.Builder
	for i, pr := range mergePorts(r.ports) {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Itoa(int(pr.lo)))
		if pr.hi != pr.lo {
			b.WriteString("-" + strconv.Itoa(int(pr.hi)))
		}
	}
	return b.String()
}

// Len is the number of rules.
func (rs *Rules) Len() int {
	if rs == nil {
		return 0
	}
	return len(rs.rules)
}

// all is the rules, none for nil.
func (rs *Rules) all() []Rule {
	if rs == nil {
		return nil
	}
	return rs.rules
}

// List is a copy of the rules, in order.
func (rs *Rules) List() []Rule {
	return slices.Clone(rs.all())
}

// Groups are the groups the rules could use, of every level, sorted by
// name.
func (rs *Rules) Groups() []Group {
	if rs == nil || rs.groups == nil {
		return nil
	}
	var gs []Group
	for _, g := range rs.groups.byName {
		gs = append(gs, g.Group)
	}
	slices.SortFunc(gs, func(a, b Group) int { return strings.Compare(a.Name, b.Name) })
	return gs
}

// Hidden are vmchamp's groups that groups of the user's of the same
// name hide (the rules use the user's), sorted by name.
func (rs *Rules) Hidden() []Hidden {
	if rs == nil || rs.groups == nil {
		return nil
	}
	hs := slices.Clone(rs.groups.hidden)
	slices.SortFunc(hs, func(a, b Hidden) int { return strings.Compare(a.Group.Name, b.Group.Name) })
	return hs
}

// HiddenOf is the group of vmchamp's that the user's group name hides.
func (rs *Rules) HiddenOf(name string) (Hidden, bool) {
	for _, h := range rs.Hidden() {
		if h.Group.Name == name {
			return h, true
		}
	}
	return Hidden{}, false
}

// Group is the group name (with its @), and why it cannot be used
// ("": it can).
func (rs *Rules) Group(name string) (g Group, broken string, ok bool) {
	if rs == nil || rs.groups == nil {
		return Group{}, "", false
	}
	rg, ok := rs.groups.byName[name]
	if !ok {
		return Group{}, "", false
	}
	return rg.Group, rg.broken, true
}

// GroupMatch tells whether the name group group takes the name n
// (normalised), the include that did, and the exclude that took it out
// again (ok false); false for no group or one of addresses or ports.
func (rs *Rules) GroupMatch(group, n string) (ok bool, entry, excl string) {
	if rs == nil || rs.groups == nil {
		return false, "", ""
	}
	g, found := rs.groups.byName[group]
	if !found || g.Kind != GroupName {
		return false, "", ""
	}
	return g.matchName(n)
}

// LineError is an error of a rules file: of its line Line (Text as
// written, without its comment), or of a group of another level (Line 0).
type LineError struct {
	Line int
	Text string
	Msg  string
	// Err is the error a level of groups gave (Line 0), as it gave it:
	// a *GroupsFileError for a file of groups with errors.
	Err error
}

// Unwrap is Err.
func (e *LineError) Unwrap() error { return e.Err }

func (e *LineError) Error() string {
	switch {
	case e.Line == 0:
		return e.Msg
	case e.Text == "" || strings.HasPrefix(e.Msg, e.Text+": "):
		// The message names the line already.
		return fmt.Sprintf("line %d: %s", e.Line, e.Msg)
	}
	return fmt.Sprintf("line %d: %s: %s", e.Line, e.Text, e.Msg)
}

// Format is a rule line in short, for errors.
const Format = "allow|deny <kind>/<proto> <target>:<ports>, as allow name/https example.com:@https"

// ErrGroupInRules is the error of a group block in a rules file (its
// group line; its include and exclude lines go with it): groups go in
// the global groups file.
var ErrGroupInRules = errors.New("groups go in the global groups file")

// Parse reads a rules file with the groups of srcs (nil: none; vmchamp's
// are Shipped). A bad line is skipped and returned as an error, sorted by
// line (other levels' group errors first, line 0), so it never changes
// what the other lines do. A rule with a broken group stays (Rule.Broken).
func Parse(b []byte, srcs []GroupSource) (*Rules, []error) {
	return parse(b, fetch(srcs), "")
}

// ParseRule reads one rule, without a comment, with the groups of srcs:
// its Text compares with the Text of the rules of a file.
func ParseRule(s string, srcs []GroupSource) (Rule, error) {
	rs, _ := Parse(nil, srcs)
	return rs.ParseLine(s)
}

// ParseLine reads one rule, without a comment, as a line of the file rs
// was read from would be read (its groups too): for vmchamp filter add.
func (rs *Rules) ParseLine(s string) (Rule, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Rule{}, errors.New("a rule is " + Format)
	}
	gs := &groupSet{byName: map[string]*rgroup{}}
	if rs != nil && rs.groups != nil {
		gs = rs.groups
	}
	f, err := lineFields(s)
	if err != nil {
		return Rule{}, err
	}
	switch f[0] {
	case "allow", "deny":
		return parseRule(f, gs)
	case "group", "include", "exclude":
		return Rule{}, errors.New("a rule, not a group line (groups go in the global groups file, vmchamp filter groups): want " + Format)
	}
	return Rule{}, wordError(f)
}

// lineFields are the words of a line (lower case: names are), an
// error if it is not ASCII or has a group name with upper case.
func lineFields(s string) ([]string, error) {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return nil, errors.New("not ASCII, write a name as punycode (xn--...)")
		}
	}
	for i := 0; i < len(s); i++ {
		if s[i] != '@' {
			continue
		}
		j := i + 1
		for j < len(s) && strings.IndexByte("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_", s[j]) >= 0 {
			j++
		}
		if g := s[i:j]; g != strings.ToLower(g) {
			return nil, fmt.Errorf("%s: a group's name is lower case (%s)", g, strings.ToLower(g))
		}
	}
	return strings.Fields(strings.ToLower(s)), nil
}

// reservedWords are kept for a later version.
var reservedWords = map[string]bool{"ssh": true, "git": true, "pull": true, "push": true, "@ipv4": true, "@ipv6": true}

func reservedError(w string) error {
	return fmt.Errorf("%s is reserved for a later version", w)
}

// wordError is the error of a line that starts with none of the words.
func wordError(f []string) error {
	if reservedWords[f[0]] {
		return reservedError(f[0])
	}
	return fmt.Errorf("%s: want allow or deny (%s)", f[0], Format)
}

// parse is Parse with the levels read. origin "": a rules file, whose
// group blocks are errors (ErrGroupInRules); else a groups file (rules in
// it are ParseGroups's to refuse), whose groups get origin and their
// lines (Group.Line).
func parse(b []byte, levels []level, origin string) (*Rules, []error) {
	type raw struct {
		line int
		f    []string
	}
	var (
		defs      []def
		cur       *def
		seenEx    bool
		inRefused bool // a rules file: in a group block, refused at its group line
		rawRule   []raw
		errs      []*LineError
		texts     = map[int]string{}
	)
	fail := func(line int, msg string) {
		errs = append(errs, &LineError{Line: line, Text: texts[line], Msg: msg})
	}
	end := func() {
		if cur != nil {
			defs = append(defs, *cur)
			cur = nil
		}
	}
	for i, line := range strings.Split(string(b), "\n") {
		n := i + 1
		line, _, _ = strings.Cut(line, "#")
		line = strings.TrimSpace(line)
		texts[n] = line
		if line == "" {
			end()
			inRefused = false
			continue
		}
		if origin == "" {
			w := strings.ToLower(strings.Fields(line)[0])
			switch {
			case w == "group":
				inRefused = true
				errs = append(errs, &LineError{Line: n, Msg: ErrGroupInRules.Error(), Err: ErrGroupInRules})
				continue
			case inRefused && (w == "include" || w == "exclude"):
				continue
			case w == "include" || w == "exclude":
				errs = append(errs, &LineError{Line: n, Msg: ErrGroupInRules.Error(), Err: ErrGroupInRules})
				continue
			}
			inRefused = false
		}
		f, err := lineFields(line)
		if err != nil {
			if w, _, _ := strings.Cut(strings.ToLower(line), " "); w != "include" && w != "exclude" {
				end() // a group, allow or deny line ends a group
			}
			fail(n, err.Error())
			if cur != nil {
				// An entry that cannot be read breaks its group.
				cur.Include = append(cur.Include, "")
				cur.inLines = append(cur.inLines, n)
			}
			continue
		}
		switch f[0] {
		case "allow", "deny":
			end()
			rawRule = append(rawRule, raw{n, f})
		case "group":
			end()
			switch {
			case len(f) != 2:
				fail(n, "want group @name, then its include lines")
			case reservedWords[f[1]]:
				fail(n, reservedError(f[1]).Error())
			case !groupName(f[1]):
				fail(n, fmt.Sprintf("%s: a group's name is @ and letters, digits, - or _ (@office)", f[1]))
			default:
				cur, seenEx = &def{Group: Group{Name: f[1], Origin: origin, Line: n}}, false
			}
		case "include", "exclude":
			switch {
			case cur == nil:
				fail(n, f[0]+" outside a group: write it right below a group @name line or its entries (a blank line ends a group)")
			case len(f) != 2:
				fail(n, fmt.Sprintf("want %s and one entry: a line for each", f[0]))
				cur.Include = append(cur.Include, "") // broken
				cur.inLines = append(cur.inLines, n)
			case f[0] == "include" && seenEx:
				fail(n, "a group lists all its includes first, then what it excludes from them")
				cur.Include = append(cur.Include, "") // broken
				cur.inLines = append(cur.inLines, n)
			case f[0] == "include":
				cur.Include = append(cur.Include, f[1])
				cur.inLines = append(cur.inLines, n)
			default:
				seenEx = true
				cur.Exclude = append(cur.Exclude, f[1])
				cur.exLines = append(cur.exLines, n)
			}
		default:
			end()
			fail(n, wordError(f).Error())
		}
	}
	end()
	// An entry already refused above is not refused again.
	refused := map[int]bool{}
	for _, e := range errs {
		refused[e.Line] = true
	}
	for i := range defs {
		for j, l := range defs[i].inLines {
			if refused[l] {
				defs[i].Include[j] = "" // refused: breaks the group, no second error
			}
		}
	}
	gs, gerrs := resolve(levels, defs, texts)
	for _, ge := range gerrs {
		if ge.line != 0 && refused[ge.line] {
			continue
		}
		errs = append(errs, &LineError{ge.line, ge.text, ge.msg, ge.err})
	}
	rs := &Rules{groups: gs}
	for _, l := range levels {
		rs.revs = append(rs.revs, l.rev)
	}
	for _, rr := range rawRule {
		r, err := parseRule(rr.f, gs)
		if err != nil {
			fail(rr.line, err.Error())
			continue
		}
		r.Line, r.Num = rr.line, len(rs.rules)+1
		rs.rules = append(rs.rules, r)
	}
	if len(errs) == 0 {
		return rs, nil
	}
	slices.SortStableFunc(errs, func(a, b *LineError) int { return a.Line - b.Line })
	out := make([]error, len(errs))
	for i, e := range errs {
		out[i] = e
	}
	return rs, out
}

// groupName tells whether s is @ and a name of letters, digits, - and _.
func groupName(s string) bool {
	n, ok := strings.CutPrefix(s, "@")
	if !ok || n == "" || len(n) > 63 {
		return false
	}
	return strings.Trim(n, "abcdefghijklmnopqrstuvwxyz0123456789-_") == ""
}

// parseRule reads the words f of a rule line (allow or deny first).
func parseRule(f []string, gs *groupSet) (Rule, error) {
	r := Rule{Text: strings.Join(f, " "), Allow: f[0] == "allow"}
	if len(f) < 3 {
		if len(f) == 2 && reservedWords[f[1]] {
			return Rule{}, reservedError(f[1])
		}
		return Rule{}, errors.New("a rule is " + Format)
	}
	if reservedWords[f[1]] {
		return Rule{}, reservedError(f[1])
	}
	if (f[1] == "https" || f[1] == "http") && strings.Contains(f[2], "/") {
		return Rule{}, reservedError(f[1] + " host/path")
	}
	if len(f) > 3 {
		return Rule{}, errors.New("one target and one port per rule: write a rule for each")
	}
	k, p, ok := strings.Cut(f[1], "/")
	switch {
	case !ok:
		return Rule{}, fmt.Errorf("%s: want ip/tcp, ip/udp, ip/icmp, name/https or name/http", f[1])
	case k == "ip" && protoOf(p) != 0:
		r.Kind, r.Proto = KindIP, protoOf(p)
	case k == "name" && p == "https":
		r.Kind, r.Proto = KindName, HTTPS
	case k == "name" && p == "http":
		r.Kind, r.Proto = KindName, HTTP
	case k == "name" && protoOf(p) != 0:
		t, ports, _ := strings.Cut(f[2], ":")
		spec := "ip/" + p + " " + t
		if p != "icmp" {
			spec += ":" + cmpOr(ports, "<ports>")
		}
		return Rule{}, fmt.Errorf("name/%s: only https and http carry a name to check; by address: %s", p, spec)
	case k == "ip" && (p == "https" || p == "http"):
		return Rule{}, fmt.Errorf("ip/%s: write name/%s (by name) or ip/tcp (by address)", p, p)
	default:
		return Rule{}, fmt.Errorf("%s: want ip/tcp, ip/udp, ip/icmp, name/https or name/http", f[1])
	}
	t, ports, hasPorts := strings.Cut(f[2], ":")
	r.Target, r.Ports = t, ports
	switch {
	case strings.Contains(ports, ":") || strings.HasPrefix(t, "["):
		return Rule{}, errors.New("IPv4 only: the machine's network has no IPv6")
	case strings.Contains(t, ",") || strings.Contains(ports, ",") || strings.Count(ports, "@") > 1:
		return Rule{}, errors.New("one target and one port per rule: write a rule for each")
	case t == "":
		return Rule{}, errors.New("no target; a rule is " + Format)
	}
	if err := r.parseTarget(t, gs); err != nil {
		return Rule{}, err
	}
	switch {
	case r.Proto == ICMP && hasPorts:
		return Rule{}, errors.New("ip/icmp has no ports")
	case r.Proto == ICMP:
	case !hasPorts || ports == "":
		return Rule{}, fmt.Errorf("no port: write %s:<port>, a range as 8000-8100 or a port group (@https, @allports)", t)
	default:
		var err error
		if r.ports, err = parsePorts(ports, gs); err != nil {
			return Rule{}, err
		}
	}
	r.wide = r.Kind == KindIP && r.Allow && r.tgt.internet()
	return r, nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// parseTarget reads the target t of r (its Kind set).
func (r *Rule) parseTarget(t string, gs *groupSet) error {
	if strings.HasPrefix(t, "@") {
		if reservedWords[t] {
			return reservedError(t)
		}
		g, ok := gs.byName[t]
		if !ok {
			if len(gs.failed) > 0 {
				// Maybe one of a level that did not read: never open.
				g = &rgroup{Group: Group{Name: t}, broken: fmt.Sprintf("%s: no such group, and %s", t, strings.Join(gs.failed, "; "))}
				r.tgt.group = g
				return nil
			}
			return &UnknownGroupError{t}
		}
		switch {
		case g.broken != "":
		case g.Kind == GroupPort:
			return fmt.Errorf("%s is a group of ports: they go after the : (%s:%s)", t, "<target>", t)
		case r.Kind == KindName && g.Kind == GroupAddr:
			return fmt.Errorf("%s is a group of addresses, which carry no name to check: ip/tcp %s:<ports>", t, t)
		case r.Kind == KindIP && g.Kind == GroupName && len(g.Exclude) > 0:
			return fmt.Errorf("%s excludes names, which ip/ rules cannot do (addresses are shared, a CDN's serve many names): use it in name/ rules, or a group without excludes", t)
		}
		r.tgt.group = g
		return nil
	}
	if strings.Contains(t, "/") && r.Kind == KindName {
		if _, err := netip.ParsePrefix(t); err != nil {
			return reservedError("https host/path")
		}
	}
	p, err := parseNet(t)
	switch {
	case err != nil:
		return err
	case p.IsValid() && r.Kind == KindName:
		return fmt.Errorf("%s is an address, which carries no name to check (clients send no TLS server name for one): ip/tcp %s:<ports>", t, t)
	case p.IsValid():
		r.tgt.net = p
		return nil
	}
	switch t {
	case "any":
		if r.Kind == KindIP {
			return errors.New("any: write 0.0.0.0/0 (every address) or @internet (the internet only)")
		}
		return errors.New("any: write * (any name)")
	case "lan", "host":
		return fmt.Errorf("%s: a single-label name; the group is @%s", t, t)
	}
	n, err := parseName(t, r.Kind == KindName)
	if err != nil {
		return err
	}
	r.tgt.pat = n
	return nil
}

// UnknownGroupError is the error of a rule that uses a group no level
// defines.
type UnknownGroupError struct{ Name string }

func (e *UnknownGroupError) Error() string {
	return e.Name + ": no such group (vmchamp filter groups lists them)"
}

// parseNet reads a network with its prefix; neither p nor an error: s
// is no address.
func parseNet(s string) (netip.Prefix, error) {
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		switch {
		case err != nil:
			if a, _, _ := strings.Cut(s, "/"); isAddr(a) {
				return netip.Prefix{}, fmt.Errorf("%s: not a network (a prefix from 0 to 32: 10.0.0.0/8)", s)
			}
			return netip.Prefix{}, fmt.Errorf("%s: not a network", s)
		case !p.Addr().Is4():
			return netip.Prefix{}, errors.New("IPv4 only: the machine's network has no IPv6")
		case p.Masked() != p:
			return netip.Prefix{}, fmt.Errorf("%s: not a network address, did you mean %s?", s, p.Masked())
		}
		return p, nil
	}
	if a, err := netip.ParseAddr(s); err == nil {
		if !a.Is4() {
			return netip.Prefix{}, errors.New("IPv4 only: the machine's network has no IPv6")
		}
		return netip.Prefix{}, fmt.Errorf("%s: an address needs its prefix: %s/32 for the address, or a network as 10.0.0.0/8", s, s)
	}
	return netip.Prefix{}, nil
}

func isAddr(s string) bool {
	_, err := netip.ParseAddr(s)
	return err == nil
}

// isName tells whether s is a plain name (normName's), no pattern.
func isName(s string) bool {
	_, ok := normName(s)
	return ok
}

// parseName reads a name, *.name, or (anyOK) *.
func parseName(s string, anyOK bool) (namePat, error) {
	if s == "*" {
		if !anyOK {
			return namePat{}, errors.New("*: ip/ rules take an address, 0.0.0.0/0 for every one; * (any name) is for name/ rules")
		}
		return namePat{any: true}, nil
	}
	var p namePat
	if h, ok := strings.CutPrefix(s, "*."); ok {
		if strings.Contains(h, "*") {
			return namePat{}, fmt.Errorf("%s: a wildcard is *. once, at the start (*.example.com: its subdomains, any depth)", s)
		}
		s, p.wild = h, true
	}
	if strings.Contains(s, "/") {
		return namePat{}, reservedError("https host/path")
	}
	n, ok := normName(s)
	if !ok {
		return namePat{}, fmt.Errorf("%s: not a name, a network (with its prefix) or a group", s)
	}
	// The resolver may add search domains to a name without a dot.
	if !p.wild && !strings.Contains(n, ".") {
		return namePat{}, fmt.Errorf("%s: a single-label name: write the full name", s)
	}
	p.name = n
	return p, nil
}

// parsePorts reads a port, a range or a port group.
func parsePorts(s string, gs *groupSet) ([]portRange, error) {
	if strings.HasPrefix(s, "@") {
		if reservedWords[s] {
			return nil, reservedError(s)
		}
		g, ok := gs.byName[s]
		switch {
		case !ok:
			return nil, &UnknownGroupError{s}
		case g.broken != "":
			return nil, fmt.Errorf("%s cannot be used: %s", s, g.broken)
		case g.Kind != GroupPort:
			return nil, fmt.Errorf("%s is a group of %s: after the : go ports (443, 8000-8100, @https)", s, g.Kind)
		}
		return g.ports, nil
	}
	pr, err := parsePortRange(s)
	if err != nil {
		return nil, err
	}
	return []portRange{pr}, nil
}

// parsePortRange reads 22 or 8000-8100.
func parsePortRange(s string) (portRange, error) {
	lo, hi, isRange := strings.Cut(s, "-")
	pr := portRange{uint16(ParsePort(lo)), 0}
	pr.hi = pr.lo
	if isRange {
		pr.hi = uint16(ParsePort(hi))
	}
	if pr.lo == 0 || pr.hi == 0 {
		return portRange{}, fmt.Errorf("port %s: 1 to 65535, a range as 8000-8100 or a port group (@https)", s)
	}
	if pr.lo > pr.hi {
		return portRange{}, fmt.Errorf("port range %s: the lower port first", s)
	}
	return pr, nil
}

// mergePorts sorts prs and joins those that touch.
func mergePorts(prs []portRange) []portRange {
	prs = slices.Clone(prs)
	slices.SortFunc(prs, func(a, b portRange) int { return int(a.lo) - int(b.lo) })
	var out []portRange
	for _, pr := range prs {
		if k := len(out); k > 0 && int(pr.lo) <= int(out[k-1].hi)+1 {
			out[k-1].hi = max(out[k-1].hi, pr.hi)
			continue
		}
		out = append(out, pr)
	}
	return out
}

// ParsePort is the decimal port s, 0 if it is none.
func ParsePort(s string) int {
	if s == "" || len(s) > 5 || strings.Trim(s, "0123456789") != "" {
		return 0
	}
	p, _ := strconv.Atoi(s)
	if p > 65535 {
		return 0
	}
	return p
}

// normName is h lowercased without a trailing dot, if it is a host name:
// LDH labels (and _), ASCII only, the last label not all digits (that
// would be an IP address, in some form).
func normName(h string) (string, bool) {
	h = strings.TrimSuffix(h, ".")
	if h == "" || len(h) > 253 {
		return "", false
	}
	h = strings.ToLower(h)
	labels := strings.Split(h, ".")
	for _, l := range labels {
		if len(l) == 0 || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return "", false
		}
		for i := 0; i < len(l); i++ {
			c := l[i]
			if !('a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-' || c == '_') {
				return "", false
			}
		}
	}
	if strings.Trim(labels[len(labels)-1], "0123456789") == "" {
		return "", false
	}
	return h, true
}

// portSpec is how a suggestion writes port: its shipped group if it has
// one of its own, else the number.
func portSpec(port int) string {
	switch port {
	case 22:
		return "@ssh"
	case 53:
		return "@dns"
	case 80:
		return "@http"
	case 443:
		return "@https"
	}
	return strconv.Itoa(port)
}

// Suggest is the rule that would allow what was refused: kind "dns" (a
// name netd's DNS refused), "tcp", "udp" or "icmp" to name (the name
// the flow carried or its address was given out for; "": none) at addr
// (an IPv4 address, or "host": the host alias) and port. A name on 443
// gets name/https, on 80 name/http, anything else an ip/ rule (a name's
// addresses, or the address /32); a name netd's DNS refused name/https.
// "" if no rule can take it.
func Suggest(kind, name, addr string, port int) string {
	return suggest(kind, name, addr, port, 0)
}

// SuggestCarried is Suggest for a tcp flow that carried name as carried
// (WhatTLS, WhatHTTP; "": by its port): a TLS server name on any port
// gets name/https, an HTTP Host name/http.
func SuggestCarried(kind, name, addr string, port int, carried string) string {
	var c Proto
	switch {
	case name == "":
	case carried == WhatTLS:
		c = HTTPS
	case carried == WhatHTTP:
		c = HTTP
	}
	return suggest(kind, name, addr, port, c)
}

// HostName tells a name of the host as other tools have it
// (host.docker.internal, host.containers.internal): in a machine the
// host is @host, at its address (vmchamp-info), not a name netd's DNS
// answers.
func HostName(name string) bool {
	return strings.HasPrefix(name, "host.") && strings.HasSuffix(name, ".internal")
}

// shippedOnly are no rules with vmchamp's fixed groups, for suggestions.
var shippedOnly = sync.OnceValue(func() *Rules {
	rs, _ := Parse(nil, []GroupSource{Shipped(nil, "")})
	return rs
})

// suggest is Suggest; carried (HTTPS, HTTP) is what a tcp flow carried
// the name in, 0: by its port (443, 80), TCP: none (ip/tcp).
func suggest(kind, name, addr string, port int, carried Proto) string {
	tgt := name
	if tgt == "" {
		switch {
		case addr == "host":
			tgt = "@host"
		case isAddr(addr):
			tgt = addr + "/32"
		}
	}
	if kind == "tcp" && name != "" && carried == 0 {
		carried = map[int]Proto{443: HTTPS, 80: HTTP}[port]
	}
	var s string
	switch {
	case tgt == "" || HostName(name):
		return ""
	case name != "" && !isName(name):
		// A name the machine sent: only a plain one becomes a rule,
		// never a pattern (*, *.com) that would allow more than it.
		return ""
	case kind == "dns":
		s = "allow name/https " + name + ":@https"
	case kind == "icmp":
		s = "allow ip/icmp " + tgt
	case kind == "tcp" && name != "" && (carried == HTTPS || carried == HTTP):
		s = fmt.Sprintf("allow name/%s %s:%s", carried, name, portSpec(port))
	case kind == "tcp" || kind == "udp":
		s = fmt.Sprintf("allow ip/%s %s:%s", kind, tgt, portSpec(port))
	default:
		return ""
	}
	r, err := shippedOnly().ParseLine(s)
	if err != nil {
		return ""
	}
	return r.Text // as the rules read it (a name in lower case)
}
