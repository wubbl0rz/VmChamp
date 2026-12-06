package egress

// Network mode filtered, in netd: the guest has a network card, and
// netd decides each flow by the project's rules (Rules), first match
// wins. Names work through netd's own DNS, which answers only the names
// the allow rules mention (or every name, under an allow rule open to
// the whole internet) and remembers which addresses it handed out for
// which name. An ip/ rule matches by the destination address: a
// network, an address group, or a name's addresses (those handed out
// for it). A name/ rule matches a tcp flow on its ports by the name its
// first bytes carry: name/https a TLS server name, name/http an HTTP
// Host; an allow only on an address handed out for a name it takes. No proxy,
// nothing set up in the guest.

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// AnswerTTL is the TTL of the addresses netd's DNS hands out: short,
	// so that the guest asks again soon, which keeps them open (holdFor).
	AnswerTTL = 30 * time.Second
	// holdFor is how long an address handed out for a name stays open
	// for it after the last answer that had it: much longer than
	// AnswerTTL, for caches that do not honor it (JVMs, programs that
	// resolve once). An open connection is never cut.
	holdFor = 15 * time.Minute
)

// maxHeld bounds the addresses remembered (address and name pairs); the
// ones that expire first go first. A var for tests.
var maxHeld = 8192

// maxPerName bounds the addresses one name answers with and keeps held:
// a name that answers with hundreds (or new ones on every lookup)
// cannot push other names' addresses out of maxHeld. Its own that
// expire first go first. A var for tests.
var maxPerName = 32

// lanEvery is how long Filter keeps the host's networks.
var lanEvery = time.Second

// Need is what a flow needs before it is dialed.
type Need int

const (
	Pass     Need = iota // nothing more: dial
	PeekTLS              // a TLS ClientHello whose server name the rules allow
	PeekHTTP             // an HTTP request whose Host the rules allow
	// PeekAny: a TLS ClientHello or an HTTP request whose name the rules
	// allow; else (other bytes, nothing sent first) the rules decide
	// without a name, as FlowName with what "".
	PeekAny
)

// The whats of FlowName: the name a flow carries.
const (
	WhatTLS  = "TLS server name"
	WhatHTTP = "HTTP Host"
)

// held is an address handed out for a name.
type held struct {
	addr netip.Addr
	name string
}

// Filter is the Policy of network mode filtered in netd.
type Filter struct {
	rules func() *Rules
	host  *internet
	lan   func() []netip.Prefix
	now   func() time.Time

	mu      sync.Mutex
	held    map[held]time.Time // until when
	lanAt   time.Time
	lanNets []netip.Prefix
}

// NewFilter filters by rules (nil, or nil from it: nothing passes); lan
// gives the host's networks (@lan; nil: none). The host's 127.0.0.1
// (@host) is the loopback address netd dials for its host alias.
func NewFilter(rules func() *Rules, lan func() []netip.Prefix) *Filter {
	return &Filter{rules: rules, lan: lan, host: &internet{addrs: hostAddrs}, now: time.Now, held: map[held]time.Time{}}
}

func (f *Filter) get() *Rules {
	if f.rules == nil {
		return nil
	}
	return f.rules()
}

// lanOf is the host's networks, read at most once per lanEvery.
func (f *Filter) lanOf() []netip.Prefix {
	if f.lan == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if now := time.Now(); f.lanAt.IsZero() || now.Sub(f.lanAt) >= lanEvery {
		f.lanAt, f.lanNets = now, f.lan()
	}
	return f.lanNets
}

// NameAnswer is how netd's DNS answers a question.
type NameAnswer struct {
	Name    string // normalised (lowercase, no trailing dot); not allowed: the name a service name is under, for the log
	Allowed bool
	// Service: a name of a service under an allowed one
	// (_http._tcp.deb.debian.org, apt's SRV), which gets an empty answer.
	Service bool
	Why     string // not allowed: why, for the log
	// Rule is the deny rule that refused it (Why says so), 0 if none
	// allowed it; RuleText its text. DNS goes by the allow rules alone
	// (Rules.Resolves), so it is 0 for now.
	Rule     int
	RuleText string
}

