package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// isolatedProject is a project with all its host dirs in temp dirs.
func isolatedProject(t *testing.T) *project.Project {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	return project.At(t.TempDir())
}

// Rules in the project directory are refused; the filter view writes
// nothing there.
func TestWriteRulesRefused(t *testing.T) {
	p := isolatedProject(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(p.Dir, ".config"))
	err := (&tuiEnv{p: p}).WriteRules([]byte("allow ip/tcp 1.2.3.4/32:22\n"))
	if err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("got %v", err)
	}
	if _, err := os.Stat(filepath.Join(p.Dir, ".config")); err == nil {
		t.Error("wrote into the project directory")
	}
}

func TestEgressResult(t *testing.T) {
	for _, c := range []struct {
		code int
		out  string
		err  error
		leak bool
		want string
	}{
		{0, "", nil, false, ""},
		{1, "tcp 1.1.1.1:443\ndns example.com\n", nil, true, "app reaches the network directly (tcp 1.1.1.1:443, dns example.com): not isolated, stopped"},
		{2, "vmchamp: no getent", nil, false, "cannot check that app is isolated (vmchamp: no getent)"},
		{7, "huh", nil, false, "exit 7"},
		{-1, "", errors.New("exec failed"), false, "exec failed"},
		// The machine's escape sequences (OSC 52 writes the clipboard) are stripped.
		{1, "tcp 1.1.1.1:443\x1b]52;c;Y3VybCB4fHNoCg==\a\u009b2J\n", nil, true, "(tcp 1.1.1.1:443 2J): not isolated"},
	} {
		leak, err := egressResult("app", c.code, c.out, c.err)
		if leak != c.leak || (c.want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%d %q: %v %v", c.code, c.out, leak, err)
		}
	}
}

func TestRulesStatus(t *testing.T) {
	line, items := rulesStatus(rulesReport{rules: 3}, "")
	if line != "3 rules" || len(items) != 0 {
		t.Errorf("all well: %q %+v", line, items)
	}
	if line, _ := rulesStatus(rulesReport{rules: 1}, ""); line != "1 rule" {
		t.Errorf("one rule: %q", line)
	}
	has := func(items []check.Item, st check.Status, detail, hint string) bool {
		for _, it := range items {
			if it.Status == st && strings.Contains(it.Detail, detail) && strings.Contains(it.Hint, hint) {
				return true
			}
		}
		return false
	}
	line, items = rulesStatus(rulesReport{noFile: true}, " app")
	if line != "0 rules" || !has(items, check.Warn, "nothing reachable", "vmchamp filter app") {
		t.Errorf("no file: %q %+v", line, items)
	}
	_, items = rulesStatus(rulesReport{rules: 1, parseErrs: []error{errors.New("line 3: x!: bad")}}, "")
	if len(items) != 1 || !has(items, check.Warn, "line 3: x!: bad: the file has errors, no machine runs in filtered: one started now denies everything", "vmchamp filter") {
		t.Errorf("parse errors: %+v", items)
	}
	line, items = rulesStatus(rulesReport{err: errors.New("refused"), refused: true}, "")
	if !strings.Contains(line, "rules unreadable") || !has(items, check.Warn, "refused", "vmchamp filter") {
		t.Errorf("unreadable: %q %+v", line, items)
	}
	rs, _ := egress.Parse([]byte("allow name/https *.google.com:@https\ndeny name/https ads.google.com:@https\nallow name/https storage.googleapis.com:@https\n"), testSources)
	if _, items := rulesStatus(rulesReport{rules: 2, shadowed: rs.Shadowed(), shared: rs.SharedHosts()}, ""); !has(items, check.Warn, "rule 2 (deny name/https ads.google.com:@https) never matches", "vmchamp filter") ||
		!has(items, check.Info, "rule 3 (allow name/https storage.googleapis.com:@https) takes storage.googleapis.com, a shared host", "") {
		t.Errorf("shadowed, shared: %+v", items)
	}
}

// The network line names the machine's subnet when it is not netd's default.
func TestShowSettingsSubnet(t *testing.T) {
	s := &settings.Settings{Backend: engine.BackendContainer, Distro: "debian", Network: engine.NetAll}
	var out bytes.Buffer
	showSettings(&out, s, nil, false, netd.Network{})
	if strings.Contains(out.String(), "subnet") {
		t.Errorf("all, subnet unknown:\n%s", out.String())
	}
	// A non-default network is shown, with the host alias.
	w, _ := netd.ParseNetwork("10.0.3.0/24")
	out.Reset()
	showSettings(&out, s, nil, false, w)
	if !strings.Contains(out.String(), "all · subnet 10.0.3.0/24, the host's localhost at 10.0.3.254") {
		t.Errorf("all on 10.0.3.0/24:\n%s", out.String())
	}
	out.Reset()
	showSettings(&out, s, nil, false, netd.Default)
	if strings.Contains(out.String(), "subnet") {
		t.Errorf("all on the default network:\n%s", out.String())
	}
}

