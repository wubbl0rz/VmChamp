package netd

// Network mode filtered (egress.Filter): a DNS of netd's own on the
// gateway that answers only the names the rules allow, and TCP flows
// that show their name (TLS server name, HTTP Host) before they are
// dialed, where a name rule needs it.

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"golang.org/x/time/rate"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
)

const (
	peekWait   = 10 * time.Second // for a flow's first bytes (ClientHello, request head)
	maxHead    = 64 << 10         // an HTTP request head
	lookupWait = 10 * time.Second // the host's resolver, per question
	maxLookups = 64               // questions resolved at once; more: SERVFAIL
)

// The host lookups one machine's DNS may make: a token bucket of
// lookupBurst, refilled at lookupRate a second; over it: SERVFAIL. A
// name allowed only by a wildcard (*.example.com) can be asked for
// without end, each name a lookup by the host's resolver. Normal use is
// far below: a guest resolves a few dozen names to start, an install or
// a build some hundreds at most, each name once per TTL (30 s) and
// cached or not, so the burst takes a cold start of all of them at once
// and the rate a busy crawler; a loop over made-up names hits it within
// seconds. Only lookups count: denied names and other types are
// answered from the rules alone.
const (
	lookupRate  = 40  // a second, sustained
	lookupBurst = 400 // at once, from full
)

// filtering is the Policy's Filter in network mode filtered, else nil.
func (n *Net) filtering() *egress.Filter {
	f, _ := n.policy().(*egress.Filter)
	return f
}

// upstream is how filtered's DNS asks the host.
type upstream struct {
	r      resolver
	exists func(ctx context.Context, fqdn string) bool // hostHasName
	rate   *rate.Limiter                               // lookups of this machine
}

// serveFilteredDNS answers what comes to the gateway's port 53 in
// network mode filtered, UDP (uc) and TCP (tl), by the Filter in force:
// A for a name the rules allow (resolved by the host, recorded in the
// Filter), nothing for its other types (NODATA), NXDOMAIN for every
// other name.
func (n *Net) serveFilteredDNS(uc net.PacketConn, tl net.Listener) {
	u := &upstream{r: n.cfg.upstream, exists: n.cfg.exists,
		rate: rate.NewLimiter(cmp.Or(n.cfg.lookupRate, lookupRate), cmp.Or(n.cfg.lookupBurst, lookupBurst))}
	if u.r == nil {
		u.r = net.DefaultResolver
		if u.exists == nil {
			u.exists = hostHasName
		}
	}
	if u.exists == nil {
		u.exists = func(context.Context, string) bool { return false }
	}
	sem := make(chan struct{}, maxLookups)
	h := func(tcp bool) dns.HandlerFunc {
		return func(w dns.ResponseWriter, q *dns.Msg) {
			var m *dns.Msg
			if f := n.filtering(); f == nil {
				// Switched away meanwhile: no answer from the rules.
				m = new(dns.Msg)
				m.SetRcode(q, dns.RcodeServerFailure)
			} else {
				select {
				case sem <- struct{}{}:
					m = n.filteredAnswer(f, u, q)
					<-sem
				default:
					m = new(dns.Msg)
					m.SetRcode(q, dns.RcodeServerFailure)
				}
			}
			size := dns.MaxMsgSize
			if !tcp {
				size = dns.MinMsgSize
				if e := q.IsEdns0(); e != nil {
					size = max(int(e.UDPSize()), dns.MinMsgSize)
				}
			}
			m.Truncate(size)
			w.WriteMsg(m)
		}
	}
	go (&dns.Server{PacketConn: uc, Handler: h(false)}).ActivateAndServe()
	go (&dns.Server{Listener: tl, Handler: h(true)}).ActivateAndServe()
}