// resolves tells whether netd's DNS answers for name by r: an allow
// rule that mentions it (a name, *.name, *, a name group; ip/ or name/)
// or an ip/ allow open to the whole internet (its addresses are open
// anyway on its protocol and ports; no name/ rule takes them for that).
func (r *Rule) resolves(name string) bool {
	if !r.Allow || r.tgt.broken() {
		return false
	}
	if r.wide {
		return true
	}
	if r.tgt.isAddr() {
		return false
	}
	ok, _, _ := r.tgt.matchName(name)
	return ok
}

// Resolves tells whether netd's DNS answers for name (normalised) under
// rs: an allow rule mentions it, or one is open to the whole internet.
// A deny rule changes nothing here: it decides the flows.
func (rs *Rules) Resolves(name string) bool {
	all := rs.active()
	for i := range all {
		if all[i].resolves(name) {
			return true
		}
	}
	return false
}

// Name tells how netd's DNS answers a question for name (Resolves).
func (f *Filter) Name(name string) NameAnswer {
	n, ok := normName(name)
	if !ok {
		return NameAnswer{Name: strings.ToLower(strings.TrimSuffix(name, ".")), Why: "not a name"}
	}
	under := n
	for strings.HasPrefix(under, "_") && strings.Contains(under, ".") {
		_, under, _ = strings.Cut(under, ".")
	}
	if f.get().Resolves(under) {
		return NameAnswer{Name: n, Allowed: true, Service: under != n}
	}
	return NameAnswer{Name: under, Why: "no rule allows it"}
}

// ruleWhy is a denial by r, for the log.
func ruleWhy(r *Rule) string {
	return fmt.Sprintf("%s: %s", r.Label(), r.Text)
}

