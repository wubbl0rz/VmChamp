//go:build vmlive

package e2e

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// TestInternetDNSNoHostNames (security audit LV-3, H2): in network internet
// netd's DNS leaks no name of the host or its LAN. PTRs of the host's
// addresses, its name, name.local (mDNS), _gateway, _outbound, single
// labels and .local of any type (VV-1), and names resolving only to
// private/loopback addresses are NXDOMAIN without answers (UDP and TCP).
// In network all they resolve.
func TestInternetDNSNoHostNames(t *testing.T) {
	for _, b := range []string{"vm", "docker"} {
		t.Run(b, func(t *testing.T) {
			if !slices.Contains(cfg.backends, b) {
				t.Skipf("%s is not in %s", b, envBackends)
			}
			if b == "vm" {
				if err := syscall.Access("/dev/kvm", 6); err != nil {
					t.Skipf("/dev/kvm: %v", err)
				}
			} else if why := engineReady(b); why != "" {
				t.Skipf("%s: %s", b, why)
			}
			m := newMachine(t, machineOpts{backend: b, distro: cfg.distros[0], role: "dnsh", network: "internet"})
			installProbe(t, m)
			m.start(t, buildTimeout)
			gw, _ := netdNet(t, m)
			mark := m.bridgeMark()

			host, _ := os.Hostname()
			host = strings.ToLower(strings.TrimSuffix(host, "."))
			names := []string{"_gateway", "_outbound", "1.0.0.127.in-addr.arpa"}
			if host != "" {
				names = append(names, host, strings.Split(host, ".")[0]+".local")
			}
			// The host's LAN address, and its default gateway if private.
			lan := hostLANAddr()
			for _, s := range []string{lan, hostGateway()} {
				if a, err := netip.ParseAddr(s); err == nil && a.Is4() && (s == lan || a.IsPrivate()) {
					b := a.As4()
					names = append(names, fmt.Sprintf("%d.%d.%d.%d.in-addr.arpa", b[3], b[2], b[1], b[0]))
				}
			}
			for _, name := range names {
				for _, tcp := range []bool{false, true} {
					args := []string{"dns", gw, name}
					if tcp {
						args = append(args, "tcp")
					}
					if strings.HasSuffix(name, ".arpa") {
						args = append(args, "ptr")
					}
					out, ok := probe(t, m, args...)
					if !ok || !strings.Contains(out, "rcode 3, 0 answers") {
						t.Errorf("%s: %s, want NXDOMAIN without answers", name, out)
					} else {
						t.Logf("%s", out)
					}
				}
			}
			// VV-1: single labels of any type stay in netd: an NS or SOA
			// made the host ask LLMNR on its LAN, and NOERROR told that the
			// name exists (_gateway). .local of another type too.
			odd := []struct{ name, qt string }{
				{"_gateway", "ns"}, {"_gateway", "soa"}, {fmt.Sprintf("vmchampnx%d", os.Getpid()), "ns"},
				{"_outbound", "txt"}, {"printer.local", "ns"},
			}
			for _, q := range odd {
				for _, tcp := range []bool{false, true} {
					args := []string{"dns", gw, q.name, q.qt}
					if tcp {
						args = append(args, "tcp")
					}
					out, ok := probe(t, m, args...)
					if !ok || !strings.Contains(out, "rcode 3, 0 answers") {
						t.Errorf("%s %s: %s, want NXDOMAIN without answers", q.name, q.qt, out)
					} else {
						t.Logf("%s %s: %s", q.name, q.qt, out)
					}
				}
			}
			deniedLogged(t, m, mark, "the NXDOMAIN of _gateway", func(log string) bool {
				// Network internet keeps no refusal record: only the log tells.
				return regexp.MustCompile(`deny dns _gateway: .*single-label`).MatchString(log)
			}, func() { probe(t, m, "dns", gw, "_gateway") })

			// H2: a name resolving only to special addresses is NXDOMAIN.
			priv := privateNames(t)
			for _, name := range priv {
				for _, tcp := range []bool{false, true} {
					for _, qt := range []string{"", "aaaa"} {
						args := []string{"dns", gw, name}
						if tcp {
							args = append(args, "tcp")
						}
						if qt != "" {
							args = append(args, qt)
						}
						out, ok := probe(t, m, args...)
						if !ok || !strings.HasSuffix(out, "rcode 3, 0 answers") {
							t.Errorf("%s %s: %s, want NXDOMAIN without answers", name, qt, out)
						} else {
							t.Logf("%s", out)
						}
					}
				}
			}
			if len(priv) > 0 {
				deniedLogged(t, m, mark, "the NXDOMAIN of "+priv[0], func(log string) bool {
					return strings.Contains(log, "deny dns "+priv[0]+": resolves to ")
				}, func() { probe(t, m, "dns", gw, priv[0]) })
			}

			t.Run("public", func(t *testing.T) {
				needInternet(t)
				pub := hostOf(allowedURL())
				for _, tcp := range []bool{false, true} {
					args := []string{"dns", gw, pub}
					if tcp {
						args = append(args, "tcp")
					}
					if out, ok := probe(t, m, args...); !ok || !strings.Contains(out, "rcode 0, ") || strings.Contains(out, " 0 answers") {
						t.Errorf("%s: %s, want answers", pub, out)
					} else {
						t.Logf("%s", out)
					}
				}
			})

			// LV-3 is internet's only: in all the names resolve.
			out := m.must(t, cmdTimeout, "setup", "network=all")
			m.wantNetworkNow(t, "all", "network all", out)
			m.network = "all"
			all := priv
			if host != "" {
				all = append(all, host)
			}
			if _, err := net.LookupHost("_gateway"); err == nil {
				all = append(all, "_gateway") // systemd-resolved's
			}
			if len(all) == 0 {
				t.Errorf("no name to look up in all: no host name, no name of a private address")
			}
			for _, name := range all {
				for _, tcp := range []bool{false, true} {
					args := []string{"dns", gw, name}
					if tcp {
						args = append(args, "tcp")
					}
					out, ok := probe(t, m, args...)
					if !ok || !strings.Contains(out, "rcode 0, ") || strings.Contains(out, " 0 answers") {
						t.Errorf("all: %s: %s, want answers", name, out)
					} else {
						t.Logf("%s", out)
					}
				}
			}
		})
	}
}

// privateNames are names the host resolves only to egress.Special
// addresses, but that netd does not refuse up front (hostOnly), e.g.
// localhost.localdomain via systemd-resolved or nss-myhostname.
func privateNames(t *testing.T) []string {
	var out []string
	for _, name := range []string{"localhost.localdomain"} {
		as, err := net.DefaultResolver.LookupNetIP(context.Background(), "ip", name)
		if err != nil || len(as) == 0 {
			t.Logf("%s: not resolved by the host (%v): not checked", name, err)
			continue
		}
		special := true
		for _, a := range as {
			if egress.Special(a) == "" {
				special = false
			}
		}
		if !special {
			t.Logf("%s: the host resolves it to %v: not checked", name, as)
			continue
		}
		out = append(out, name)
	}
	return out
}
