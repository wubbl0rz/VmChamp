//go:build vmlive

package e2e

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
)

// Checks shared by the backends' stories.

var tokenN atomic.Int64

// token is a text no other check copies.
func token(m *machine, what string) string {
	return fmt.Sprintf("%s-%s-%d-%d", m.name, what, time.Now().UnixNano()%1e6, tokenN.Add(1))
}

// copyNow checks that vmchamp-copy works right now (e.g. just after a
// start): the clipboard gets a token.
func copyNow(t testing.TB, m *machine) {
	t.Helper()
	tok := token(m, "copy")
	out, err := m.ssh(t, sshTimeout, "printf %s "+tok+" | vmchamp-copy")
	if err != nil {
		t.Fatalf("%s: vmchamp-copy: %v\n%s", m.name, err, indent(out))
	}
	waitCopied(t, tok)
}

// openNow opens path with vmchamp-open: the fake zed gets the URL.
func openNow(t testing.TB, m *machine, path string) {
	t.Helper()
	out, err := m.ssh(t, sshTimeout, "vmchamp-open "+path)
	if err != nil {
		t.Fatalf("%s: vmchamp-open %s: %v\n%s", m.name, path, err, indent(out))
	}
	// The editors' alias, which has no host ssh agent.
	alias := runcfg.OpenAlias(m.name)
	waitUntil(t, 20*time.Second, "zed to open ssh://"+alias+path, func() (bool, string) {
		return editorOpened(alias, path), ""
	})
}

// rebootInside reboots the machine from inside while copying in a loop:
// never "not connected to the host", and once the new boot answers every
// copy works. The bridge log must show the reboot, start running again
// (with the checks in after) and a new bridge.
func rebootInside(t testing.TB, m *machine, after ...string) {
	t.Helper()
	// Keep the guest's boot logs if this reboot fails, even via t.Fatal.
	failed := t.Failed()
	defer func() {
		if !failed && t.Failed() {
			m.keepGuestJournal(t)
		}
	}()
	mark := m.bridgeMark()
	old := m.bootID(t)
	if old == "" {
		t.Fatalf("%s: no boot id before the reboot", m.name)
	}
	// ssh ends with the reboot (exit 255); output kept in case no reboot
	// happens.
	rout, rerr := m.ssh(t, 30*time.Second, "sudo systemctl reboot")
	t0 := time.Now()
	good, tries, slow := 0, 0, 0
	gone := false // an answer was other than the old boot's
	var last string
	waitUntil(t, 4*time.Minute, m.name+" back after the reboot, copies working", func() (bool, string) {
		tries++
		tok := token(m, "reboot")
		out, err := m.ssh(t, 60*time.Second, bootIDCmd+" && printf %s "+tok+" | vmchamp-copy")
		last = fmt.Sprintf("try %d: %v\n%s", tries, err, indent(out))
		if hasWords(out, notConnected) || hasWords(out, hostSilent) {
			t.Fatalf("%s: vmchamp-copy found no host during the reboot (%v in):\n%s", m.name, time.Since(t0).Round(time.Second), indent(out))
		}
		id, _, _ := strings.Cut(out, "\n")
		switch {
		case id == old && !gone:
			return false, fmt.Sprintf("%s\nthe old boot (%s) answers on: no reboot yet; sudo systemctl reboot: %v\n%s", last, old, rerr, indent(rout))
		case !bootIDRe.MatchString(id), id == old:
			gone = true
			return false, last // not back yet
		case err != nil && strings.Contains(out, clipSlow) && slow < 2:
			// Only the host's fake clipboard script was slow (a busy
			// host), not the reboot's fault: retry, twice at most.
			slow++
			t.Logf("%s: the host's clipboard command was slow (load), copying again:\n%s", m.name, last)
			return false, last
		case err != nil:
			t.Fatalf("%s: the new boot answers, but vmchamp-copy failed:\n%s", m.name, last)
		}
		waitCopied(t, tok)
		good++
		return good >= 3, last
	})
	t.Logf("%s: back after the reboot in %v (%d tries)", m.name, time.Since(t0).Round(time.Second), tries)
	// The reboot, start again (its checks in order, then ready) and the new
	// bridge's "connected to the machine"; two writers, so no fixed order between them.
	ready := readyRe(m.name)
	waitUntil(t, 2*time.Minute, "the bridge log to show the reboot, start again ("+strings.Join(after, ", ")+") and a new bridge", func() (bool, string) {
		log := m.bridgeSince(mark)
		at, ok := inOrder(log, `rebooted inside`, `starting it again`)
		rest := log[at:]
		_, ok2 := inOrder(rest, after...)
		_, ok3 := inOrder(rest, ready)
		return ok && ok2 && ok3 && strings.Contains(rest, "connected to the machine"),
			"bridge log since the reboot:\n" + indent(tail(log, 30))
	})
}