// Answer records that netd's DNS hands addrs out for name (allowed,
// normalised by Name) and returns those it may; dropped is why the first
// it may not was left out ("": none was): one of the host's, or a
// Special address that no allow ip/ rule for addresses covers (a name
// whose DNS the guest's side steers, as *.nip.io, could point at
// either).
func (f *Filter) Answer(name string, addrs []netip.Addr) (keep []netip.Addr, dropped string) {
	rs := f.get()
	for _, a := range addrs {
		a = a.Unmap().WithZone("")
		if r := f.refuseAnswer(rs, a); r != "" {
			if dropped == "" {
				dropped = fmt.Sprintf("%s, %s", a, r)
			}
			continue
		}
		if !slices.Contains(keep, a) && len(keep) < maxPerName {
			keep = append(keep, a)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	until := f.now().Add(holdFor)
	for _, a := range keep {
		k := held{a, name}
		if _, ok := f.held[k]; !ok && len(f.held) >= maxHeld {
			f.prune()
		}
		f.held[k] = until
	}
	f.capName(name)
	return keep, dropped
}

// capName drops name's held addresses that expire first until it has
// at most maxPerName (those of its last answer expire last). f.mu held.
func (f *Filter) capName(name string) {
	var mine []held
	for k := range f.held {
		if k.name == name {
			mine = append(mine, k)
		}
	}
	if len(mine) <= maxPerName {
		return
	}
	slices.SortFunc(mine, func(a, b held) int { return f.held[a].Compare(f.held[b]) })
	for _, k := range mine[:len(mine)-maxPerName] {
		delete(f.held, k)
	}
}

// refuseAnswer is why a may not be in an answer ("": it may): the
// rebinding guard.
func (f *Filter) refuseAnswer(rs *Rules, a netip.Addr) string {
	if !a.Is4() {
		return "not IPv4"
	}
	if a.IsLoopback() {
		return "a loopback address"
	}
	if r := f.host.hostAddr(a); r != "" {
		return r
	}
	sp := Special(a)
	if sp == "" || rs.opens(a, f.lanOf) {
		return ""
	}
	return sp
}

// opens tells whether an allow ip/ rule for addresses (a network, an
// address group but @host) takes a, at any protocol or port.
func (rs *Rules) opens(a netip.Addr, lan func() []netip.Prefix) bool {
	all := rs.active()
	for i := range all {
		r := &all[i]
		if !r.Allow || r.Kind != KindIP || !r.tgt.isAddr() || r.tgt.broken() || r.tgt.isHost() {
			continue
		}
		if ok, _, _ := r.tgt.matchAddr(a, lan); ok {
			return true
		}
	}
	return false
}

// Opens tells whether an allow ip/ rule for addresses (a network, an
// address group; @lan: lan, the host's networks) covers a, at any
// protocol or port, in any place: what the LAN check at a machine's
// start leaves out.
func (rs *Rules) Opens(a netip.Addr, lan []netip.Prefix) bool {
	return rs.opens(a, func() []netip.Prefix { return lan })
}

// prune drops what expired, and if that is not enough the pair that
// expires first. f.mu held.
func (f *Filter) prune() {
	now := f.now()
	var first held
	var firstAt time.Time
	for k, t := range f.held {
		switch {
		case !t.After(now):
			delete(f.held, k)
		case firstAt.IsZero() || t.Before(firstAt):
			first, firstAt = k, t
		}
	}
	if len(f.held) >= maxHeld && !firstAt.IsZero() {
		delete(f.held, first)
	}
}

// names are the names a was handed out for lately, sorted.
func (f *Filter) names(a netip.Addr) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()
	var ns []string
	for k, t := range f.held {
		if k.addr == a && t.After(now) {
			ns = append(ns, k.name)
		}
	}
	slices.Sort(ns)
	return ns
}

// HeldAddr is an address netd's DNS handed out for a name, still open
// for it (HoldFor after the last answer that had it).
type HeldAddr struct {
	Name     string
	Addr     netip.Addr
	Answered time.Time // the last answer that had it
	Until    time.Time // open for the name's rules until then
}

// HoldFor is how long an address handed out for a name stays open for
// it after the last answer that had it.
const HoldFor = holdFor

// Held are the addresses handed out lately (not expired), by name, the
// most recently answered first; at most maxHeld.
func (f *Filter) Held() []HeldAddr {
	f.mu.Lock()
	now := f.now()
	out := make([]HeldAddr, 0, len(f.held))
	for k, t := range f.held {
		if t.After(now) {
			out = append(out, HeldAddr{Name: k.name, Addr: k.addr, Answered: t.Add(-holdFor), Until: t})
		}
	}
	f.mu.Unlock()
	slices.SortFunc(out, func(a, b HeldAddr) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		if c := b.Until.Compare(a.Until); c != 0 {
			return c
		}
		return a.Addr.Compare(b.Addr)
	})
	return out
}

// flow is what the rules see of a flow.
type flow struct {
	proto Proto // TCP, UDP or ICMP
	addr  netip.Addr
	port  int
	names []string // the names addr was handed out for
	// peeked: what the flow carries is known: carried (HTTPS for a TLS
	// server name, HTTP for a Host) and name; carried 0: no name
	// (neither, or nothing came).
	peeked  bool
	carried Proto
	name    string
}

// verdict is what the rules say of a flow.
type verdict int

const (
	vDeny verdict = iota
	vAllow
	vPeek // a name/ rule decides by the name the flow carries
)

// step is what a rule did with a flow, for Explain.
type step struct {
	rule  *Rule
	entry string // the group entry that took the target
	excl  string // the exclude that took it out again
}

// decide walks the rules for fl: the first that matches decides (r nil:
// none did, denied). Before the peek a name/ rule may match or not; a
// peek is needed unless the rule that decides either way has its
// verdict. tls and http: what the name/ rules that need a peek check.
func (f *Filter) decide(rs *Rules, fl flow) (v verdict, r *Rule, tls, http bool) {
	var peek *Rule          // the first name/ rule that needs the name
	var allows, denies bool // the verdicts of those
	v, st := walk(rs, fl, f.lanOf, func(r *Rule) {
		if peek == nil {
			peek = r
		}
		allows, denies = allows || r.Allow, denies || !r.Allow
		tls, http = tls || r.Proto == HTTPS, http || r.Proto == HTTP
	}, nil)
	if peek == nil || v == vAllow && !denies || v == vDeny && !allows {
		return v, st.rule, false, false
	}
	return vPeek, peek, tls, http
}