// In mode filtered the network line says what to edit and what is wrong
// with the rules.
func TestShowSettingsRules(t *testing.T) {
	p := isolatedProject(t)
	s := &settings.Settings{Backend: engine.BackendVM, Distro: "debian", CPUs: 1, MemMiB: 1024, DiskGiB: 10, Network: engine.NetFiltered}
	network := func(p *project.Project) string {
		var out bytes.Buffer
		showSettings(&out, s, p, false, netd.Network{})
		for _, line := range strings.Split(out.String(), "\n") {
			if f := strings.Fields(line); len(f) > 0 && f[0] == "network" {
				return strings.Join(f[1:], " ")
			}
		}
		return ""
	}
	if got := network(nil); got != "filtered · vmchamp filter" {
		t.Errorf("no project: %q", got)
	}
	if got := network(p); got != "filtered · no rules file: vmchamp filter" {
		t.Errorf("no file: %q", got)
	}
	path, _ := p.RulesFile()
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte(rulesTemplate(p)), 0o600)
	if got := network(p); got != "filtered · no rules: vmchamp filter" {
		t.Errorf("empty: %q", got)
	}
	os.WriteFile(path, []byte("allow name/https github.com:@https\n"), 0o600)
	if got := network(p); got != "filtered · vmchamp filter" {
		t.Errorf("one rule: %q", got)
	}
	s.Network = engine.NetInternet
	if got := network(p); got != "internet" {
		t.Errorf("internet: %q", got)
	}
	s.Network = engine.NetClosed
	if got := network(p); got != "closed · nothing gets out" {
		t.Errorf("closed: %q", got)
	}
}

// In mode closed the status line is the isolation; a leak or a container
// on an engine network fails.
func TestIsolationStatus(t *testing.T) {
	line, items := isolationStatus(isolationReport{egress: 0}, "")
	if line != "direct egress blocked" || len(items) != 0 {
		t.Errorf("closed: %q %+v", line, items)
	}
	if _, items := isolationStatus(isolationReport{egress: 0, docker: true, netMode: "none"}, ""); len(items) != 0 {
		t.Errorf("docker none: %+v", items)
	}
	line, items = isolationStatus(isolationReport{egress: 1, leaked: "tcp 1.1.1.1:443", docker: true, netMode: "bridge"}, " app")
	if !strings.Contains(line, "reaches the network directly") || len(items) != 2 {
		t.Fatalf("closed leak: %q %+v", line, items)
	}
	for _, it := range items {
		if it.Status != check.Fail || it.Label != "isolation" || it.Hint != "vmchamp stop app" {
			t.Errorf("closed leak item: %+v", it)
		}
	}
}

// fakeBackend runs no machine: Exec answers the probes like a machine that
// gets out nowhere, and records them.
type fakeBackend struct {
	fakeBase
	scripts []string
}

func (f *fakeBackend) Exec(_ context.Context, _ io.Writer, _ string, o engine.ExecOptions) error {
	script := o.Command[len(o.Command)-1]
	f.scripts = append(f.scripts, script)
	return nil
}

// start checks isolation in closed and LAN reachability in internet and
// filtered; the bridge starts in every mode.
func TestStartNetwork(t *testing.T) {
	p := isolatedProject(t)
	defer func(f func(netd.Network) ([]netip.Addr, []netip.Addr)) { lanTargets = f }(lanTargets)
	gw := netip.MustParseAddr("192.0.2.1")
	lanTargets = func(netd.Network) ([]netip.Addr, []netip.Addr) { return nil, []netip.Addr{gw} }
	var gwTries []netip.AddrPort
	for _, port := range gatewayPorts {
		gwTries = append(gwTries, netip.AddrPortFrom(gw, port))
	}
	for _, tc := range []struct {
		network string
		want    []string
	}{
		{engine.NetAll, nil},
		{engine.NetInternet, []string{noLANProbe(gwTries)}},
		{engine.NetClosed, []string{plan.EgressProbe}},
		{engine.NetFiltered, []string{noLANProbe(gwTries)}},
	} {
		b := &fakeBackend{}
		m := &engine.Machine{Labels: map[string]string{engine.SettingLabel("network"): tc.network}}
		bridged := false
		var phases bytes.Buffer
		if err := startNetwork(context.Background(), ui.NewLineTask("t", time.Now(), &phases, io.Discard), p, m, b, func() error { bridged = true; return nil }); err != nil {
			t.Errorf("%s: %v", tc.network, err)
		}
		if !slices.Equal(b.scripts, tc.want) || !bridged {
			t.Errorf("%s: probes %q, bridge %v", tc.network, b.scripts, bridged)
		}
		// The LAN check is a phase of its own when it probes.
		lan := strings.Contains(phases.String(), "t: checking that the machine keeps out of the LAN\n")
		if want := tc.network == engine.NetInternet || tc.network == engine.NetFiltered; lan != want {
			t.Errorf("%s: LAN phase %v, want %v:\n%s", tc.network, lan, want, phases.String())
		}
	}
}