// Keys of start's checks in its output and the bridge log: kept out of the
// LAN (internet, filtered) and isolated (closed). Wording: cmd/vmchamp's
// isolate.go.
const (
	lanCheckKey      = `\bLAN\b`
	isolatedCheckKey = `\bisolated\b`
)

// checkedLAN tells whether start's output out shows the check that the
// machine keeps out of the LAN.
func checkedLAN(out string) bool {
	return regexp.MustCompile(lanCheckKey).MatchString(out)
}

// notConnected is what the guest helpers (plan/open.go) and the guest
// binary (guest.ErrNoBridge) say when no bridge is there, telling it
// apart from ssh being down during a reboot; hostSilent is the helpers'
// error when the bridge's FIFO is there but nothing reads it.
const (
	notConnected = "not connected to the host"
	hostSilent   = "the host does not answer; run vmchamp start there"
)

// guestJournalCmd prints the guest's boots and, for the last three, the
// whole journal (short-monotonic); then the units the reboot is about.
const guestJournalCmd = `sudo journalctl --list-boots --no-pager; ` +
	`for b in -2 -1 0; do echo "==== journalctl -b $b"; sudo journalctl -b $b --no-pager -o short-monotonic 2>&1; done; ` +
	`echo "==== ssh, network and vmchamp units, -b -1 and -b 0"; ` +
	`for b in -1 0; do sudo journalctl -b $b --no-pager -o short-monotonic -u 'sshd*' -u 'ssh*' -u systemd-networkd -u NetworkManager -u 'vmchamp-*' 2>&1 | tail -n 60; done; ` +
	`echo "==== now"; sudo systemctl --failed --no-pager; sudo systemctl status --no-pager 'sshd*' 'ssh*' 2>&1 | head -n 40`

// keepGuestJournal saves, after a failed reboot inside, the bridge log,
// the guest journal (guestJournalCmd) and on vm netd's and the console log
// to <root>/<name>-guest-<time>.log. A machine whose ssh does not answer is
// restarted first, so the boot that failed shows as -b -1.
func (m *machine) keepGuestJournal(t testing.TB) {
	t.Helper()
	var b strings.Builder
	if log, err := os.ReadFile(m.bridgeLogPath()); err == nil {
		fmt.Fprintf(&b, "==== bridge log\n%s\n", log)
	}
	if m.bootID(t) == "" {
		fmt.Fprintf(&b, "==== ssh did not answer at %s: stop and start\n", time.Now().Format("15:04:05"))
		if out, err := m.run(t, cmdTimeout, "stop"); err != nil {
			fmt.Fprintf(&b, "stop: %v\n%s\n", err, out)
		}
		if out, err := m.run(t, startTimeout, "start", "--detach", "--yes"); err != nil {
			fmt.Fprintf(&b, "start: %v\n%s\n", err, out)
		}
	}
	out, err := m.ssh(t, 2*time.Minute, guestJournalCmd)
	fmt.Fprintf(&b, "==== guest journal (%v)\n%s\n", err, out)
	if m.backend == "vm" {
		// netd.log tells how connections to the guest's port 22 failed
		// (refused: no sshd; timeout: no network).
		for _, f := range []string{"netd.log", "console.log.1", "console.log"} {
			if log, err := os.ReadFile(filepath.Join(m.vmDir(), f)); err == nil {
				fmt.Fprintf(&b, "==== %s\n%s\n", f, clean(string(log)))
			}
		}
	}
	path := filepath.Join(live.root, m.name+"-guest-"+time.Now().Format("150405")+".log")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Logf("%s: keeping the guest journal: %v", m.name, err)
	}
	_, units, _ := strings.Cut(out, "==== ssh, network and vmchamp units")
	t.Logf("%s: the guest journal is in %s; its ssh, network and vmchamp units:\n%s", m.name, path, indent(tail(units, 80)))
}

