package netd

// Regression tests of netd's findings of the security audit 2026-12-05:
// NETD-3, -4, -5, -7, -8.

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/checksum"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
)

// TestSwitchEndsFlowsStillDialing: a flow whose dial is still under way
// at a mode switch (the far end holds its SYN-ACK back) is ended by the
// switch if the new mode refuses it: not left to complete afterwards,
// vetted by the old mode (NETD-3).
func TestSwitchEndsFlowsStillDialing(t *testing.T) {
	t.Parallel()
	ln := echoTCP(t)
	port := uint16(ln.Addr().(*net.TCPAddr).Port)
	release, entered := make(chan struct{}), make(chan struct{}, 1)
	dial := func(ctx context.Context, network string, ap netip.AddrPort) (net.Conn, error) {
		entered <- struct{}{}
		<-release // a slow SYN-ACK
		return dialNet(ctx, network, ap)
	}
	n, c, _ := vm(t, Config{Policy: egress.All(), HostAlias: true, Mode: "all", Dial: dial})
	s := guest(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	type res struct {
		c   net.Conn
		err error
	}
	done := make(chan res, 1)
	go func() {
		gc, err := dialGuest(ctx, s, netip.AddrPortFrom(HostAlias, port))
		done <- res{gc, err}
	}()
	<-entered // the SYN is at netd, its dial waits
	n.SetMode("internet", egress.Internet(), false)
	close(release)
	r := <-done
	if r.err != nil {
		return // reset: refused
	}
	defer r.c.Close()
	r.c.SetDeadline(time.Now().Add(3 * time.Second))
	r.c.Write([]byte("still here\n"))
	b := make([]byte, 64)
	if k, err := r.c.Read(b); err == nil {
		t.Errorf("after the switch to internet the guest still talks to the host's loopback: read %q", b[:k])
	}
}

// TestSwitchEndsFlowsInPeek: a filtered flow that has not shown its name
// yet (it sends its ClientHello late) is ended by a switch to rules
// that do not allow it, at once, not after peekWait (NETD-3).
func TestSwitchEndsFlowsInPeek(t *testing.T) {
	t.Parallel()
	ln := echoTCP(t)
	dial := func(ctx context.Context, network string, ap netip.AddrPort) (net.Conn, error) {
		return dialNet(ctx, network, ln.Addr().(*net.TCPAddr).AddrPort())
	}
	n, c, _ := vm(t, Config{Policy: filter(t, "allow name/https ok.test:@https\n"), Mode: "filtered", Dial: dial,
		upstream: filterResolver{net.DefaultResolver}})
	s := guest(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ask(t, s, false, "ok.test.", dns.TypeA, 0)
	gc, err := dialGuest(ctx, s, netip.AddrPortFrom(okIP, 443))
	if err != nil {
		t.Fatal(err)
	}
	defer gc.Close()
	time.Sleep(200 * time.Millisecond) // in its peek: no ClientHello sent
	n.SetMode("filtered", filter(t, "allow name/https other.test:@https\n"), false)
	gc.SetReadDeadline(time.Now().Add(peekWait / 2))
	if _, err := gc.Read(make([]byte, 1)); err == nil || !isReset(err) {
		t.Errorf("the flow in its peek stayed after the switch: %v", err)
	}
}

// TestTCPBudget: a flow gets the full buffers while there is room,
// smaller ones as the budget runs out, the least past it; a release
// gives them back.
func TestTCPBudget(t *testing.T) {
	t.Parallel()
	b := &tcpBudget{total: 16 << 20}
	first := b.reserve()
	if first.stack != maxStackBuf || first.pipe != maxPipeBuf {
		t.Errorf("first flow: %+v", first)
	}
	var all []flowBufs
	for range 4096 {
		all = append(all, b.reserve())
	}
	last := all[len(all)-1]
	if last.stack != minStackBuf || last.pipe != minPipeBuf {
		t.Errorf("past the budget: %+v", last)
	}
	floor := int64(4096 * (2*minStackBuf + 2*minPipeBuf))
	if b.used > b.total+floor {
		t.Errorf("used %d, more than the budget %d and the least for each (%d)", b.used, b.total, floor)
	}
	first.release()
	first.release()
	for _, f := range all {
		f.release()
	}
	if b.used != 0 {
		t.Errorf("used %d after all released", b.used)
	}
}

// TestStalledFlowsMemory: guest flows whose far end accepts but never
// reads pin a bounded amount of netd's memory, not gVisor's receive
// buffer grown to 8 MiB each (GiBs at maxTCP) (NETD-4).
func TestStalledFlowsMemory(t *testing.T) {
	const n = 64
	setVar(t, &limits.tcpMem, 8<<20)
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var hmu sync.Mutex
	var held []net.Conn
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.(*net.TCPConn).SetReadBuffer(4096) // reads nothing
			hmu.Lock()
			held = append(held, c)
			hmu.Unlock()
		}
	}()
	defer func() {
		hmu.Lock()
		for _, c := range held {
			c.Close()
		}
		hmu.Unlock()
	}()
	dial := func(ctx context.Context, network string, ap netip.AddrPort) (net.Conn, error) {
		return dialNet(ctx, network, ln.Addr().(*net.TCPAddr).AddrPort())
	}
	_, c, _ := vmOn(t, Config{Policy: egress.All(), Dial: dial, MTU: MTU}, false)
	s := guest(t, c)
	// The guest's own send buffers small: the heap growth is netd's.
	s.SetTransportProtocolOption(tcp.ProtocolNumber, &tcpip.TCPSendBufferSizeRangeOption{Min: 4 << 10, Default: 64 << 10, Max: 64 << 10})
	var before, after runtime.MemStats
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&before)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	buf := make([]byte, 256<<10)
	var sent int64
	var conns []net.Conn
	for i := range n {
		gc, err := dialGuest(ctx, s, netip.AddrPortFrom(netip.MustParseAddr("93.184.0.7"), uint16(1000+i)))
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, gc)
		for {
			gc.SetWriteDeadline(time.Now().Add(20 * time.Millisecond))
			k, err := gc.Write(buf)
			sent += int64(k)
			if err != nil {
				break
			}
		}
	}
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&after)
	grew := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	t.Logf("%d stalled flows: guest wrote %d MiB; heap +%d MiB (both stacks), %d KiB/flow", n, sent>>20, grew>>20, grew/n>>10)
	// The budget, the least for each flow past it, gVisor's overhead
	// and the guest's own side; unbounded it was ~260 MiB.
	if grew > 48<<20 {
		t.Errorf("%d stalled flows pin %d MiB of heap", n, grew>>20)
	}
	for _, gc := range conns {
		gc.Close()
	}
}