// filteredAnswer is the answer to q: only A records, only under the name
// asked (no CNAME chain), each with egress.AnswerTTL; NODATA (NOERROR
// without answers) for an allowed name that has none.
func (n *Net) filteredAnswer(f *egress.Filter, u *upstream, q *dns.Msg) *dns.Msg {
	m := new(dns.Msg)
	m.SetReply(q)
	m.RecursionAvailable = true
	if q.IsEdns0() != nil {
		// EDNS0 asked, EDNS0 answered (RFC 6891): else a resolver such
		// as systemd-resolved takes the server for a lesser one.
		m.SetEdns0(dns.DefaultMsgSize, false)
	}
	if len(q.Question) != 1 {
		m.Rcode = dns.RcodeFormatError
		return m
	}
	qq := q.Question[0]
	na := f.Name(qq.Name)
	name := na.Name
	switch {
	case !na.Allowed:
		m.Rcode = dns.RcodeNameError
		n.recordDNS(na)
		// Once a minute per name and reason: a new rule says so at once.
		n.deny.DenyOnce("dns "+name+" "+na.Why, "deny dns %s: %s (vmchamp filter)", name, na.Why)
		return m
	case na.Service || qq.Qtype != dns.TypeA || qq.Qclass != dns.ClassINET:
		// NODATA: no SRV (apt asks), no AAAA (netd has no IPv6), no
		// HTTPS (ECH would hide the server name). Not looked up (so
		// also for an allowed name that is not there) and not counted.
		return m
	}
	if !u.rate.Allow() {
		m.Rcode = dns.RcodeServerFailure
		n.deny.DenyOnce("dns rate", "deny dns %s: rate limited, more than %g lookups a second (burst %d)", name, float64(u.rate.Limit()), u.rate.Burst())
		return m
	}
	ctx, cancel := context.WithTimeout(context.Background(), lookupWait)
	defer cancel()
	ips, err := u.r.LookupIPAddr(ctx, name+".")
	if err != nil {
		var de *net.DNSError
		switch {
		case !errors.As(err, &de) || !de.IsNotFound:
			m.Rcode = dns.RcodeServerFailure
		case u.rate.Allow() && u.exists(ctx, name+"."):
			// There, but neither A nor AAAA (only MX, TXT, ...): NODATA.
			// Go's resolver says "not found" to both, a second question
			// tells them apart (over the limit: NXDOMAIN, as before).
		default:
			m.Rcode = dns.RcodeNameError
		}
		return m
	}
	var addrs []netip.Addr
	for _, ip := range ips {
		if a, ok := netip.AddrFromSlice(ip.IP); ok && a.Unmap().Is4() {
			addrs = append(addrs, a.Unmap())
		}
	}
	keep, dropped := f.Answer(name, addrs)
	if dropped != "" {
		n.deny.DenyOnce("dns "+name, "deny dns %s: resolves to %s (a rule for the address allows it)", name, dropped)
	}
	for _, a := range keep {
		m.Answer = append(m.Answer, &dns.A{
			Hdr: dns.RR_Header{Name: qq.Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: uint32(egress.AnswerTTL / time.Second)},
			A:   net.IP(a.AsSlice()),
		})
	}
	return m
}

// hostHasName says if the host's DNS servers (/etc/resolv.conf) know
// fqdn: NOERROR to a TXT question, even without an answer (not A:
// systemd-resolved says NXDOMAIN to A for a name with an _ label).
// false if none answers.
func hostHasName(ctx context.Context, fqdn string) bool {
	conf, err := dns.ClientConfigFromFile("/etc/resolv.conf")
	if err != nil {
		return false
	}
	q := new(dns.Msg)
	q.SetQuestion(fqdn, dns.TypeTXT)
	c := &dns.Client{Timeout: 3 * time.Second}
	for _, s := range conf.Servers {
		m, _, err := c.ExchangeContext(ctx, q, net.JoinHostPort(s, conf.Port))
		if err != nil || m.Rcode == dns.RcodeServerFailure || m.Rcode == dns.RcodeRefused {
			continue
		}
		return m.Rcode == dns.RcodeSuccess
	}
	return false
}