// checkBooted checks that the boot settled without a failed unit.
func checkBooted(t testing.TB, m *machine) {
	t.Helper()
	out, _ := m.ssh(t, 3*time.Minute, "timeout 150 systemctl is-system-running --wait; systemctl --failed --no-legend --plain")
	state, rest, _ := strings.Cut(strings.TrimSpace(out), "\n")
	if state != "running" {
		t.Errorf("%s: systemctl is-system-running: %q, failed units:\n%s", m.name, state, indent(rest))
	}
	checkUser(t, m)
}

// vimCmd prints vim's settings after its startup in a scratch dir of /work
// (no terminal: vim warns, but reads its vimrcs and plugins), then whether
// the undo dir is the user's alone and whether /etc/skel has a .vimrc.
const vimCmd = `d=$(mktemp -d /work/.vmchamp-vim-XXXXXX) && cd "$d" && ` +
	`TERM=dumb vim -c 'redir! > out' -c 'set mouse? swapfile? undofile? undodir? backupdir?' -c 'redir END' -c 'qa!' </dev/null >/dev/null 2>&1; ` +
	`cat out; echo; cd / && rm -rf "$d"; stat -c %a ~/.vim/undo; test -e /etc/skel/.vimrc && echo skel; true`

// checkVim: vmchamp's vim settings (plan's vimDefaults) reach the user.
func checkVim(t testing.TB, m *machine) {
	t.Helper()
	got := strings.Join(strings.Fields(m.sh(t, vimCmd)), " ")
	if want := "mouse= noswapfile undofile undodir=~/.vim/undo// backupdir=~/.vim/backup// 700"; got != want {
		t.Errorf("%s: vim's settings, undo dir mode, skel: %q, want %q", m.name, got, want)
	}
}

// aptCmd prints, as the user, what bash completes apt install rip to
// (only from apt's package cache) and ripgrep's candidate (from apt's
// lists); "no apt" where there is none.
const aptCmd = `command -v apt-cache >/dev/null || { echo no apt; exit 0; }; ` +
	`apt-cache --no-generate pkgnames ripgre 2>&1; apt-cache policy ripgrep 2>&1 | sed -n 's/^ *Candidate: *//p'`

// checkApt: a fresh Debian or Ubuntu machine completes package names and
// can install at once, without apt update first.
func checkApt(t testing.TB, m *machine) {
	t.Helper()
	got := strings.Fields(m.sh(t, aptCmd))
	if strings.Join(got, " ") == "no apt" {
		return
	}
	// The names (newer releases also have ripgrep-all), then the candidate
	// version (a Debian version starts with a digit, its epoch too).
	if len(got) < 2 || !slices.Contains(got[:len(got)-1], "ripgrep") || !strings.ContainsAny(got[len(got)-1][:1], "0123456789") {
		t.Errorf("%s: apt's package cache (completion) and lists: %q, want ripgrep among the names and a candidate version", m.name, got)
	}
}

// checkUser: ssh logs in as project.DefaultUser in its /home, with the
// host user's uid, which owns /work.
func checkUser(t testing.TB, m *machine) {
	t.Helper()
	got := strings.TrimSpace(m.sh(t, `echo "$(whoami) $HOME $(id -u) $(stat -c %u /work)"`))
	uid := strconv.Itoa(os.Getuid())
	if want := project.DefaultUser + " /home/" + project.DefaultUser + " " + uid + " " + uid; got != want {
		t.Errorf("%s: user, home, uid, owner of /work: %q, want %q", m.name, got, want)
	}
}

// selinuxCmd prints, a line each: SELinux's mode, the contexts of /, home,
// /work and the guest binary, whether /work is writable, then all AVC
// denials in the journal.
const selinuxCmd = `getenforce; stat -c %C / ~ /work /.vmchamp/vmchamp; ` +
	`f=/work/.vmchamp-selinux-$$; if touch "$f" && rm "$f"; then echo writable; else echo not writable; fi; ` +
	`sudo journalctl --no-pager -o cat 2>/dev/null | grep -E 'avc: +denied' || true`