// walk is decide's walk: unsure gets a name/ rule that needs the name
// the flow carries while it is not known; excluded (nil: none) a rule
// whose target took the flow but for an exclude of its group. The step
// is the deciding rule's (rule nil: none did).
func walk(rs *Rules, fl flow, lan func() []netip.Prefix, unsure func(*Rule), excluded func(step)) (verdict, step) {
	all := rs.active()
	loop := fl.addr.IsLoopback() // the host, for @host only
	for i := range all {
		r := &all[i]
		if !r.applies(fl.proto, fl.port) {
			continue
		}
		t := &r.tgt
		if t.broken() {
			// Never open: an allow takes nothing, a deny everything.
			if !r.Allow {
				return vDeny, step{rule: r}
			}
			continue
		}
		var ok bool
		var entry, excl string
		switch {
		case r.Kind == KindIP && t.isAddr():
			if loop != t.isHost() {
				continue
			}
			ok, entry, excl = t.matchAddr(fl.addr, lan)
		case loop:
			continue
		case r.Kind == KindIP:
			// A name's addresses: those handed out for it.
			for _, n := range fl.names {
				e, x := "", ""
				if ok, e, x = t.matchName(n); ok {
					entry, excl = e, ""
					break
				}
				if x != "" && excl == "" {
					entry, excl = e, x
				}
			}
		default: // name/
			switch {
			case r.Allow && len(fl.names) == 0:
				// An allow takes only an address handed out for a name.
				continue
			case !fl.peeked:
				if !r.Allow || heldFor(t, fl.names) {
					unsure(r)
				}
				continue
			case fl.carried != r.Proto:
				continue
			}
			ok, entry, excl = t.matchName(fl.name)
			if ok && r.Allow && !heldFor(t, fl.names) {
				// An allow takes only an address handed out for a name
				// this rule takes (not for another allowed name, nor for
				// any name a wide ip/ rule made netd answer): the flow
				// may carry another name of the rule (a CDN's address
				// serves many), never reach an address the rule did not
				// hand out.
				ok, entry = false, ""
			}
		}
		if !ok {
			if excl != "" && excluded != nil {
				excluded(step{r, entry, excl})
			}
			continue
		}
		if r.Allow {
			return vAllow, step{rule: r, entry: entry}
		}
		return vDeny, step{rule: r, entry: entry}
	}
	return vDeny, step{}
}

// heldFor tells whether one of names (those an address was handed out
// for) is a name t takes.
func heldFor(t *target, names []string) bool {
	for _, n := range names {
		if ok, _, _ := t.matchName(n); ok {
			return true
		}
	}
	return false
}

// Flow tells what a guest flow to ap by proto ("tcp", "udp", "icmp")
// needs, or why it is refused (a Denied, which does not repeat ap). The
// loopback address is the host (netd dials it for its host alias), which
// only rules for @host reach; the host's own addresses are refused. Then
// the first rule that matches decides; a name/ rule needs a peek at the
// name the flow carries first (PeekTLS on 443 if only name/https rules
// need it, PeekHTTP on 80 if only name/http rules do, else PeekAny),
// which FlowName then checks.
func (f *Filter) Flow(ap netip.AddrPort, proto string) (Need, error) {
	if err := checkProto(proto); err != nil {
		return 0, err
	}
	fl, err := f.flowOf(ap, proto)
	if err != nil {
		return 0, err
	}
	v, r, tls, http := f.decide(f.get(), fl)
	switch v {
	case vAllow:
		return Pass, nil
	case vPeek:
		switch {
		case fl.port == 443 && !http:
			return PeekTLS, nil
		case fl.port == 80 && !tls:
			return PeekHTTP, nil
		}
		return PeekAny, nil
	}
	return 0, f.denied(fl, r)
}