// forwardPeek completes the guest's connection to dst, reads its first
// bytes for the name it carries (need), and dials to only if f allows
// that name; those bytes go first. A flow that carries an HTTP Host
// has each of its requests checked (httpRequests), not only the first.
func (n *Net) forwardPeek(r *tcp.ForwarderRequest, fl *tcpFlow, f *egress.Filter, need egress.Need, dst, to netip.AddrPort) {
	in, bufs, ok := n.acceptGuest(r, fl)
	if !ok {
		return
	}
	defer bufs.release()
	in.SetReadDeadline(time.Now().Add(peekWait))
	var head, back []byte
	var out net.Conn // dialed during the peek (PeekAny)
	var name, what string
	var err error
	switch need {
	case egress.PeekAny:
		head, back, out, what, name, err = n.peekAny(fl, in, f, dst, to)
	case egress.PeekTLS:
		what = egress.WhatTLS
		var isTLS bool
		head, isTLS, name, err = egress.Hello(in)
		if !isTLS {
			// Not TLS (or nothing yet): a flow without a name, which a
			// rule for its address may still allow.
			err = nil
		}
	case egress.PeekHTTP:
		what = egress.WhatHTTP
		head, name, _ = httpHost(in) // not HTTP: no name, as above
	}
	if err == nil {
		err = f.FlowName(to, what, name)
	}
	if err != nil {
		n.refused("tcp", dst, err)
		return // fl's end closes in and out
	}
	in.SetReadDeadline(time.Time{})
	if out == nil {
		if out, err = n.dialTCP(fl.ctx, dst, to); err != nil || !fl.add(out) {
			return
		}
	}
	if _, err := in.Write(back); err != nil {
		return
	}
	if what == egress.WhatHTTP && name != "" {
		// The first request goes through httpRequests too (it reads
		// head again), so its framing is known.
		sn := &sniffConn{Conn: out, first: back}
		pipe(in, sn, n.lim.tcpIdle, bufs.pipe, n.httpRequests(f, dst, to, head, sn))
		return
	}
	if _, err := out.Write(head); err != nil {
		return
	}
	pipe(in, out, n.lim.tcpIdle, bufs.pipe, nil)
}

// sniffConn is the host's side of an HTTP flow: it keeps the server's
// first bytes (first: those read before the pipe), so httpRequests
// can tell whether the server switched protocols for an Upgrade
// (101) or opened a CONNECT tunnel (2xx).
type sniffConn struct {
	net.Conn
	mu    sync.Mutex
	first []byte
	got   chan struct{} // closed once first holds a status line's start, or the server ended
	once  sync.Once
}

// statusLen is enough of a status line: "HTTP/1.1 101".
const statusLen = 12

func (c *sniffConn) init() {
	c.mu.Lock()
	if c.got == nil {
		c.got = make(chan struct{})
	}
	done := len(c.first) >= statusLen
	c.mu.Unlock()
	if done {
		c.once.Do(func() { close(c.got) })
	}
}

func (c *sniffConn) Read(p []byte) (int, error) {
	c.init()
	k, err := c.Conn.Read(p)
	c.mu.Lock()
	if len(c.first) < statusLen {
		c.first = append(c.first, p[:min(k, statusLen-len(c.first))]...)
	}
	done := len(c.first) >= statusLen || err != nil
	c.mu.Unlock()
	if done {
		c.once.Do(func() { close(c.got) })
	}
	return k, err
}

// CloseWrite half-closes the host's side (pipe).
func (c *sniffConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return c.Conn.Close()
}

// status waits for the server's first bytes and tells whether they
// start a status line with a code that begins with prefix ("101", "2").
func (c *sniffConn) status(prefix string) bool {
	c.init()
	<-c.got
	c.mu.Lock()
	defer c.mu.Unlock()
	f := string(c.first)
	return len(f) >= statusLen && strings.HasPrefix(f, "HTTP/1.") && f[8] == ' ' && strings.HasPrefix(f[9:], prefix)
}

// recReader keeps what is read from r (until taken), and in a request
// head (head true) refuses to read more than maxHead.
type recReader struct {
	r     io.Reader
	rec   bytes.Buffer
	head  bool
	headN int
	err   error // the last error of r
}

var errHeadTooLong = egress.Denied("an HTTP request head of more than 64 KiB")

func (r *recReader) Read(p []byte) (int, error) {
	if r.head && r.headN >= maxHead {
		return 0, errHeadTooLong
	}
	k, err := r.r.Read(p)
	r.rec.Write(p[:k])
	if r.head {
		r.headN += k
	}
	if err != nil {
		r.err = err
	}
	return k, err
}