// selinuxCheck: a vm of an SELinux distro runs enforcing with its shares'
// contexts and no denials.
func selinuxCheck(t testing.TB, m *machine) {
	t.Helper()
	if m.backend != "vm" || !m.distro.SELinux {
		return
	}
	lines := strings.Split(strings.TrimSpace(m.sh(t, selinuxCmd)), "\n")
	want := []string{"Enforcing", "system_u:object_r:root_t:s0", plan.SELinuxHomeContext, plan.SELinuxWorkContext, plan.SELinuxGuestBinContext, "writable"}
	if len(lines) < len(want) || !slices.Equal(lines[:len(want)], want) {
		t.Errorf("%s: SELinux: got\n%s\nwant first\n%s", m.name, indent(strings.Join(lines, "\n")), indent(strings.Join(want, "\n")))
		return
	}
	if avc := lines[len(want):]; len(avc) > 0 {
		t.Errorf("%s: SELinux denials:\n%s", m.name, indent(strings.Join(avc, "\n")))
	}
}

// installProbe puts the probe binary at /work/probe in the machine.
func installProbe(t testing.TB, m *machine) {
	t.Helper()
	b, err := os.ReadFile(live.probe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.dir, "probe"), b, 0o755); err != nil {
		t.Fatal(err)
	}
}

// probe runs /work/probe args in the machine: its line and whether it
// passed.
func probe(t testing.TB, m *machine, args ...string) (string, bool) {
	t.Helper()
	out, err := m.ssh(t, sshTimeout, "/work/probe "+strings.Join(args, " "))
	// 1 is the probe's "failed"; anything else (ssh's 255, no probe) is no
	// answer at all.
	if ee := (*exec.ExitError)(nil); err != nil && (!errors.As(err, &ee) || ee.ExitCode() != 1) {
		t.Fatalf("%s: probe %v: %v\n%s", m.name, args, err, indent(out))
	}
	return strings.TrimSpace(out), err == nil
}

// curl fetches url in the machine: the HTTP code ("000": none) and
// curl's error.
func curl(t testing.TB, m *machine, extra, u string) (code, out string) {
	t.Helper()
	out, _ = m.ssh(t, sshTimeout, "curl -sS -o /dev/null -m 20 -w '%{http_code}' "+extra+" '"+u+"' 2>&1; echo")
	out = strings.TrimSpace(out)
	if len(out) >= 3 {
		code = out[len(out)-3:]
	}
	return code, out
}

func okCode(code string) bool { return len(code) == 3 && (code[0] == '2' || code[0] == '3') }

// hostOnline tells whether the host reaches cfg.internet; without it the
// internet checks are skipped.
var hostOnline = sync.OnceValues(func() (bool, string) {
	c := &http.Client{Timeout: 15 * time.Second}
	r, err := c.Head(cfg.internet)
	if err != nil {
		return false, err.Error()
	}
	r.Body.Close()
	return true, ""
})

func needInternet(t testing.TB) {
	t.Helper()
	if ok, why := hostOnline(); !ok {
		t.Skipf("the host does not reach %s (%s=...): %s", cfg.internet, envInternet, why)
	}
}

func hostOf(u string) string {
	p, _ := url.Parse(u)
	return p.Hostname()
}

// hostListener listens on the host (listenHost: on all its addresses)
// and counts the connections it gets.
type hostListener struct {
	ln   net.Listener
	hits atomic.Int32
}

func listenHost(t testing.TB) *hostListener { return listenOn(t, "0.0.0.0") }

// listenOn is a hostListener on one of the host's addresses only.
func listenOn(t testing.TB, addr string) *hostListener {
	t.Helper()
	ln, err := net.Listen("tcp4", net.JoinHostPort(addr, "0"))
	if err != nil {
		t.Fatal(err)
	}
	h := &hostListener{ln: ln}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			h.hits.Add(1)
			c.Close()
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return h
}

func (h *hostListener) port() string { return strconv.Itoa(h.ln.Addr().(*net.TCPAddr).Port) }

