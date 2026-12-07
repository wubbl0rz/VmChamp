package main

// The network modes' checks. Network mode closed (settings' network):
// the machine has no network of its own; start checks that before
// anything in the machine wants the network (startNetwork), status shows
// it (isolationStatus). internet and filtered are netd's, which keeps out
// the LAN and the host (checkNoLAN); filtered lets through only what
// the project's network rules allow (egress.Filter), whose file status
// reads (rulesStatus).

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// probe runs script with sh -c as root in the running machine vm, within
// timeout, and returns its exit code and what it printed, stdout and
// stderr. err is for the exec itself failing, not the script.
func probe(ctx context.Context, b engine.Backend, vm, script string, timeout time.Duration) (code int, out string, err error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	buf := engine.HeadBuffer{Max: probeMax}
	err = b.Exec(ctx, io.Discard, vm, engine.ExecOptions{Command: []string{"sh", "-c", script}, Stdout: &buf, Stderr: &buf})
	var xe *engine.ExecError
	if errors.As(err, &xe) {
		return xe.Code, strings.TrimSpace(buf.String()), nil
	}
	if err != nil {
		return -1, strings.TrimSpace(buf.String()), err
	}
	return 0, strings.TrimSpace(buf.String()), nil
}

// probeMax is what probe keeps of a probe's output: the machine's root
// may make it endless.
const probeMax = 16 << 10

// egressTimeout bounds plan.EgressProbe (3s per try, in parallel) and
// the exec around it.
const egressTimeout = 20 * time.Second

// egressResult is what plan.EgressProbe's code and output mean for the
// machine name: nil if nothing got out; leak if something did (what it
// printed in the error); else the error of a probe that could not tell.
func egressResult(name string, code int, out string, err error) (leak bool, _ error) {
	switch {
	case err != nil:
		return false, fmt.Errorf("checking that %s is isolated: %w", name, err)
	case code == 0:
		return false, nil
	case code == 1:
		return true, fmt.Errorf("%s reaches the network directly (%s): not isolated, stopped", name, oneLine(out))
	case code == 2:
		return false, fmt.Errorf("cannot check that %s is isolated (%s): it lacks a tool of the base, %s replaces it", name, oneLine(out), ui.Cyan("vmchamp stop && vmchamp start --recreate"))
	}
	return false, fmt.Errorf("checking that %s is isolated failed (exit %d): %s", name, code, oneLine(out))
}

// oneLine joins the lines of s with ", ".
func oneLine(s string) string {
	var ls []string
	for l := range strings.Lines(s) {
		if l = ui.Clean(l); l != "" { // the machine's: no escape sequences
			ls = append(ls, l)
		}
	}
	return strings.Join(ls, ", ")
}

// checkIsolated runs plan.EgressProbe in p's running machine: one that
// reaches the network itself is stopped (the bridge too), and start
// fails.
func checkIsolated(ctx context.Context, t *ui.Task, p *project.Project, b engine.Backend) error {
	t.Phase("checking that the machine is isolated")
	code, out, err := probe(ctx, b, p.VM(), plan.EgressProbe, egressTimeout)
	leak, err := egressResult(p.Name, code, out, err)
	if leak {
		stopBridge(t, p)
		if serr := b.Stop(ctx, t.Log(), p.VM()); serr != nil {
			return fmt.Errorf("%s reaches the network directly (%s): not isolated, and stopping it failed: %v", p.Name, oneLine(out), serr)
		}
	}
	return err
}

// gatewayPorts are the ports checkNoLAN tries on the host's gateways:
// nothing of the host's listens there, one of these likely answers.
var gatewayPorts = []uint16{22, 53, 80, 443}

// lanTargets is hostLAN without what lies in the machine's netd network
// w; a var for tests.
var lanTargets = func(w netd.Network) (own, gateways []netip.Addr) {
	own, gateways = hostLAN()
	return outsideSubnet(w, own, gateways)
}