// httpRequests copies the guest's HTTP/1.x requests on a flow to dst
// (to: the host's side) as they came, byte for byte, each only after f
// allows its Host (keep-alive, pipelining): a request for a Host the
// rules do not allow ends the flow (refused and logged), as does
// anything that does not parse as a request, or a request with both a
// Transfer-Encoding and a Content-Length (the two framings a server
// could read differently). Go's parser reads the framing (Content-Length,
// chunked) so the next head is found. An Upgrade (WebSocket) or
// CONNECT, only as the first request, turns the flow into a plain
// copy once the server's answer (out) starts with 101 (2xx for
// CONNECT); else the requests go on being checked. An Upgrade to
// HTTP/2 (h2c) is refused: its requests would not be seen. head: the bytes the
// peek read, which come first.
func (n *Net) httpRequests(f *egress.Filter, dst, to netip.AddrPort, head []byte, out *sniffConn) func(io.Writer, io.Reader, []byte) error {
	return func(w io.Writer, src io.Reader, buf []byte) error {
		rr := &recReader{r: io.MultiReader(bytes.NewReader(head), src)}
		br := bufio.NewReaderSize(rr, 16<<10)
		flush := func() error {
			if k := rr.rec.Len() - br.Buffered(); k > 0 {
				_, err := w.Write(rr.rec.Next(k))
				return err
			}
			return nil
		}
		refuse := func(err error) error {
			n.refused("tcp", dst, err)
			return err
		}
		for first := true; ; first = false {
			rr.head, rr.headN = true, 0
			req, err := http.ReadRequest(br)
			rr.head = false
			switch {
			case err == io.EOF && rr.rec.Len() == 0:
				return nil // the guest is done
			case errors.Is(err, errHeadTooLong):
				return refuse(err)
			case err != nil && rr.err != nil && rr.err != io.EOF:
				return err // the connection ended (a mode switch, idle)
			case err != nil:
				return refuse(egress.Denied("not an HTTP request (a later one on the connection)"))
			}
			raw := rr.rec.Bytes()[:rr.rec.Len()-br.Buffered()]
			// The Host Go reads (an absolute-form URI's wins) and the
			// Host field, if another: a server may go by either.
			for _, h := range append([]string{reqHost(req)}, headerValues(raw, "host")...) {
				if err := f.FlowName(to, egress.WhatHTTP, normHost(h)); err != nil {
					return refuse(err)
				}
			}
			if len(req.TransferEncoding) > 0 && len(headerValues(raw, "content-length")) > 0 {
				return refuse(egress.Denied("an HTTP request with both Transfer-Encoding and Content-Length"))
			}
			upgrade := req.Method == http.MethodConnect || req.Header.Get("Upgrade") != ""
			if upgrade && !first {
				return refuse(egress.Denied("an HTTP Upgrade or CONNECT that is not the first request on its connection"))
			}
			if strings.Contains(strings.ToLower(req.Header.Get("Upgrade")), "h2c") {
				// HTTP/2 after it: requests (each with its own
				// :authority) netd would not see.
				return refuse(egress.Denied("an HTTP/2 upgrade (h2c): its requests could not be checked"))
			}
			if err := flush(); err != nil {
				return err
			}
			for {
				_, err := req.Body.Read(buf)
				if ferr := flush(); ferr != nil {
					return ferr
				}
				if err == io.EOF {
					break
				}
				if err != nil {
					if rr.err != nil && rr.err != io.EOF {
						return err
					}
					return refuse(egress.Denied("an HTTP request body that does not parse"))
				}
			}
			if !upgrade {
				continue
			}
			code := "101"
			if req.Method == http.MethodConnect {
				code = "2"
			}
			if !out.status(code) {
				continue // no switch: still HTTP
			}
			// Another protocol now: what is read already, then the rest.
			if _, err := w.Write(rr.rec.Bytes()); err != nil {
				return err
			}
			_, err = io.CopyBuffer(struct{ io.Writer }{w}, rr.r, buf) // the rest of head, then src
			return err
		}
	}
}

// reqHost is req's Host (the absolute-form URI's if it has one, as Go
// reads it).
func reqHost(req *http.Request) string { return req.Host }

// normHost is an HTTP Host lowercase without port or trailing dot.
func normHost(h string) string {
	h = strings.TrimSpace(h)
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	return strings.TrimSuffix(strings.ToLower(h), ".")
}