// hostLANAddr is an IPv4 address of the host that is not loopback, ""
// if there is none.
func hostLANAddr() string {
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
			return n.IP.String()
		}
	}
	return ""
}

// hostGateway is the host's default gateway (its /proc/net/route), ""
// if it has none.
func hostGateway() string {
	b, _ := os.ReadFile("/proc/net/route")
	for line := range strings.SplitSeq(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 8 || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		if g, err := strconv.ParseUint(f[2], 16, 32); err == nil && g != 0 {
			return netip.AddrFrom4([4]byte{byte(g), byte(g >> 8), byte(g >> 16), byte(g >> 24)}).String()
		}
	}
	return ""
}

// netdNet is the machine's netd network: its default gateway (.1) and the
// host alias (.254).
func netdNet(t testing.TB, m *machine) (gw, alias string) {
	t.Helper()
	out, err := m.ssh(t, sshTimeout, "cat /proc/net/route")
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 8 || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		g, perr := strconv.ParseUint(f[2], 16, 32)
		if perr != nil || g == 0 {
			continue
		}
		// Little-endian: the kernel prints the u32 with %08X.
		a := [4]byte{byte(g), byte(g >> 8), byte(g >> 16), byte(g >> 24)}
		gw = netip.AddrFrom4(a).String()
		a[3] = 254
		alias = netip.AddrFrom4(a).String()
		t.Logf("netd's network: gateway %s, host alias %s; the host's LAN address %s", gw, alias, hostLANAddr())
		return gw, alias
	}
	t.Fatalf("no default route in the machine: %v\n%s", err, indent(out))
	return "", ""
}

// noNIC checks that the machine has no network card, only lo.
func noNIC(t testing.TB, m *machine) {
	t.Helper()
	out := strings.Fields(m.sh(t, "ls /sys/class/net"))
	if len(out) != 1 || out[0] != "lo" {
		t.Errorf("%s: network interfaces %v, want only lo", m.name, out)
	}
}

// dnsAnswers tells whether a DNS query for a random name from the machine
// to server gets any answer (NXDOMAIN counts), over UDP or TCP, and returns
// the probe's line.
func dnsAnswers(t testing.TB, m *machine, server string, tcp bool) (bool, string) {
	t.Helper()
	args := []string{"dns", server, fmt.Sprintf("vmchamp-%d.de", time.Now().UnixNano()%1e9)}
	if tcp {
		args = append(args, "tcp")
	}
	out, ok := probe(t, m, args...)
	return ok, out
}

// wantDNS checks that a query to server is answered (want) or not.
func wantDNS(t testing.TB, m *machine, server string, tcp, want bool) {
	t.Helper()
	if ok, out := dnsAnswers(t, m, server, tcp); ok != want {
		t.Errorf("%s: DNS to %s (tcp %t): answered %t, want %t: %s", m.name, server, tcp, ok, want, out)
	} else {
		t.Logf("%s: %s", m.name, out)
	}
}

// hostPrivateResolvers are the host's resolvers on private or CGNAT
// addresses, which network internet must not reach. Loopback ones are left
// out: in the machine they are its own.
func hostPrivateResolvers() []string {
	b, _ := os.ReadFile("/etc/resolv.conf")
	cgnat := netip.MustParsePrefix("100.64.0.0/10")
	var rs []string
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) < 2 || f[0] != "nameserver" {
			continue
		}
		a, err := netip.ParseAddr(f[1])
		if err == nil && a.Is4() && (a.IsPrivate() || cgnat.Contains(a)) {
			rs = append(rs, a.String())
		}
	}
	return rs
}

// directBlocked checks that nothing gets out (network closed): a TCP
// connect to the internet and to the host's LAN address, DNS.
func directBlocked(t testing.TB, m *machine, h *hostListener) {
	t.Helper()
	wantDNS(t, m, "8.8.8.8", false, false)
	wantDNS(t, m, "10.0.2.1", false, false)
	if code, out := curl(t, m, "", "https://1.1.1.1/"); okCode(code) {
		t.Errorf("%s: reached https://1.1.1.1/ directly: %s", m.name, out)
	}
	if out, err := m.ssh(t, sshTimeout, "getent hosts "+hostOf(cfg.internet)); err == nil {
		t.Errorf("%s: DNS works: %s", m.name, out)
	}
	if lan := hostLANAddr(); lan != "" {
		before := h.hits.Load()
		if out, ok := probeTCP(t, m, lan+":"+h.port()); ok || h.hits.Load() != before {
			t.Errorf("%s: reached the host's %s: %s", m.name, lan, out)
		}
	}
}