// outsideSubnet drops the addresses in the machine's netd network w: the
// machine reaches those only at netd itself (w's .1 is its gateway and
// DNS), never the host's own, so they tell nothing about a leak — and
// netd answering on its .1:53 would read as one. netd chooses a network
// apart from the host's (netd.Choose), so this drops something only on
// a host where every candidate clashes.
func outsideSubnet(w netd.Network, own, gateways []netip.Addr) ([]netip.Addr, []netip.Addr) {
	keep := func(as []netip.Addr) []netip.Addr {
		return slices.DeleteFunc(as, w.Contains)
	}
	return keep(own), keep(gateways)
}

// hostLAN is the host's own IPv4 addresses but loopback, its LAN
// address among them, and its IPv4 default gateways (/proc/net/route):
// what network internet keeps out. IPv4 only: so is netd.
func hostLAN() (own, gateways []netip.Addr) {
	ifas, _ := net.InterfaceAddrs()
	for _, ifa := range ifas {
		if p, err := netip.ParsePrefix(ifa.String()); err == nil {
			if a := p.Addr().Unmap(); a.Is4() && !a.IsLoopback() && !a.IsUnspecified() {
				own = append(own, a)
			}
		}
	}
	if f, err := os.Open("/proc/net/route"); err == nil {
		defer f.Close()
		gateways = parseGateways(f)
	}
	return own, gateways
}

// parseGateways is the default routes' gateways of a /proc/net/route,
// each once.
func parseGateways(r io.Reader) []netip.Addr {
	var gws []netip.Addr
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 8 || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		g, err := strconv.ParseUint(f[2], 16, 32)
		if err != nil || g == 0 {
			continue
		}
		// Little-endian: the kernel's u32 as printed with %08X.
		a := netip.AddrFrom4([4]byte{byte(g), byte(g >> 8), byte(g >> 16), byte(g >> 24)})
		if !slices.Contains(gws, a) {
			gws = append(gws, a)
		}
	}
	return gws
}

// noLANProbe is what to run in a machine (sh -c) to tell that TCP to
// each of tries fails, 3 seconds each, in parallel: it exits 0 if none
// connects, 1 if one does (printing which), 2 if it lacks bash or
// timeout. netd refuses what network internet keeps out at once.
func noLANProbe(tries []netip.AddrPort) string {
	var as []string
	for _, a := range tries {
		as = append(as, a.String())
	}
	return `for c in bash timeout; do command -v $c >/dev/null || { echo "vmchamp: no $c" >&2; exit 2; }; done
ok=$(
for a in ` + strings.Join(as, " ") + `; do
  h=${a%:*} p=${a##*:}
  { timeout 3 bash -c ": >/dev/tcp/$h/$p" 2>/dev/null && echo "tcp $a"; } &
done
wait
)
[ -z "$ok" ] && exit 0
printf '%s\n' "$ok"
exit 1`
}

// noLANResult is what noLANProbe's code and output, and hits (the
// connections the host's listeners took), mean for the machine name:
// nil if nothing got through; leak if something did; else the error of a
// probe that could not tell.
func noLANResult(name string, code int, out string, hits int, err error) (leak bool, _ error) {
	switch {
	case code == 1 || hits > 0:
		what := oneLine(out)
		if hits > 0 {
			if what != "" {
				what += ", "
			}
			what += fmt.Sprintf("%d %s to the host", hits, plural(hits, "connection"))
		}
		return true, fmt.Errorf("%s reaches the LAN or the host (%s), which network internet keeps out: stopped", name, what)
	case err != nil:
		return false, fmt.Errorf("checking that %s keeps out of the LAN: %w", name, err)
	case code == 0:
		return false, nil
	case code == 2:
		return false, fmt.Errorf("cannot check that %s keeps out of the LAN (%s): it lacks a tool of the base, %s replaces it", name, oneLine(out), ui.Cyan("vmchamp stop && vmchamp start --recreate"))
	}
	return false, fmt.Errorf("checking that %s keeps out of the LAN failed (exit %d): %s", name, code, oneLine(out))
}

