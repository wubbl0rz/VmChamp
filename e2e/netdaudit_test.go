//go:build vmlive

package e2e

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// TestNetdAudit: the findings of the security audit 2026-12-05 in
// netd (NETD-*, VV-*), each live on a Debian machine of each backend of VMCHAMP_LIVE_BACKENDS,
// started in filtered:
//
//   - name-own-addresses (NETD-1/2): under allow ip/icmp @internet every
//     name resolves, but a name/https allow does not take another
//     name's address with its server name (curl --resolve).
//   - http-every-request (NETD-5, LC-5): the second request of a
//     keep-alive connection with a Host no rule allows is cut and
//     logged.
//   - dns-tcp-cap (NETD-7): past 64 DNS over TCP connections to the
//     gateway the oldest is closed.
//   - Then network all: unspecified (NETD-8: a ping to 0.1.2.3 is
//     refused), ports-registry (LC-3: a port claimed in the user's
//     registry by a netd of another runtime dir is refused at the host
//     alias), switch-during-dial (NETD-3: a dial held back by the host
//     at the switch to internet is cut, its bytes never arrive),
//     stalled-flows (NETD-4: 128 flows whose far end does not read pin
//     a bounded amount of netd's memory), forged-source (VV-4: a SYN
//     to the host alias from another source than the machine's address
//     is dropped, never dialed).
func TestNetdAudit(t *testing.T) {
	for _, b := range cfg.backends {
		t.Run(b, func(t *testing.T) {
			if b != "vm" {
				if why := engineReady(b); why != "" {
					t.Skipf("%s: %s", b, why)
				}
			}
			m := newMachine(t, machineOpts{backend: b, distro: plan.Debian, role: "naud", network: "filtered"})
			installProbe(t, m)
			m.start(t, buildTimeout) // the base may be built first
			netdAuditFiltered(t, m)
			out := m.must(t, cmdTimeout, "network", "all")
			m.wantNetworkNow(t, "all", "network all", out)
			m.network = "all"
			netdAuditAll(t, m)
		})
	}
}