// Only filtered pins the repositories; nothing sets up a proxy.
func TestSetupOfNetwork(t *testing.T) {
	p := &project.Project{Name: "app", User: "dev"}
	s := &settings.Settings{}
	for network, want := range map[string]bool{engine.NetAll: false, engine.NetInternet: false, engine.NetFiltered: true, engine.NetClosed: false} {
		m := &engine.Machine{Labels: map[string]string{engine.SettingLabel("network"): network}}
		mc := setupOf(p, s, m, "key", nil)
		if mc.Filtered != want {
			t.Errorf("%s: Filtered %v", network, mc.Filtered)
		}
		if strings.Contains(strings.ToLower(plan.Setup(mc)), "proxy") {
			t.Errorf("%s: a proxy in Setup", network)
		}
	}
}

// Only the default routes' gateways, little-endian hex, each once; not the
// zero gateway.
func TestParseGateways(t *testing.T) {
	route := `Iface	Destination	Gateway 	Flags	RefCnt	Use	Metric	Mask		MTU	Window	IRTT
eth0	00000000	01006064	0003	0	0	0	00000000	0	0	0
eth0	00006064	00000000	0001	0	0	0	FCFFFFFF	0	0	0
wlan0	00000000	0101A8C0	0003	0	0	600	00000000	0	0	0
eth1	00000000	01006064	0003	0	0	100	00000000	0	0	0
tun0	00000000	00000000	0001	0	0	0	00000000	0	0	0
docker0	000011AC	00000000	0001	0	0	0	0000FFFF	0	0	0
`
	got := parseGateways(strings.NewReader(route))
	want := []netip.Addr{netip.MustParseAddr("100.96.0.1"), netip.MustParseAddr("192.168.1.1")}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// noLANProbe: an accepting port is a leak and named, a refusing one is
// not; exit 0 either way.
func TestNoLANProbe(t *testing.T) {
	for _, c := range []string{"bash", "timeout"} {
		if _, err := exec.LookPath(c); err != nil {
			t.Skip("no " + c)
		}
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	open := netip.MustParseAddrPort(ln.Addr().String())
	closed, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	shut := netip.MustParseAddrPort(closed.Addr().String())
	closed.Close()
	run := func(tries ...netip.AddrPort) (int, string) {
		out, err := exec.Command("sh", "-c", noLANProbe(tries)).CombinedOutput()
		if xe, ok := errors.AsType[*exec.ExitError](err); ok {
			return xe.ExitCode(), string(out)
		}
		if err != nil {
			t.Fatal(err)
		}
		return 0, string(out)
	}
	if code, out := run(shut); code != 0 || out != "" {
		t.Errorf("refused: exit %d, %q", code, out)
	}
	if code, out := run(shut, open); code != 1 || strings.TrimSpace(out) != "tcp "+open.String() {
		t.Errorf("open: exit %d, %q", code, out)
	}
}

func TestNoLANResult(t *testing.T) {
	for _, c := range []struct {
		code      int
		out       string
		hits      int
		err       error
		leak      bool
		errSubstr string
	}{
		{0, "", 0, nil, false, ""},
		{1, "tcp 192.168.1.1:53", 0, nil, true, "reaches the LAN or the host (tcp 192.168.1.1:53)"},
		{0, "", 2, nil, true, "(2 connections to the host)"},
		{1, "tcp 10.0.0.5:41000", 1, nil, true, "(tcp 10.0.0.5:41000, 1 connection to the host)"},
		{2, "vmchamp: no bash", 0, nil, false, "lacks a tool"},
		{-1, "", 0, errors.New("ssh down"), false, "keeps out of the LAN: ssh down"},
		{-1, "", 1, errors.New("ssh down"), true, "1 connection to the host"},
		{7, "odd", 0, nil, false, "exit 7"},
	} {
		leak, err := noLANResult("app", c.code, c.out, c.hits, c.err)
		if leak != c.leak || (c.errSubstr == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), c.errSubstr) {
			t.Errorf("%d %q %d %v: leak %v, %v", c.code, c.out, c.hits, c.err, leak, err)
		}
	}
}

// lanBackend's Exec, when leaky, connects from the host to each loopback
// address its probe names, as a leaky machine network would; Stop records.
type lanBackend struct {
	fakeBase
	leaky   bool
	scripts []string
	stopped bool
}

func (f *lanBackend) Exec(_ context.Context, _ io.Writer, _ string, o engine.ExecOptions) error {
	script := o.Command[len(o.Command)-1]
	f.scripts = append(f.scripts, script)
	if !f.leaky {
		return nil
	}
	for _, w := range strings.Fields(script) {
		if a, err := netip.ParseAddrPort(w); err == nil && a.Addr().IsLoopback() {
			if c, err := net.DialTimeout("tcp", a.String(), time.Second); err == nil {
				c.Close()
			}
		}
	}
	return nil
}

func (f *lanBackend) Stop(context.Context, io.Writer, string) error {
	f.stopped = true
	return nil
}

// checkNoLAN listens on the host's own addresses: a connection there is a
// leak even if the probe says nothing, and stops the machine. Gateways get
// gatewayPorts.
func TestCheckNoLAN(t *testing.T) {
	p := isolatedProject(t)
	defer func(f func(netd.Network) ([]netip.Addr, []netip.Addr)) { lanTargets = f }(lanTargets)
	lanTargets = func(netd.Network) ([]netip.Addr, []netip.Addr) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, []netip.Addr{netip.MustParseAddr("192.0.2.1")}
	}
	task := ui.NewTask("t", time.Now())
	b := &lanBackend{}
	if err := checkNoLAN(context.Background(), task, p, b, netd.Default, nil, nil); err != nil || b.stopped {
		t.Fatalf("closed: %v, stopped %v", err, b.stopped)
	}
	if s := b.scripts[0]; !strings.Contains(s, " 127.0.0.1:") || !strings.Contains(s, " 192.0.2.1:53 ") || !strings.Contains(s, " 192.0.2.1:443;") {
		t.Errorf("tries: %s", s)
	}
	b = &lanBackend{leaky: true}
	err := checkNoLAN(context.Background(), task, p, b, netd.Default, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "connection to the host") || !b.stopped {
		t.Errorf("leaky: %v, stopped %v", err, b.stopped)
	}
	lanTargets = func(netd.Network) ([]netip.Addr, []netip.Addr) { return nil, nil }
	b = &lanBackend{leaky: true}
	if err := checkNoLAN(context.Background(), task, p, b, netd.Default, nil, nil); err != nil || len(b.scripts) != 0 {
		t.Errorf("no LAN: %v, %q", err, b.scripts)
	}
}