// headerValues are the values of the header field name (lowercase) in
// the request head b.
func headerValues(b []byte, name string) []string {
	var vs []string
	for i, line := range bytes.Split(b, []byte("\n")) {
		if i == 0 {
			continue // the request line
		}
		k, v, ok := bytes.Cut(line, []byte(":"))
		if ok && strings.EqualFold(strings.TrimSpace(string(k)), name) {
			vs = append(vs, strings.TrimSpace(string(v)))
		}
	}
	return vs
}

// chunk is what one Read gave.
type chunk struct {
	b   []byte
	err error
}

func readChunk(c net.Conn, ch chan<- chunk) {
	b := make([]byte, 4<<10)
	m, err := c.Read(b)
	ch <- chunk{b[:m], err}
}

// peekAny reads the first bytes of a flow to a port but 80 and 443
// (PeekAny) for the name they carry: a TLS ClientHello's server name, an
// HTTP request's Host; what "" if neither. A client that waits for the
// server to speak first (smtp, mysql; ssh may) sends nothing: if its
// address alone may be reached, out is dialed at once, and the server's
// first bytes (back) end the wait as a flow without a name; else the
// wait ends at in's read deadline. head is what the client sent.
func (n *Net) peekAny(fl *tcpFlow, in net.Conn, f *egress.Filter, dst, to netip.AddrPort) (head, back []byte, out net.Conn, what, name string, err error) {
	cc, sc := make(chan chunk, 1), make(chan chunk, 1)
	go readChunk(in, cc) // what the client sends during the dial counts
	if f.FlowName(to, "", "") == nil {
		// Failed: dialed again after the peek.
		if out, _ = n.dialTCP(fl.ctx, dst, to); out != nil && !fl.add(out) {
			out = nil
		}
	}
	var c chunk
	if out == nil {
		c = <-cc // only the client (or in's deadline) ends the wait
	} else {
		go readChunk(out, sc)
		select {
		case c = <-cc: // the client first, also when both are there
		default:
			select {
			case c = <-cc:
			case s := <-sc:
				// The server spoke first. A client that spoke too, or
				// does in a moment, still has its bytes decide; one that
				// speaks only later goes by the address (as before name
				// checks off 80 and 443).
				in.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
				c = <-cc
				in.SetReadDeadline(time.Now().Add(peekWait))
				sc <- s
			}
		}
		out.SetReadDeadline(time.Now()) // ends its Read; what it got goes back
		back = (<-sc).b
		out.SetReadDeadline(time.Time{})
	}
	if len(c.b) == 0 {
		return nil, back, out, "", "", nil // nothing came
	}
	// The rest of the first bytes, read on from c.b, then in.
	first := bytes.NewReader(c.b)
	var rec bytes.Buffer
	r := io.TeeReader(io.MultiReader(first, in), &rec)
	defer func() {
		rest, _ := io.ReadAll(first)
		head = append(rec.Bytes(), rest...)
	}()
	switch {
	case c.b[0] == 0x16: // a TLS handshake record, maybe
		if _, isTLS, sni, herr := egress.Hello(r); isTLS {
			return nil, back, out, egress.WhatTLS, sni, herr
		}
	case httpStart(c.b):
		if _, host, herr := httpHost(r); herr == nil {
			return nil, back, out, egress.WhatHTTP, host, nil
		}
	}
	return nil, back, out, "", "", nil
}

// httpStart: b starts like an HTTP request (its method and a space).
func httpStart(b []byte) bool {
	for _, m := range []string{"GET ", "HEAD ", "POST ", "PUT ", "DELETE ", "OPTIONS ", "PATCH ", "CONNECT ", "TRACE "} {
		if bytes.HasPrefix(b, []byte(m)) {
			return true
		}
	}
	return false
}

// httpHost reads an HTTP request head off r and returns what it read and
// its Host, lowercase without port or trailing dot ("" if none).
func httpHost(r io.Reader) ([]byte, string, error) {
	var rec bytes.Buffer
	br := bufio.NewReader(io.TeeReader(io.LimitReader(r, maxHead), &rec))
	req, err := http.ReadRequest(br)
	if err != nil {
		return rec.Bytes(), "", egress.Denied("not an HTTP request")
	}
	return rec.Bytes(), normHost(req.Host), nil
}