// checkNoLAN tells, in network internet, that p's running machine
// reaches neither the host's own addresses (lanTargets; listeners of
// this process take what gets through) nor its gateways (gatewayPorts,
// DNS too: the machine's resolver is netd's), outside its netd network
// w. One that does is stopped (the bridge too), and start fails. In
// filtered, open (nil: none) are the gateways the rules let through,
// which are not tried, and quiet (nil: none) gets the tries first, to
// keep them out of the record of blocks (quietProbe).
func checkNoLAN(ctx context.Context, t *ui.Task, p *project.Project, b engine.Backend, w netd.Network, open func(netip.Addr) bool, quiet func([]netip.AddrPort)) error {
	own, gws := lanTargets(w)
	if open != nil {
		gws = slices.DeleteFunc(gws, open)
	}
	if len(own)+len(gws) == 0 {
		return nil
	}
	t.Phase("checking that the machine keeps out of the LAN")
	var hits atomic.Int32
	var tries []netip.AddrPort
	var lns []*net.TCPListener
	var wg sync.WaitGroup
	for _, a := range own {
		ln, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(netip.AddrPortFrom(a, 0)))
		if err != nil {
			continue
		}
		defer ln.Close()
		lns = append(lns, ln)
		wg.Go(func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				hits.Add(1)
				c.Close()
			}
		})
		tries = append(tries, ln.Addr().(*net.TCPAddr).AddrPort())
	}
	// What got through may still wait in the backlog: taken before
	// counting.
	drain := func() {
		for _, ln := range lns {
			ln.SetDeadline(time.Now().Add(200 * time.Millisecond))
		}
		wg.Wait()
	}
	for _, g := range gws {
		for _, port := range gatewayPorts {
			tries = append(tries, netip.AddrPortFrom(g, port))
		}
	}
	if len(tries) == 0 {
		return nil
	}
	if quiet != nil {
		quiet(tries)
	}
	code, out, err := probe(ctx, b, p.VM(), noLANProbe(tries), egressTimeout)
	drain()
	leak, err := noLANResult(p.Name, code, out, int(hits.Load()), err)
	if leak {
		stopBridge(t, p)
		if serr := b.Stop(ctx, t.Log(), p.VM()); serr != nil {
			return fmt.Errorf("%w; and stopping it failed: %v", err, serr)
		}
	}
	return err
}

// startNetwork is start's part for the network mode of p's machine m,
// once its ssh answers: in closed that it does not reach the network
// itself (checkIsolated: one that does is stopped), in internet and
// filtered that it keeps out of the LAN and the host (checkNoLAN: the
// same; netd refuses both, filtered also all its rules do not allow), before
// anything in it wants the network; then the bridge (ensureBridge).
func startNetwork(ctx context.Context, t *ui.Task, p *project.Project, m *engine.Machine, b engine.Backend, ensureBridge func()) error {
	switch m.Labels[engine.SettingLabel("network")] {
	case engine.NetClosed:
		if err := checkIsolated(ctx, t, p, b); err != nil {
			return err
		}
	case engine.NetInternet:
		if err := checkNoLAN(ctx, t, p, b, m.Net, nil, nil); err != nil {
			return err
		}
	case engine.NetFiltered:
		if err := checkNoLAN(ctx, t, p, b, m.Net, rulesOpen(p), quietProbe(ctx, m)); err != nil {
			return err
		}
	}
	ensureBridge()
	return nil
}

// quietProbe has the netd of m leave the tries of checkNoLAN out of its
// record of blocks (vmchamp filter blocked): they are vmchamp's, not
// the machine's. A netd that cannot be asked records them.
func quietProbe(ctx context.Context, m *engine.Machine) func([]netip.AddrPort) {
	return func(tries []netip.AddrPort) {
		ctl, err := engine.NetdControl(ctx, m)
		if err != nil || ctl == "" {
			return
		}
		netd.IgnoreBlocked(ctx, ctl, egressTimeout+30*time.Second, tries)
	}
}

// isolationReport is what status found out about a running machine of
// network mode closed.
type isolationReport struct {
	egress  int    // plan.EgressProbe's code, -1: it could not run
	leaked  string // what got out, for egress 1
	netMode string // the container's network mode, docker only; "" else
	// docker: closed by its engine's network "none" (Caps.ClosedVia
	// ClosedExec), which netMode is checked against.
	docker bool
}

// statusTimeout bounds each of status's probes of the isolation.
const statusTimeout = 10 * time.Second