// netdAuditFiltered: the checks in filtered.
func netdAuditFiltered(t *testing.T, m *machine) {
	allowed, denied := hostOf(allowedURL()), hostOf(cfg.denied)
	gw, _ := netdNet(t, m)
	saveRules(t, m, []string{
		allowedRule(),
		"allow name/http " + allowed + ":@http",
		"allow ip/icmp @internet  # every name resolves",
		"allow ip/tcp " + denied + ":@ssh",
	})
	t.Run("name-own-addresses", func(t *testing.T) {
		needInternet(t)
		if code, out := curl(t, m, "", allowedURL()); !okCode(code) {
			t.Fatalf("%s: %s", allowedURL(), out)
		}
		ip := firstIPv4(m.sh(t, "getent ahostsv4 "+denied+" || true"))
		own := firstIPv4(m.sh(t, "getent ahostsv4 "+allowed+" || true"))
		if ip == "" || own == "" || ip == own {
			t.Fatalf("addresses of %s %q and %s %q", denied, ip, allowed, own)
		}
		mark := m.bridgeMark()
		try := func() (string, string) {
			return curl(t, m, "-k --resolve "+allowed+":443:"+ip, "https://"+allowed+"/")
		}
		if code, out := try(); code != "000" {
			t.Errorf("%s's address (handed out for %s) reached with the server name %s: %s", ip, denied, allowed, out)
		}
		deniedLogged(t, m, mark, "the refusal of "+ip+":443", func(log string) bool {
			return strings.Contains(log, "deny tcp "+ip+":443: ")
		}, func() { try() })
	})
	t.Run("http-every-request", func(t *testing.T) {
		needInternet(t)
		script := fmt.Sprintf(`exec 3<>/dev/tcp/%[1]s/80 || exit 2
printf 'HEAD /debian/ HTTP/1.1\r\nHost: %[1]s\r\n\r\n' >&3
sleep 1
printf 'HEAD / HTTP/1.1\r\nHost: %[2]s\r\nConnection: close\r\n\r\n' >&3
timeout 8 cat <&3 | tr -d '\r' | grep '^HTTP/'
true
`, allowed, denied)
		writeScript(t, m, "keepalive.sh", script)
		mark := m.bridgeMark()
		out := m.sh(t, "bash /work/keepalive.sh")
		t.Logf("status lines:\n%s", indent(out))
		if n := strings.Count(out, "HTTP/"); n != 1 {
			t.Errorf("%d answers on the connection, want 1 (the second request cut)", n)
		}
		deniedLogged(t, m, mark, "the refusal of the second request", func(log string) bool {
			// The log line's key: the flow and the name it carried.
			return strings.Contains(log, ":80: HTTP Host "+denied+":")
		}, func() { m.ssh(t, sshTimeout, "bash /work/keepalive.sh") })
	})
	t.Run("dns-tcp-cap", func(t *testing.T) {
		// 70 connections at once, then a question (example.com A) on
		// the first and on the last: miekg's server closes a connection
		// without a question after 2 s, so all within that.
		script := `gw=$1
fds=()
for i in $(seq 70); do exec {fd}<>/dev/tcp/$gw/53 || { echo "open $i failed"; exit 2; }; fds+=($fd); done
q='\x00\x1d\x12\x34\x01\x00\x00\x01\x00\x00\x00\x00\x00\x00\x07example\x03com\x00\x00\x01\x00\x01'
ask() { printf "$q" >&$1 2>/dev/null; timeout 1 head -c 2 <&$1 | od -An -tx1 | tr -d ' \n'; }
echo "first=$(ask ${fds[0]}) last=$(ask ${fds[69]})"
`
		writeScript(t, m, "dnstcp.sh", script)
		out := strings.TrimSpace(m.sh(t, "bash /work/dnstcp.sh "+gw))
		t.Logf("%s", out)
		if !strings.HasPrefix(out, "first= last=00") {
			t.Errorf("want the first connection closed, the last answered: %q", out)
		}
	})
}

// netdAuditAll: the checks in all.
func netdAuditAll(t *testing.T, m *machine) {
	_, alias := netdNet(t, m)
	t.Run("unspecified", func(t *testing.T) {
		mark := m.bridgeMark()
		if ok, out := pings(t, m, "0.1.2.3"); ok {
			t.Errorf("ping 0.1.2.3: %s", out)
		}
		deniedLogged(t, m, mark, "the refusal of the ping", func(log string) bool {
			// The log's key and the reason's keyword (network all keeps
			// no refusal record).
			return regexp.MustCompile(`deny icmp 0\.1\.2\.3: .*unspecified`).MatchString(log)
		}, func() { pings(t, m, "0.1.2.3") })
	})
	t.Run("forged-source", func(t *testing.T) {
		netdForgedSource(t, m, alias)
	})
	t.Run("ports-registry", func(t *testing.T) {
		// A forward port of a machine of another run (another
		// $XDG_RUNTIME_DIR than this suite's): claimed in the user's
		// registry as its netd would.
		h := listenOn(t, "127.0.0.1")
		port, _ := strconv.Atoi(h.port())
		if out, ok := probeTCP(t, m, alias+":"+h.port()); !ok {
			t.Fatalf("the host's listener at %s:%d before the claim: %s", alias, port, out)
		}
		dir, err := engine.PortsDir()
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(dir, live.run) {
			t.Fatalf("the registry %s is in this run's runtime dir", dir)
		}
		release, err := netd.NewPorts(dir).Claim(uint16(port))
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		sshPortDenied(t, m, alias, port, func() bool { return true })
	})
	t.Run("switch-during-dial", func(t *testing.T) {
		netdSwitchDuringDial(t, m, alias)
	})
	t.Run("stalled-flows", func(t *testing.T) {
		netdStalledFlows(t, m, alias)
	})
}

