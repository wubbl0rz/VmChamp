package egress

import (
	"fmt"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// wideGroups are vmchamp's groups a machine may never ask for (askrule),
// whatever a group of that name holds: addresses beyond a few names.
var wideGroups = map[string]bool{
	"@internet": true, "@lan": true, "@host": true, "@private": true,
	"@metadata": true, "@cgnat": true, "@link-local": true,
	"@loopback": true, "@multicast": true,
}

// WideGroup tells whether name is one of vmchamp's wide groups
// (@internet, @lan, @host, ...): no machine may ask for one, and the
// filter view asks before one key allows one.
func WideGroup(name string) bool { return wideGroups[name] }

// wildcardDNS are services whose names resolve to any address they
// carry (1-2-3-4.nip.io is 1.2.3.4): a name under one is no narrower
// than an address. A machine may not ask for one, not even one name.
var wildcardDNS = []string{
	"nip.io", "sslip.io", "xip.io", "traefik.me", "localtest.me",
	"lvh.me", "vcap.me", "lacolhost.com", "localho.st", "local.gd",
	"nip.direct", "backname.io", "fuf.me",
}

// sharedParents are domains whose subdomains belong to many customers
// (cloud storage, hosting, CDNs) though the public suffix list does not
// have the domain itself: *.amazonaws.com is everybody's bucket.
var sharedParents = []string{
	"amazonaws.com", "windows.net", "cloudapp.net", "azureedge.net",
	"azurefd.net", "googleusercontent.com", "cloudfunctions.net",
	"run.app", "akamaized.net", "akamaihd.net", "fastly.net",
	"edgekey.net", "edgesuite.net", "b-cdn.net",
}

// under tells whether n is d or a name under d.
func under(n, d string) bool { return n == d || strings.HasSuffix(n, "."+d) }

// Wide tells why r is too wide for a machine to ask for (vmchamp-info
// filter ask), "" when it is narrow: an allow name/https or name/http
// rule for one port (443, @https, 80, @http, 8443), of a name, of
// *.name where name is no public suffix (*.example.com, not *.com,
// *.co.uk or *.github.io), or of a group of names, each of them such,
// that is none of vmchamp's wide groups (@internet, @lan, @host, ...)
// and can be used. Never a deny, an ip/ rule (a name the machine picks
// can point to any address), *, a network or an address group, a range
// or a group of more than one port, a wildcard-DNS service (nip.io): a
// machine is not trusted, it asks only for what a person can see at a
// glance. Only asks use it; the user's own rules are not judged.
func (r *Rule) Wide() string {
	switch {
	case !r.Allow:
		return "only allow rules can be asked for"
	case r.Target == "*":
		return "* (any name) is too wide to ask for"
	case strings.HasPrefix(r.Target, "@") && wideGroups[r.Target]:
		return r.Target + " is too wide to ask for: ask for the names you need"
	case r.tgt.net.IsValid():
		return "a network or address is too wide to ask for: ask for the names you need"
	case r.Kind != KindName:
		return "only name/https and name/http rules can be asked for (an ip/ rule allows whatever address a name points to)"
	case len(r.ports) != 1 || r.ports[0].lo != r.ports[0].hi:
		return fmt.Sprintf("%s is more than one port: ask for one (@https, 443, @http, 80 or the single port you need)", r.Ports)
	}
	if g := r.tgt.group; g != nil {
		switch {
		case g.Kind != GroupName:
			return fmt.Sprintf("%s holds %s, not names: ask for the names you need", r.Target, g.Kind)
		case g.broken != "":
			return fmt.Sprintf("%s cannot be used (%s)", r.Target, g.broken)
		}
		for _, p := range g.names {
			if w := patWide(p); w != "" {
				return fmt.Sprintf("%s holds %s", r.Target, w)
			}
		}
		return ""
	}
	if !r.tgt.isName() {
		return "only names and groups of names can be asked for"
	}
	return patWide(r.tgt.pat)
}

// patWide tells why the name pattern p is too wide, "" if it is not.
func patWide(p namePat) string {
	if p.any {
		return "* (any name), too wide to ask for"
	}
	for _, d := range wildcardDNS {
		if under(p.name, d) {
			return fmt.Sprintf("%s (%s answers with any address it is given), too wide to ask for", p, d)
		}
	}
	if !p.wild {
		return ""
	}
	if !strings.Contains(p.name, ".") {
		return fmt.Sprintf("%s (every name under .%s), too wide to ask for", p, p.name)
	}
	if ps, _ := publicsuffix.PublicSuffix(p.name); ps == p.name {
		return fmt.Sprintf("%s (every site under the public suffix .%s), too wide to ask for", p, p.name)
	}
	for _, d := range sharedParents {
		if under(p.name, d) {
			return fmt.Sprintf("%s (names of many customers of %s), too wide to ask for: ask for the names you need", p, d)
		}
	}
	return ""
}