// probeIsolation finds out isolationReport for p's running machine m,
// the probes in parallel.
func probeIsolation(ctx context.Context, p *project.Project, m *engine.Machine) isolationReport {
	r := isolationReport{egress: -1, docker: m.Caps().ClosedVia == engine.ClosedExec}
	b := engine.BackendOf(m)
	var wg sync.WaitGroup
	var probed int
	var out string
	wg.Go(func() {
		code, o, err := probe(ctx, b, p.VM(), plan.EgressProbe, statusTimeout)
		if err != nil {
			code = -1
		}
		probed, out = code, o
	})
	if r.docker {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, statusTimeout)
			defer cancel()
			if mode, err := engine.NetworkMode(ctx, p.VM()); err == nil {
				r.netMode = mode
			} else {
				r.netMode = "unknown (" + err.Error() + ")"
			}
		})
	}
	wg.Wait()
	r.egress = probed
	if probed == 1 {
		r.leaked = oneLine(out)
	}
	return r
}

// isolationStatus is status's line of r ("direct egress blocked") and
// the items of what is wrong, for the machine target (an argument for
// the hints).
func isolationStatus(r isolationReport, target string) (line string, items []check.Item) {
	switch r.egress {
	case 0:
		line = "direct egress blocked"
	case 1:
		line = ui.Red("reaches the network directly")
		items = append(items, check.Item{Status: check.Fail, Label: "isolation", Detail: "the machine reaches the network directly (" + r.leaked + "): not isolated", Hint: "vmchamp stop" + target})
	default:
		line = ui.Dim("direct egress not checked")
	}
	if r.docker && r.netMode != "none" {
		items = append(items, check.Item{Status: check.Fail, Label: "isolation", Detail: "the container's network mode is " + strconv.Quote(r.netMode) + ", not \"none\": not isolated", Hint: "vmchamp stop" + target})
	}
	return line, items
}

// rulesReport is what status reads of p's network rules, for a machine
// of network mode filtered.
type rulesReport struct {
	err       error // reading the rules (SafeRulesFile, ReadFile)
	refused   bool  // SafeRulesFile refused them
	noFile    bool  // no rules file yet
	rules     int
	parseErrs []error // of the rules file's lines
	// global: the global groups file has errors; groupErrs: the other
	// errors of the groups of other levels (an unreadable global file,
	// the features).
	global    *egress.GroupsFileError
	groupErrs []error
	shadowed  []egress.Shadow // rules that never match
	shared    []egress.SharedHost
	hidden    []egress.Hidden // vmchamp's groups the user's hide
	timed     []egress.Rule   // the timed rules in force (filter add --for)
	// netd is how the machine's netd goes by the files (netdFilesOf;
	// nil: none runs in filtered), set by the caller.
	netd map[string]time.Time
}

// readRules is the rulesReport of p's network rules.
func readRules(p *project.Project) rulesReport {
	var r rulesReport
	path, err := p.SafeRulesFile()
	if err != nil {
		r.err, r.refused = err, true
		return r
	}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		r.noFile = true
		rs, _ := parseRules(p, nil)
		r.timed, r.shared = rs.Timed(), rs.SharedHosts()
	case err != nil:
		r.err = err
	default:
		rs, errs := parseRules(p, data)
		r.rules, r.shadowed, r.shared, r.hidden = rs.Len(), rs.Shadowed(), rs.SharedHosts(), rs.Hidden()
		r.timed = rs.Timed()
		r.parseErrs, r.global, r.groupErrs = ruleErrors(errs)
	}
	return r
}

