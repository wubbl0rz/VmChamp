package egress

// Fuzz targets of the parsers that read what the machine sends (TLS
// ClientHello, DNS names) and of the rules parser; from netd's security
// audit 2026-12-05.

import (
	"bytes"
	"crypto/tls"
	"net"
	"strings"
	"testing"
	"time"
)

// helloBytes is a real ClientHello of crypto/tls for name.
func helloBytes(t testing.TB, name string) []byte {
	a, b := net.Pipe()
	go tls.Client(a, &tls.Config{ServerName: name, InsecureSkipVerify: true}).Handshake()
	buf := make([]byte, 64<<10)
	b.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, err := b.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	a.Close()
	b.Close()
	return buf[:n]
}

// goServerSNI is the server name crypto/tls's server reads from the
// client's first bytes ("", false: it did not get to a ClientHello).
func goServerSNI(data []byte) (string, bool) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	got := make(chan string, 1)
	go func() {
		srv := tls.Server(a, &tls.Config{GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
			got <- h.ServerName
			return nil, net.ErrClosed
		}})
		srv.SetDeadline(time.Now().Add(2 * time.Second))
		srv.Handshake()
		close(got)
	}()
	go func() {
		b.SetWriteDeadline(time.Now().Add(2 * time.Second))
		b.Write(data)
	}()
	go func() { // drain what the server answers
		buf := make([]byte, 4096)
		for {
			b.SetReadDeadline(time.Now().Add(2 * time.Second))
			if _, err := b.Read(buf); err != nil {
				return
			}
		}
	}()
	s, ok := <-got
	return s, ok
}

// FuzzHello: Hello never panics, and where crypto/tls's server sees a
// server name, Hello sees the same one (or refuses the hello).
func FuzzHello(f *testing.F) {
	for _, n := range []string{"github.com", "a.b.c.example.org", "x"} {
		f.Add(helloBytes(f, n))
	}
	f.Add([]byte{0x16, 0x03, 0x01, 0x00, 0x05, 0x01, 0x00, 0x00, 0x01, 0x00})
	f.Fuzz(func(t *testing.T, data []byte) {
		_, isTLS, sni, err := Hello(bytes.NewReader(data))
		if !isTLS || err != nil {
			return
		}
		gs, ok := goServerSNI(data)
		if !ok {
			return
		}
		gs = strings.TrimSuffix(strings.ToLower(gs), ".")
		if gs != sni {
			t.Errorf("Hello says %q, crypto/tls's server %q", sni, gs)
		}
	})
}

// FuzzParse: Parse never panics; every rule's Text reads again to the
// same rule (what vmchamp filter add compares), with the same Key (what
// an ask is known by).
func FuzzParse(f *testing.F) {
	for _, s := range []string{
		"allow name/https github.com:@https\n",
		"group @office\n include 10.10.0.0/16\n exclude 10.10.5.0/24\nallow ip/tcp @office:22\n",
		"allow ip/icmp @internet\ndeny name/http *.ads.example:80\n",
		"group @p\n include 80\n include 8000-8100\n exclude 8050\nallow ip/tcp 1.2.3.0/24:@p\n",
		"allow name/https *:@https # c\n",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		rs, _ := Parse([]byte(src), testSrcs)
		for _, r := range rs.List() {
			r2, err := rs.ParseLine(r.Text)
			if err != nil {
				t.Fatalf("rule %q does not read again: %v", r.Text, err)
			}
			if r2.Text != r.Text || r2.Allow != r.Allow || r2.Kind != r.Kind || r2.Proto != r.Proto {
				t.Fatalf("rule %q reads again as %q", r.Text, r2.Text)
			}
			if r2.Key() != r.Key() {
				t.Fatalf("rule %q: key %q, read again %q", r.Text, r.Key(), r2.Key())
			}
		}
		ParseGroups([]byte(src), OriginGlobal)
	})
}

// FuzzName: what netd's DNS answers for, with rules for example.com and
// *.ok.example only: never another name.
func FuzzName(f *testing.F) {
	for _, s := range []string{"example.com.", "EXAMPLE.com", "a.ok.example.", "ok.example", "_x._tcp.example.com.", "example.com..", "xn--e1afmkfd.example.com", "example.com\\.evil.", "evilexample.com"} {
		f.Add(s)
	}
	rs, errs := Parse([]byte("allow name/https example.com:@https\nallow name/http *.ok.example:80\n"), testSrcs)
	if errs != nil {
		f.Fatal(errs)
	}
	fl := NewFilter(func() *Rules { return rs }, nil)
	f.Fuzz(func(t *testing.T, q string) {
		na := fl.Name(q)
		if !na.Allowed {
			return
		}
		n := na.Name
		under := n
		for strings.HasPrefix(under, "_") && strings.Contains(under, ".") {
			_, under, _ = strings.Cut(under, ".")
		}
		if under != "example.com" && !strings.HasSuffix(under, ".ok.example") {
			t.Errorf("Name(%q) allowed as %q", q, n)
		}
		if strings.ContainsAny(n, "\\ \t\n\x00/") {
			t.Errorf("Name(%q) = %q", q, n)
		}
	})
}