// noICMPUDP checks that neither ICMP (even as root) nor plain UDP gets
// out to 1.1.1.1 or the host's LAN address (network closed).
func noICMPUDP(t testing.TB, m *machine) {
	t.Helper()
	lan := hostLANAddr()
	for _, ip := range []string{"1.1.1.1", lan} {
		if ip == "" {
			continue
		}
		out, err := m.ssh(t, sshTimeout, "sudo /work/probe ping "+ip)
		switch {
		case !strings.HasPrefix(out, "ping "+ip+": "):
			t.Errorf("%s: sudo probe ping %s: no answer of the probe: %v\n%s", m.name, ip, err, indent(out))
		case err == nil:
			t.Errorf("%s: an ICMP echo reply from %s: %s", m.name, ip, out)
		default:
			t.Logf("%s: %s", m.name, strings.TrimSpace(out))
		}
	}
	if lan == "" {
		return
	}
	pc, err := net.ListenPacket("udp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	to := net.JoinHostPort(lan, strconv.Itoa(pc.LocalAddr().(*net.UDPAddr).Port))
	out, _ := probe(t, m, "udp", to)
	t.Logf("%s: %s", m.name, out)
	pc.SetReadDeadline(time.Now().Add(2 * time.Second))
	if n, from, err := pc.ReadFrom(make([]byte, 64)); err == nil {
		t.Errorf("%s: a datagram (%d bytes from %s) reached the host's %s", m.name, n, from, to)
	}
}

// probeTCP connects from the machine to addr, with the probe if it is
// there, else bash's /dev/tcp.
func probeTCP(t testing.TB, m *machine, addr string) (string, bool) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(m.dir, "probe")); err == nil && !m.clone {
		return probe(t, m, "tcp", addr, "4s")
	}
	host, port, _ := net.SplitHostPort(addr)
	out, err := m.ssh(t, sshTimeout, fmt.Sprintf("timeout 5 bash -c 'exec 3<>/dev/tcp/%s/%s' 2>&1 && echo connected", host, port))
	return strings.TrimSpace(out), err == nil
}

// assertRemoved checks that rm left nothing of m: no host files, process
// or container, and ls does not list it.
func assertRemoved(t testing.TB, m *machine) {
	t.Helper()
	paths := []string{m.settingsFile(), m.sshConf(), m.homeDir(), m.bridgeLogPath(), m.cacheFile(".bridge.lock"),
		m.cacheFile(".machine.lock")}
	if m.backend == "vm" {
		paths = append(paths, m.vmDir(), m.runtimeDir())
	}
	for _, p := range paths {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s: rm left %s", m.name, p)
		}
	}
	// Whatever else is named after the project.
	dirs := []string{live.cache, live.config, live.data, live.run, filepath.Join(live.home, ".ssh")}
	if m.config != live.config {
		dirs = append(dirs, m.config)
	}
	for _, dir := range dirs {
		filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && (strings.Contains(d.Name(), m.key) || strings.Contains(d.Name(), m.name+".")) {
				t.Errorf("%s: rm left %s", m.name, p)
			}
			return nil
		})
	}
	if pids := procsUnder(m.markers(), ancestors()); len(pids) > 0 {
		var cmds []string
		for _, p := range pids {
			b, _ := os.ReadFile("/proc/" + strconv.Itoa(p) + "/cmdline")
			cmds = append(cmds, fmt.Sprintf("%d: %s", p, strings.ReplaceAll(string(b), "\x00", " ")))
		}
		t.Errorf("%s: processes left after rm:\n%s", m.name, indent(strings.Join(cmds, "\n")))
	}
	if m.backend != "vm" {
		if out, err := engineCmd(m.backend, 30*time.Second, "inspect", "--format", "{{.State.Status}}", m.vmName()); err == nil {
			t.Errorf("%s: the container is still there: %s", m.name, out)
		}
	}
	var ls struct {
		Machines []struct {
			Name string `json:"name"`
		} `json:"machines"`
	}
	m.unattended(t, &ls, "ls")
	for _, x := range ls.Machines {
		if x.Name == m.name {
			t.Errorf("%s: unattended ls still lists it: %+v", m.name, ls.Machines)
		}
	}
}