// hostServer is an HTTP server on the host's loopback that notes the
// Host of each request it gets, and on /up with an Upgrade header
// switches protocols (101) and echoes what comes then.
type hostServer struct {
	ln    net.Listener
	mu    sync.Mutex
	hosts []string
}

func newHostServer(t *testing.T) *hostServer {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	hs := &hostServer{ln: ln}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		hs.mu.Lock()
		hs.hosts = append(hs.hosts, r.Host)
		hs.mu.Unlock()
		if r.URL.Path == "/up" && r.Header.Get("Upgrade") != "" {
			c, rw, err := w.(http.Hijacker).Hijack()
			if err != nil {
				return
			}
			defer c.Close()
			rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: x\r\nConnection: Upgrade\r\n\r\n")
			rw.Flush()
			io.Copy(c, rw)
			return
		}
		fmt.Fprintf(w, "%s %d\n", r.Host, len(body))
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return hs
}

func (hs *hostServer) seen() []string {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	return slices.Clone(hs.hosts)
}

// since is what the server saw past its first before requests, once it
// saw n of them or 5 s passed: a request may reach it only after the
// guest's flow ended.
func (hs *hostServer) since(before, n int) []string {
	for end := time.Now().Add(5 * time.Second); len(hs.seen()) < before+n && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	return hs.seen()[before:]
}