// flowOf is the flow to ap by proto, or why it is refused before any rule.
func (f *Filter) flowOf(ap netip.AddrPort, proto string) (flow, error) {
	a := ap.Addr().Unmap().WithZone("")
	fl := flow{proto: protoOf(proto), addr: a, port: int(ap.Port())}
	if !a.Is4() {
		return fl, Denied("not IPv4")
	}
	if !a.IsLoopback() {
		if r := f.host.hostAddr(a); r != "" {
			return fl, Denied(r + " (the host is reached as @host, at the machine's host address)")
		}
		fl.names = f.names(a)
	}
	return fl, nil
}

// suggestFor is the rule that would allow fl, for refusals.
func suggestFor(fl flow) string {
	addr := fl.addr.String()
	if fl.addr.IsLoopback() {
		addr = "host"
	}
	switch {
	case fl.peeked && fl.carried != 0:
		return suggest("tcp", fl.name, addr, fl.port, fl.carried)
	case fl.peeked && len(fl.names) > 0:
		// Carried no name: the addresses of the name.
		return fmt.Sprintf("allow ip/tcp %s:%s", fl.names[0], portSpec(fl.port))
	case fl.peeked:
		return suggest("tcp", "", addr, fl.port, 0)
	case len(fl.names) > 0 && (fl.proto != TCP || fl.port != 80 && fl.port != 443):
		// Off 80 and 443 not by a name: ip/ with the name's addresses.
		return suggest(fl.proto.String(), fl.names[0], addr, fl.port, TCP)
	case len(fl.names) > 0:
		return suggest(fl.proto.String(), fl.names[0], addr, fl.port, 0)
	}
	return suggest(fl.proto.String(), "", addr, fl.port, 0)
}

// denied is the refusal of fl: by rule r, or by no rule.
func (f *Filter) denied(fl flow, r *Rule) error {
	if r != nil {
		return refusal(ruleWhy(r), r, "", "", fl.names)
	}
	why := "no rule allows it"
	switch {
	case fl.addr.IsLoopback():
		why += fmt.Sprintf(" (the host: %s would)", suggestFor(fl))
	case len(fl.names) > 0:
		why += fmt.Sprintf(" (%s: %s would)", strings.Join(fl.names, ", "), suggestFor(fl))
	case Special(fl.addr) != "":
		why += ", " + Special(fl.addr)
	default:
		why += ", nor did netd's DNS give the address out for a name"
	}
	return refusal(why, nil, "", "", fl.names)
}

// FlowName checks the name what (WhatTLS, WhatHTTP) a flow to ap
// carries, once Flow said PeekTLS, PeekHTTP or PeekAny: the rules
// decide again, now with the name. A name/ allow takes the flow only if
// ap's address was handed out for a name that rule takes, not
// necessarily the one carried: a CDN's address serves many.
// what "" (or name ""): the flow carries no name (its first bytes were
// neither, or none came): only ip/ rules can take it.
func (f *Filter) FlowName(ap netip.AddrPort, what, name string) error {
	fl, err := f.flowOf(ap, "tcp")
	if err != nil {
		return err
	}
	fl.peeked = true
	if n, ok := normName(name); ok {
		fl.name = n
		switch what {
		case WhatTLS:
			fl.carried = HTTPS
		case WhatHTTP:
			fl.carried = HTTP
		}
	}
	if fl.carried == 0 {
		fl.name = ""
	}
	v, r, _, _ := f.decide(f.get(), fl)
	switch {
	case v == vAllow:
		return nil
	case r != nil && fl.carried == 0:
		return f.denied(fl, r)
	case r != nil:
		return refusal(fmt.Sprintf("%s %s: %s", what, fl.name, ruleWhy(r)), r, fl.name, what, fl.names)
	case fl.carried == 0 && what != "":
		return refusal(fmt.Sprintf("no rule allows it, and it carries no %s (%s would)", what, suggestFor(fl)), nil, "", "", fl.names)
	case fl.carried == 0:
		return f.denied(fl, nil)
	}
	return refusal(fmt.Sprintf("%s %s: no rule allows it (%s would)", what, fl.name, suggestFor(fl)), nil, fl.name, what, fl.names)
}

// VetAddr is Flow for netd's Policy: nil if the flow may go on (maybe
// after a peek).
func (f *Filter) VetAddr(ap netip.AddrPort, proto string) error {
	_, err := f.Flow(ap, proto)
	return err
}