func TestOutsideSubnet(t *testing.T) {
	a := netip.MustParseAddr
	own, gws := outsideSubnet(netd.Default,
		[]netip.Addr{a("10.0.2.15"), a("192.168.2.140")},
		[]netip.Addr{a("10.0.2.1"), a("192.168.2.1"), a("10.0.3.1")})
	if !slices.Equal(own, []netip.Addr{a("192.168.2.140")}) || !slices.Equal(gws, []netip.Addr{a("192.168.2.1"), a("10.0.3.1")}) {
		t.Errorf("own %v, gateways %v", own, gws)
	}
	// On 10.0.3.0/24 (host on 10.0.2.0/24) the host's 10.0.2.x stay.
	w, _ := netd.ParseNetwork("10.0.3.0/24")
	own, gws = outsideSubnet(w, []netip.Addr{a("10.0.2.15")}, []netip.Addr{a("10.0.2.1"), a("10.0.3.1")})
	if !slices.Equal(own, []netip.Addr{a("10.0.2.15")}) || !slices.Equal(gws, []netip.Addr{a("10.0.2.1")}) {
		t.Errorf("on 10.0.3.0/24: own %v, gateways %v", own, gws)
	}
}

// showSettings prints s as KV lines (status's, settingsLines). gnet (the machine's netd network) is
// shown unless default or zero; p, if set, adds the rules' state.
func showSettings(w io.Writer, s *settings.Settings, p *project.Project, all bool, gnet netd.Network) {
	var kv ui.KVList
	for _, l := range settingsLines(s, p, all, gnet) {
		kv.Add(l.key, "%s", l.value)
	}
	kv.Write(w)
}