// writeScript puts a script into the machine's /work.
func writeScript(t testing.TB, m *machine, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(m.dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fullListener listens on the host's 127.0.0.1 with an accept queue the
// host fills itself: a SYN to it is dropped (the dial waits) until
// drain accepts. What each connection then sends is kept.
type fullListener struct {
	ln    net.Listener
	port  int
	fills []net.Conn
	mu    sync.Mutex
	got   bytes.Buffer
	conns atomic.Int32
}

func newFullListener(t *testing.T) *fullListener {
	t.Helper()
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Listen(fd, 0); err != nil {
		t.Fatal(err)
	}
	f := os.NewFile(uintptr(fd), "full")
	ln, err := net.FileListener(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	fl := &fullListener{ln: ln, port: ln.Addr().(*net.TCPAddr).Port}
	t.Cleanup(func() {
		ln.Close()
		for _, c := range fl.fills {
			c.Close()
		}
	})
	// Fill the queue: the first connection takes its one place; more
	// wait as SYNs.
	for range 3 {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		c, err := (&net.Dialer{}).DialContext(ctx, "tcp4", ln.Addr().String())
		cancel()
		if err == nil {
			fl.fills = append(fl.fills, c)
		}
	}
	return fl
}

// drain accepts from now on, keeping what the connections send.
func (fl *fullListener) drain() {
	go func() {
		for {
			c, err := fl.ln.Accept()
			if err != nil {
				return
			}
			fl.conns.Add(1)
			go func() {
				defer c.Close()
				c.SetReadDeadline(time.Now().Add(20 * time.Second))
				b := make([]byte, 256)
				for {
					k, err := c.Read(b)
					fl.mu.Lock()
					fl.got.Write(b[:k])
					fl.mu.Unlock()
					if err != nil {
						return
					}
				}
			}()
		}
	}()
}

func (fl *fullListener) received() string {
	fl.mu.Lock()
	defer fl.mu.Unlock()
	return fl.got.String()
}

// netdSwitchDuringDial: m (all) connects to the host's localhost at the
// host alias, where the host holds the dial back (a full accept queue);
// network internet meanwhile; then the host accepts. The flow, vetted
// by all, is cut at the switch: nothing of it reaches the host.
func netdSwitchDuringDial(t *testing.T, m *machine, alias string) {
	fl := newFullListener(t)
	writeScript(t, m, "dial.sh", fmt.Sprintf(`rm -f /work/dial.out
timeout 30 bash -c 'exec 3<>/dev/tcp/%s/%d || exit 3; echo connected; echo still-here >&3; sleep 5' >/work/dial.out 2>&1
echo "rc=$?" >>/work/dial.out
`, alias, fl.port))
	m.sh(t, "nohup bash /work/dial.sh </dev/null >/dev/null 2>&1 &")
	time.Sleep(2 * time.Second) // the SYN is at netd, its dial waits
	out := m.must(t, cmdTimeout, "network", "internet")
	m.wantNetworkNow(t, "internet", "network internet", out)
	fl.drain()
	var res string
	waitUntil(t, 45*time.Second, "the dial's end in the machine", func() (bool, string) {
		b, _ := os.ReadFile(filepath.Join(m.dir, "dial.out"))
		res = string(b)
		return strings.Contains(res, "rc="), res
	})
	time.Sleep(2 * time.Second)
	t.Logf("in the machine: %q; the host got %d connections, %q", res, fl.conns.Load(), fl.received())
	if strings.Contains(fl.received(), "still-here") {
		t.Errorf("a flow vetted by all reached the host's localhost after the switch to internet: %q", fl.received())
	}
	out = m.must(t, cmdTimeout, "network", "all")
	m.wantNetworkNow(t, "all", "network all again", out)
}

// netdStalledFlows: m (all) opens 128 connections to a host listener
// that accepts and never reads, and writes into each until it blocks:
// netd's memory grows by a bounded amount (its flows' budget, 128 MiB,
// and the least per flow past it), not ~4 MiB per flow as before.
func netdStalledFlows(t *testing.T, m *machine, alias string) {
	const flows = 128
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var held []net.Conn
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.(*net.TCPConn).SetReadBuffer(4096)
			mu.Lock()
			held = append(held, c)
			mu.Unlock()
		}
	}()
	defer func() {
		ln.Close()
		mu.Lock()
		for _, c := range held {
			c.Close()
		}
		mu.Unlock()
	}()
	pid := netdPid(m)
	if pid == 0 {
		t.Fatal("no netd runs")
	}
	before := rssKiB(pid)
	port := ln.Addr().(*net.TCPAddr).Port
	writeScript(t, m, "stall.sh", fmt.Sprintf(`for i in $(seq %d); do
  timeout 40 bash -c 'exec 3<>/dev/tcp/%s/%d && head -c 64M /dev/zero >&3' 2>/dev/null &
done
wait
`, flows, alias, port))
	m.sh(t, "nohup bash /work/stall.sh </dev/null >/dev/null 2>&1 &")
	waitUntil(t, 60*time.Second, "the flows at the host", func() (bool, string) {
		mu.Lock()
		defer mu.Unlock()
		return len(held) >= flows, strconv.Itoa(len(held))
	})
	time.Sleep(10 * time.Second) // the buffers fill
	after := rssKiB(pid)
	grew := (after - before) >> 10
	t.Logf("%d stalled flows: netd's RSS %d → %d MiB (+%d MiB)", flows, before>>10, after>>10, grew)
	if grew > 200 {
		t.Errorf("%d stalled flows grew netd's RSS by %d MiB", flows, grew)
	}
}

// rssKiB is pid's resident memory in KiB (0 if unknown).
func rssKiB(pid int) int64 {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	for line := range strings.SplitSeq(string(b), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "VmRSS:" {
			v, _ := strconv.ParseInt(f[1], 10, 64)
			return v
		}
	}
	return 0
}

// netdForgedSource (VV-4): root in the machine m (network all) sends
// raw SYNs to a host listener at the host alias from addresses not its
// own (another in its subnet, netd's own, outside): none arrives, the
// bridge log says netd dropped them; the same SYN from the machine's
// own address arrives (so the probe's SYNs do reach netd).
func netdForgedSource(t *testing.T, m *machine, alias string) {
	gw, _ := netdNet(t, m)
	g := netip.MustParseAddr(gw).As4()
	other, guest := g, g
	other[3], guest[3] = 99, 15
	h := listenOn(t, "127.0.0.1")
	dst := alias + ":" + h.port()
	mark := m.bridgeMark()
	for _, src := range []string{netip.AddrFrom4(other).String(), gw, "192.168.7.7"} {
		out, err := m.ssh(t, sshTimeout, "sudo /work/probe spoof "+src+" "+dst)
		if err != nil && m.backend == "podman" && strings.Contains(out, "raw socket: operation not permitted") {
			// Podman's default capability set has no NET_RAW (Docker's
			// has): root in the machine opens no raw socket to forge with.
			t.Skipf("probe spoof %s: no CAP_NET_RAW on Podman: %s", src, strings.TrimSpace(out))
		}
		if err != nil {
			t.Fatalf("probe spoof %s: %v\n%s", src, err, indent(out))
		}
	}
	time.Sleep(time.Second)
	if n := h.hits.Load(); n != 0 {
		t.Errorf("forged sources: %d connections at the host's listener, want none", n)
	}
	deniedLogged(t, m, mark, "the forged source", func(log string) bool {
		// The log line's key: a source not the machine's is dropped.
		return strings.Contains(log, "deny ipv4 from 192.168.7.7:")
	}, func() { m.ssh(t, sshTimeout, "sudo /work/probe spoof 192.168.7.7 "+dst) })
	own := netip.AddrFrom4(guest).String()
	if out, err := m.ssh(t, sshTimeout, "sudo /work/probe spoof "+own+" "+dst); err != nil {
		t.Fatalf("probe spoof %s: %v\n%s", own, err, indent(out))
	}
	deadline := time.Now().Add(5 * time.Second)
	for h.hits.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if h.hits.Load() == 0 {
		t.Errorf("a raw SYN from the machine's own address %s did not arrive: the check above proves nothing", own)
	}
}