// rulesStatus is status's line of r ("3 rules") and the items of what is
// wrong, for the machine target (an argument for the hints).
func rulesStatus(r rulesReport, target string) (line string, items []check.Item) {
	edit := "vmchamp filter" + target
	if r.err != nil {
		items = append(items, check.Item{Status: check.Warn, Label: "rules", Detail: r.err.Error(), Hint: edit})
		return ui.Yellow("rules unreadable"), items
	}
	line = ruleCount(r.rules) + timedStatusWords(r.timed, timedNow())
	if len(r.parseErrs) > 0 {
		msgs := make([]string, len(r.parseErrs))
		for i, e := range r.parseErrs {
			msgs[i] = e.Error()
		}
		items = append(items, check.Item{Status: check.Warn, Label: "rules", Detail: fmt.Sprintf("%s: the file has errors, %s", strings.Join(msgs, "; "), keepsWords("rules", r.netd)), Hint: edit + " edit"})
	}
	if r.global != nil {
		msgs := make([]string, len(r.global.Errs))
		for i, e := range r.global.Errs {
			msgs[i] = e.Error()
		}
		items = append(items, check.Item{Status: check.Warn, Label: "groups", Detail: fmt.Sprintf("%s: %s: the file has errors, %s", r.global.What, strings.Join(msgs, "; "), keepsWords("groups", r.netd)), Hint: "vmchamp filter groups"})
	}
	for _, e := range r.groupErrs {
		detail := e.Error()
		var gfe *egress.GroupsFileError
		if !errors.As(e, &gfe) {
			detail += ": a rule with a group of it is broken until it reads (an allow opens nothing, a deny takes everything on its ports)"
		}
		items = append(items, check.Item{Status: check.Warn, Label: "groups", Detail: detail, Hint: "vmchamp filter groups"})
	}
	if r.rules == 0 {
		detail := "none: nothing reachable"
		if len(r.timed) > 0 {
			detail = "none in the file: only the timed rules let anything through, until they end"
		}
		items = append(items, check.Item{Status: check.Warn, Label: "rules", Detail: detail, Hint: edit})
	}
	for _, s := range r.shadowed {
		items = append(items, check.Item{Status: check.Warn, Label: "rules", Detail: s.String(), Hint: edit})
	}
	for _, h := range r.hidden {
		items = append(items, check.Item{Status: check.Warn, Label: "groups", Detail: h.String(), Hint: "vmchamp filter groups"})
	}
	for _, s := range r.shared {
		items = append(items, check.Item{Status: check.Info, Label: "rules", Detail: s.String()})
	}
	return line, items
}

// timedStatusWords is what status says of the timed rules ts after the
// count of the file's: " + 1 timed (allow ... until 10:42, 8 min
// left)", " + 2 timed (the first ends 10:42, 8 min left)"; "" for none.
func timedStatusWords(ts []egress.Rule, now time.Time) string {
	if len(ts) == 0 {
		return ""
	}
	if len(ts) == 1 {
		return fmt.Sprintf(" + 1 timed (%s %s)", ts[0].Text, untilWords(ts[0].Until, now))
	}
	first := slices.MinFunc(ts, func(a, b egress.Rule) int { return a.Until.Compare(b.Until) })
	return fmt.Sprintf(" + %d timed (the first ends %s, %s left)", len(ts), first.Until.Local().Format("15:04"), leftText(first.Until.Sub(now)))
}

// rulesOpen tells which addresses p's network rules may open (allow
// lan, an address, a network; egress.Rules.Opens), as they are now;
// unreadable rules open none.
func rulesOpen(p *project.Project) func(netip.Addr) bool {
	var rs *egress.Rules
	if path, err := p.SafeRulesFile(); err == nil {
		if b, err := os.ReadFile(path); err == nil {
			rs, _ = parseRules(p, b)
		}
	}
	lan := netd.HostNetworks()
	return func(a netip.Addr) bool { return rs.Opens(a, lan) }
}

// rulesHint is the settings' hint on network mode filtered: what to
// edit, and if p's rules (p nil: none) are none, missing or unreadable.
func rulesHint(p *project.Project) string {
	const edit = "vmchamp filter"
	if p == nil {
		return edit
	}
	switch r := readRules(p); {
	case r.refused:
		return "rules refused: " + edit
	case r.err != nil:
		return "rules unreadable: " + edit
	case r.noFile:
		return "no rules file: " + edit
	case r.rules == 0:
		return "no rules: " + edit
	}
	return edit
}

// ruleCount is "n rules", for n rules.
func ruleCount(n int) string {
	if n == 1 {
		return "1 rule"
	}
	return strconv.Itoa(n) + " rules"
}