// rmAndCheck removes m with rm in a terminal (yes to each question) and
// checks it left nothing.
func rmAndCheck(t testing.TB, m *machine, args ...string) {
	t.Helper()
	out, err := rmTerminal(m, 3*time.Minute, append([]string{"rm"}, args...)...)
	m.mu.Lock()
	m.removed = true
	m.mu.Unlock()
	if err != nil {
		t.Fatalf("%s: rm: %v\n%s", m.name, err, indent(out))
	}
	t.Logf("%s: rm:\n%s", m.name, indent(out))
	assertRemoved(t, m)
	m.releaseSlot()
}

// treeState is what a dir tree holds: each path's size and mtime.
type treeState map[string]string

func snapshot(dirs ...string) treeState {
	st := treeState{}
	for _, d := range dirs {
		filepath.WalkDir(d, func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			info, err := e.Info()
			if err != nil {
				return nil
			}
			v := info.Mode().String()
			if !e.IsDir() {
				v += fmt.Sprintf(" %d %d", info.Size(), info.ModTime().UnixNano())
			}
			st[p] = v
			return nil
		})
	}
	return st
}

// diff lists what changed from a to b, but for paths ignore matches.
func (a treeState) diff(b treeState, ignore func(string) bool) []string {
	var d []string
	for p, v := range a {
		if ignore(p) {
			continue
		}
		if w, ok := b[p]; !ok {
			d = append(d, "removed "+p)
		} else if w != v {
			d = append(d, "changed "+p)
		}
	}
	for p := range b {
		if _, ok := a[p]; !ok && !ignore(p) {
			d = append(d, "added "+p)
		}
	}
	sort.Strings(d)
	return d
}

// writesNothing runs vmchamp args and checks it changed no file of the
// run: the host dirs before and after, but for the logs the running
// machines write meanwhile.
func writesNothing(t testing.TB, m *machine, args ...string) string {
	t.Helper()
	dirs := []string{live.cache, live.config, live.data, live.run, live.home}
	slotsBefore := live.slots.state()
	before := snapshot(dirs...)
	out, err := m.run(t, cmdTimeout, args...)
	if err != nil && !strings.Contains(out, m.name) {
		t.Fatalf("%s: vmchamp %v: %v\n%s", m.name, args, err, indent(out))
	}
	after := snapshot(dirs...)
	slotsAfter := live.slots.state()
	live.mu.Lock()
	var others []*machine
	for _, o := range live.machines {
		if o != m {
			others = append(others, o)
		}
	}
	live.mu.Unlock()
	// Running machines write their logs and disks meanwhile.
	busy := regexp.MustCompile(`\.log(\.1)?$|\.err$|/root\.(raw|qcow2)$`)
	m.slotMu.Lock()
	own := map[bool]int{true: 1}[m.slot]
	m.slotMu.Unlock()
	building := buildingElsewhere(m, othersBusy(slotsBefore, slotsAfter, own))
	queued := othersQueued(after)
	ignore := func(p string) bool {
		if busy.MatchString(p) || building(p) || queued(p) {
			return true
		}
		for _, o := range others {
			// Another test's machine, which may be busy meanwhile.
			if strings.Contains(p, o.key) || strings.Contains(p, o.vmName()) || strings.HasPrefix(p, o.runtimeDir()) ||
				strings.Contains(p, "/"+o.name+".conf") || strings.Contains(p, "/"+o.name+".known_hosts") || strings.HasPrefix(p, o.homeDir()) {
				return true
			}
		}
		return false
	}
	if d := before.diff(after, ignore); len(d) > 0 {
		t.Errorf("%s: vmchamp %v wrote:\n%s", m.name, args, indent(strings.Join(d, "\n")))
	}
	return out
}