// TestFilteredHTTPEveryRequest: on a flow a name/http rule takes, each
// request's Host is checked, not only the first one's (keep-alive,
// pipelining): a request for a Host the rules do not allow ends the
// flow before a byte of it reaches the server (NETD-5, LC-5).
func TestFilteredHTTPEveryRequest(t *testing.T) {
	t.Parallel()
	hs := newHostServer(t)
	dial := func(ctx context.Context, network string, ap netip.AddrPort) (net.Conn, error) {
		return dialNet(ctx, network, hs.ln.Addr().(*net.TCPAddr).AddrPort())
	}
	_, c, l := vm(t, Config{Policy: filter(t, "allow name/http ok.test:@http\nallow name/http ads.test:@http\n"), Dial: dial,
		upstream: filterResolver{net.DefaultResolver}})
	s := guest(t, c)
	start := time.Now()
	// dial connects the guest to ok.test:80, each dial with its own
	// time; a failure says which and when (seen once in a full run on 2026-12-09: a
	// dial past a deadline then shared by the whole test).
	dial2 := func(what string) *gonet.TCPConn {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		t0 := time.Now()
		gc, err := dialGuest(ctx, s, netip.AddrPortFrom(okIP, 80))
		if err != nil {
			t.Fatalf("%s: dial: %v after %v (%v into the test)", what, err, time.Since(t0).Round(time.Millisecond), time.Since(start).Round(time.Millisecond))
		}
		return gc
	}
	ask(t, s, false, "ok.test.", dns.TypeA, 0)
	ask(t, s, false, "ads.test.", dns.TypeA, 0)

	// conn sends each of reqs (one write each) and reads a response
	// for each request in it, until the flow ends.
	conn := func(what string, reqs ...string) string {
		gc := dial2(what)
		defer gc.Close()
		var got strings.Builder
		br := bufio.NewReader(gc)
		for _, r := range reqs {
			gc.SetDeadline(time.Now().Add(5 * time.Second))
			if _, err := gc.Write([]byte(r)); err != nil {
				break
			}
			for range requests(r) {
				resp, err := http.ReadResponse(br, nil)
				if err != nil {
					return got.String()
				}
				body, _ := io.ReadAll(resp.Body)
				fmt.Fprintf(&got, "%s: %s", resp.Status, body)
			}
		}
		return got.String()
	}
	get := func(host string) string { return "GET / HTTP/1.1\r\nHost: " + host + "\r\n\r\n" }

	for _, c := range []struct {
		name  string
		reqs  []string
		hosts []string // what the server saw
		log   string   // in the deny log
	}{
		{"keep-alive", []string{get("ok.test"), get("evil.test"), get("ok.test")}, []string{"ok.test"}, "deny tcp 93.184.0.7:80: HTTP Host evil.test: no rule allows it"},
		{"pipelined", []string{get("ok.test") + get("evil.test")}, []string{"ok.test"}, "HTTP Host evil.test: no rule allows it"},
		{"two allowed", []string{get("ok.test"), get("ads.test")}, []string{"ok.test", "ads.test"}, ""},
		// A Host inside a body is not a request: the framing is read.
		{"chunked body", []string{"POST / HTTP/1.1\r\nHost: ok.test\r\nTransfer-Encoding: chunked\r\n\r\n1a\r\nGET / HTTP/1.1\r\nHost: ev\r\n\r\n0\r\n\r\n" + get("ads.test")}, []string{"ok.test", "ads.test"}, ""},
		{"length body", []string{"POST / HTTP/1.1\r\nHost: ok.test\r\nContent-Length: 35\r\n\r\nGET / HTTP/1.1\r\nHost: evil.test\r\n\r\n" + get("ok.test")}, []string{"ok.test", "ok.test"}, ""},
		{"both framings", []string{"POST / HTTP/1.1\r\nHost: ok.test\r\nContent-Length: 5\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n"}, nil, "both Transfer-Encoding and Content-Length"},
		// The absolute-form URI is what Go reads; a server may go by
		// the Host field: both are checked.
		{"absolute form", []string{"GET http://ok.test/ HTTP/1.1\r\nHost: evil.test\r\n\r\n"}, nil, "HTTP Host evil.test: no rule allows it"},
		{"h2c", []string{"GET / HTTP/1.1\r\nHost: ok.test\r\nConnection: Upgrade, HTTP2-Settings\r\nUpgrade: h2c\r\nHTTP2-Settings: AAMAAABkAARAAAAAAAIAAAAA\r\n\r\n"}, nil, "an HTTP/2 upgrade (h2c)"},
		{"garbage later", []string{get("ok.test"), "\x16\x03\x01 not http\r\n\r\n"}, []string{"ok.test"}, "not an HTTP request"},
	} {
		before := len(hs.seen())
		out := conn(c.name, c.reqs...)
		got := hs.since(before, len(c.hosts))
		if !slices.Equal(got, c.hosts) {
			t.Errorf("%s: the server saw %q, want %q (got back %q)", c.name, got, c.hosts, out)
		}
		if c.log != "" {
			l.waitLog(t, c.log)
		}
	}

	// An Upgrade as the first request: once the server switched
	// protocols, the bytes go as they are.
	gc := dial2("upgrade first")
	gc.SetDeadline(time.Now().Add(5 * time.Second))
	gc.Write([]byte("GET /up HTTP/1.1\r\nHost: ok.test\r\nUpgrade: x\r\nConnection: Upgrade\r\n\r\n"))
	br := bufio.NewReader(gc)
	if line, err := br.ReadString('\n'); err != nil || !strings.HasPrefix(line, "HTTP/1.1 101") {
		t.Fatalf("upgrade: %q %v", line, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}
	gc.Write([]byte(get("evil.test"))) // not HTTP any more: echoed
	if line, err := br.ReadString('\n'); err != nil || line != "GET / HTTP/1.1\r\n" {
		t.Errorf("after the upgrade: %q %v", line, err)
	}
	gc.Close()
	// Not as the first request: refused.
	before := len(hs.seen())
	conn("upgrade later", get("ok.test"), "GET /up HTTP/1.1\r\nHost: ok.test\r\nUpgrade: x\r\nConnection: Upgrade\r\n\r\n")
	if got := hs.since(before, 1); !slices.Equal(got, []string{"ok.test"}) {
		t.Errorf("a later Upgrade reached the server: %q", got)
	}
	l.waitLog(t, "an HTTP Upgrade or CONNECT that is not the first request")
	// An Upgrade the server does not take: still HTTP, still checked.
	before = len(hs.seen())
	conn("upgrade not taken", "GET /no HTTP/1.1\r\nHost: ok.test\r\nUpgrade: x\r\nConnection: Upgrade\r\n\r\n", get("evil.test"))
	if got := hs.since(before, 1); !slices.Equal(got, []string{"ok.test"}) {
		t.Errorf("after an Upgrade not taken the server saw %q", got)
	}
}

// requests is how many HTTP requests s holds, read as a server does.
func requests(s string) int {
	br := bufio.NewReader(strings.NewReader(s))
	for n := 0; ; n++ {
		r, err := http.ReadRequest(br)
		if err != nil {
			return n
		}
		io.Copy(io.Discard, r.Body)
	}
}

// TestDNSTCPConnsCapped: DNS over TCP connections to the gateway are
// capped (maxDNSTCP): past the cap the oldest is closed (NETD-7).
func TestDNSTCPConnsCapped(t *testing.T) {
	setVar(t, &limits.maxDNSTCP, 4)
	_, c, _ := vm(t, Config{Policy: filter(t, "allow name/https ok.test:@https\n"), upstream: filterResolver{net.DefaultResolver}})
	s := guest(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var conns []net.Conn
	for range 6 {
		conns = append(conns, dnsTCP(t, ctx, s))
	}
	for i, dc := range conns {
		dc.SetDeadline(time.Now().Add(3 * time.Second))
		q := new(dns.Msg)
		q.SetQuestion("ok.test.", dns.TypeA)
		c := &dns.Conn{Conn: dc}
		err := c.WriteMsg(q)
		if err == nil {
			_, err = c.ReadMsg()
		}
		if open := err == nil; open != (i >= 2) {
			t.Errorf("connection %d: open %v (%v)", i, open, err)
		}
	}
}

// TestUnspecifiedDst: no flow to 0.0.0.0/8, whatever the mode or rules
// say: Linux takes 0.0.0.0 for the host itself. gVisor drops TCP and UDP
// to it before a forwarder, but not pings (NETD-8).
func TestUnspecifiedDst(t *testing.T) {
	t.Parallel()
	ports := NewPorts(t.TempDir())
	srv := echoTCP(t)
	echoPort := uint16(srv.Addr().(*net.TCPAddr).Port)
	var mu sync.Mutex
	var dialed []string
	dial := func(ctx context.Context, network string, ap netip.AddrPort) (net.Conn, error) {
		mu.Lock()
		dialed = append(dialed, ap.String())
		mu.Unlock()
		return dialNet(ctx, network, ap)
	}
	for _, tc := range []struct {
		name string
		p    egress.Policy
	}{
		{"all", egress.All()},
		{"filtered-0.0.0.0/0", filter(t, "allow ip/tcp 0.0.0.0/0:1-65535\nallow ip/icmp 0.0.0.0/0\n")},
		{"filtered-0.0.0.0/8", filter(t, "allow ip/tcp 0.0.0.0/8:1-65535\nallow ip/icmp 0.0.0.0/8\n")},
		{"internet", egress.Internet()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mu.Lock()
			dialed = nil
			mu.Unlock()
			fp := &fakePing{sent: make(chan netip.Addr, 8), replies: make(chan []byte, 8)}
			_, c, _ := vm(t, Config{Policy: tc.p, HostAlias: tc.name != "internet", Ports: ports, Dial: dial,
				ping: func(netip.Addr, uint16) (pingConn, error) { return fp, nil }})
			ch := frames(c)
			for _, a := range []string{"0.0.0.0", "0.1.2.3"} {
				dst := netip.MustParseAddr(a)
				writeFrame(t, c, ipFrame(GuestIP, dst, header.ICMPv4ProtocolNumber, echo(77, 1), gwMAC()))
				writeFrame(t, c, synFrame(netip.AddrPortFrom(dst, echoPort), 40000))
			}
			synAck := func(ip header.IPv4) {
				if ip.TransportProtocol() == header.TCPProtocolNumber && header.TCP(ip.Payload()).Flags().Contains(header.TCPFlagSyn|header.TCPFlagAck) {
					t.Errorf("a SYN to %s answered with SYN-ACK", netipAddr(ip.SourceAddress()))
				}
			}
			// The link hands frames on in order and a ping out at once:
			// past the gateway's answer to a ping the frames above are
			// through.
			writeFrame(t, c, ipFrame(GuestIP, Gateway, header.ICMPv4ProtocolNumber, echo(78, 1), gwMAC()))
			await(t, c, ch, func(ip header.IPv4) bool {
				synAck(ip)
				return icmpFrom(Gateway)(ip) && header.ICMPv4(ip.Payload()).Type() == header.ICMPv4EchoReply
			})
			for len(fp.sent) > 0 {
				t.Errorf("pinged %s", <-fp.sent)
			}
			// A moment more for a forwarder's dial and its SYN-ACK.
			timeout := time.After(200 * time.Millisecond)
			for {
				select {
				case f := <-ch:
					if len(f) > header.EthernetMinimumSize && header.Ethernet(f).Type() == header.IPv4ProtocolNumber {
						synAck(header.IPv4(f[header.EthernetMinimumSize:]))
					}
					continue
				case <-timeout:
				}
				break
			}
			mu.Lock()
			if len(dialed) > 0 {
				t.Errorf("dialed %v", dialed)
			}
			mu.Unlock()
		})
	}
}

// synFrame is a raw TCP SYN from the guest to dst.
func synFrame(dst netip.AddrPort, srcPort uint16) []byte {
	tcp := make([]byte, header.TCPMinimumSize)
	header.TCP(tcp).Encode(&header.TCPFields{
		SrcPort: srcPort, DstPort: dst.Port(), SeqNum: 1000, DataOffset: header.TCPMinimumSize,
		Flags: header.TCPFlagSyn, WindowSize: 65535,
	})
	xsum := header.PseudoHeaderChecksum(header.TCPProtocolNumber, addr(GuestIP), addr(dst.Addr()), uint16(len(tcp)))
	header.TCP(tcp).SetChecksum(^checksum.Checksum(tcp, xsum))
	return ipFrame(GuestIP, dst.Addr(), header.TCPProtocolNumber, tcp, gwMAC())
}