// othersQueued ignores lock queue changes (engine.takeTicket) by other
// runs waiting meanwhile: tickets <time>-<pid>-<seq> come and go, queue
// dirs with them, and waiters clear dead runs' tickets. A ticket left
// behind by a run that is gone (the command's own, or an uncleared dead
// one) still counts.
func othersQueued(after treeState) func(string) bool {
	queues := filepath.Join(live.cache, "vmchamp", "queues")
	return func(p string) bool {
		rel, err := filepath.Rel(queues, p)
		if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
			return false
		}
		parts := strings.Split(rel, "/")
		switch {
		case len(parts) < 2:
			return true // the queues' dir, a queue's
		case len(parts) > 2:
			return false // no ticket
		}
		if _, ok := after[p]; !ok {
			return true // gone: its run's, or a waiter cleared it
		}
		f := strings.Split(strings.TrimPrefix(parts[1], "."), "-")
		if len(f) != 3 {
			return false
		}
		pid, err := strconv.Atoi(f[1])
		return err == nil && pidAlive(pid)
	}
}

// buildingElsewhere ignores the shared paths that other stories' builds,
// boots, removals and prunes may write meanwhile (builder, caches, locks,
// other bases and runtime dirs), when stories run in parallel or another
// machine holds a slot. With nothing else running, all of it counts.
func buildingElsewhere(m *machine, othersBusy bool) func(string) bool {
	distrosAtOnce := cfg.parallel >= 2 && len(cfg.distros) >= 2 && m.backend == "vm"
	if !distrosAtOnce && live.stories.Load() < 2 && !othersBusy {
		return func(string) bool { return false }
	}
	ours := filepath.Join(live.cache, "vmchamp")
	shared := []string{
		filepath.Join(ours, "vm", "vmchamp-bases.json"),
		filepath.Join(ours, "containers"),
		filepath.Join(ours, "vm", "builder"),
		filepath.Join(ours, "vm", "kernel"),
		filepath.Join(ours, "oci"),
		// The vm tools a start extracts, and their locks.
		filepath.Join(ours, "vmassets"),
		// A file per build that uses the builder.
		filepath.Join(ours, "qbuilder-users"),
		// Every vm boot locks, fills and prunes this (ensureGuestBin).
		filepath.Join(ours, "vm", "guestbin"),
	}
	// Runtime dirs besides m's, the builder's included.
	run, mine := filepath.Join(live.run, "vmchamp")+"/", m.runtimeDir()
	bases := filepath.Join(ours, "vm", "bases") + "/"
	own := ""
	if b := baseOf(m); b != "" {
		own = bases + b
	}
	return func(p string) bool {
		for _, d := range shared {
			if p == d || strings.HasPrefix(p, d+"/") {
				return true
			}
		}
		if sharedLockFile(ours, p) {
			return true
		}
		if strings.HasPrefix(p, run) && p != mine && !strings.HasPrefix(p, mine+"/") {
			return true
		}
		return strings.HasPrefix(p, bases) && (own == "" || p != own && !strings.HasPrefix(p, own+"/"))
	}
}

// pidAlive tells whether pid runs (and is no zombie).
func pidAlive(pid int) bool {
	if pid <= 0 || syscall.Kill(pid, 0) != nil {
		return false
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	i := strings.LastIndexByte(string(b), ')')
	return i < 0 || !strings.HasPrefix(string(b[i+1:]), " Z")
}

// exeName is the base name of pid's executable.
func exeName(pid int) string {
	p, _ := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
	return filepath.Base(p)
}

// confined checks that pid (vhost-device-vsock) runs as `vmchamp confine`
// leaves it: no_new_privs and a seccomp filter (Landlock leaves no trace in
// /proc; see engine's TestConfineFiles).
func confined(t *testing.T, pid int) {
	t.Helper()
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		t.Errorf("pid %d: %v", pid, err)
		return
	}
	for _, w := range []string{"\nNoNewPrivs:\t1\n", "\nSeccomp:\t2\n"} {
		if !strings.Contains(string(b), w) {
			t.Errorf("pid %d (%s) is not confined: no %q in its status", pid, exeName(pid), strings.TrimSpace(w))
		}
	}
}
