package egress

import (
	"bytes"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// clientHello is the first record crypto/tls sends for a handshake with
// name as ServerName ("": none).
func clientHello(t *testing.T, name string) []byte {
	t.Helper()
	a, b := net.Pipe()
	defer b.Close()
	go func() {
		tls.Client(a, &tls.Config{ServerName: name, InsecureSkipVerify: name == ""}).Handshake()
		a.Close()
	}()
	b.SetDeadline(time.Now().Add(5 * time.Second))
	rec := make([]byte, 5)
	if _, err := io.ReadFull(b, rec); err != nil {
		t.Fatal(err)
	}
	rec = append(rec, make([]byte, int(rec[3])<<8|int(rec[4]))...)
	if _, err := io.ReadFull(b, rec[5:]); err != nil {
		t.Fatal(err)
	}
	return rec
}

// record is a TLS record of type typ around payload.
func record(typ byte, payload []byte) []byte {
	return append([]byte{typ, 3, 1, byte(len(payload) >> 8), byte(len(payload))}, payload...)
}

// split is the one-record hello rec as handshake records cut at cuts
// into its payload.
func split(rec []byte, cuts ...int) []byte {
	p := rec[5:]
	var out []byte
	last := 0
	for _, c := range append(cuts, len(p)) {
		out = append(out, record(0x16, p[last:c])...)
		last = c
	}
	return out
}

func u16(n int) []byte { return []byte{byte(n >> 8), byte(n)} }

// rawHello is a one-record ClientHello with these extensions (nil: no
// extensions field at all).
func rawHello(exts []byte) []byte {
	if exts == nil {
		return rawHelloTail(nil)
	}
	return rawHelloTail(append(u16(len(exts)), exts...))
}

// rawHelloTail is a one-record ClientHello with tail after the
// compression methods.
func rawHelloTail(tail []byte) []byte {
	body := append([]byte{3, 3}, make([]byte, 32)...) // version, random
	body = append(body, 0)                            // session id
	body = append(body, 0, 2, 0x13, 0x01)             // a cipher suite
	body = append(body, 1, 0)                         // null compression
	body = append(body, tail...)
	hs := append([]byte{1, 0, byte(len(body) >> 8), byte(len(body))}, body...)
	return record(0x16, hs)
}

// ext is an extension of type typ.
func ext(typ int, data []byte) []byte {
	return append(append(u16(typ), u16(len(data))...), data...)
}

// sniExt is a server_name extension with these entries, each typ 0 but
// for a leading "\x01" (another type).
func sniExt(names ...string) []byte {
	var list []byte
	for _, n := range names {
		typ := byte(0)
		if strings.HasPrefix(n, "\x01") {
			typ, n = 1, n[1:]
		}
		list = append(append(append(list, typ), u16(len(n))...), n...)
	}
	return ext(0, append(u16(len(list)), list...))
}

func TestHello(t *testing.T) {
	gh := clientHello(t, "github.com")
	none := clientHello(t, "")
	for _, tc := range []struct {
		name string
		in   []byte
		sni  string
	}{
		{"crypto/tls", gh, "github.com"},
		{"crypto/tls, no name", none, ""},
		{"crypto/tls, IP", clientHello(t, "10.1.2.3"), ""},
		{"two records", split(gh, 100), "github.com"},
		{"handshake header cut", split(gh, 2, 3, 500), "github.com"},
		{"no extensions", rawHello(nil), ""},
		{"normalised", rawHello(sniExt("GitHub.COM.")), "github.com"},
		{"other name types", rawHello(append(ext(5, nil), sniExt("\x01x", "a.example")...)), "a.example"},
	} {
		in := append(tc.in, "rest"...)
		head, isTLS, sni, err := Hello(bytes.NewReader(in))
		if err != nil || !isTLS || sni != tc.sni || !bytes.Equal(head, tc.in) {
			t.Errorf("%s: %v %q %v, read %d of %d", tc.name, isTLS, sni, err, len(head), len(tc.in))
		}
	}

	huge := append([]byte{1, 1, 0, 0}, make([]byte, maxRecord-4)...) // says 64 KiB
	for _, tc := range []struct {
		why string // in the error
		in  []byte
	}{
		{"a record of 0 bytes", []byte{0x16, 3, 1, 0, 0}},
		{"a record of 16385 bytes", append([]byte{0x16, 3, 1, 0x40, 1}, make([]byte, 0x4001)...)},
		{"handshake type 2, not a ClientHello", record(0x16, []byte{2, 0, 0, 0})},
		{"a record of another type", append(split(gh, 100)[:105], record(0x17, gh[105:])...)},
		{"more than 65536 bytes", bytes.Repeat(record(0x16, huge), 5)},
		{"cut short", record(0x16, []byte{1, 0, 0, 0})},
		{"extensions do not add up", rawHelloTail(append(u16(20), sniExt("a.example")...))},
		{"extensions do not add up", rawHelloTail(append(append(u16(18), sniExt("a.example")...), 0))},
		{"an extension cut short", rawHello([]byte{0, 0, 0, 9, 0})},
		{"server_name twice", rawHello(append(sniExt("a.example"), sniExt("a.example")...))},
		{"two host names", rawHello(sniExt("a.example", "b.example"))},
		{"an empty host name", rawHello(sniExt(""))},
		{"host name with byte 0xa", rawHello(sniExt("a.example\n"))},
		{"server_name does not add up", rawHello(ext(0, []byte{0, 9, 0, 0, 1, 'a'}))},
	} {
		_, isTLS, sni, err := Hello(bytes.NewReader(tc.in))
		if !isTLS || !errors.Is(err, errHello) || !strings.Contains(err.Error(), tc.why) {
			t.Errorf("%v %q %v, want %q", isTLS, sni, err, tc.why)
		}
	}
	// Cut short anywhere.
	for i := 1; i < len(gh); i++ {
		head, isTLS, _, err := Hello(bytes.NewReader(gh[:i]))
		if !isTLS || !errors.Is(err, errHello) || !bytes.Equal(head, gh[:i]) {
			t.Fatalf("cut at %d: %v %v, read %d", i, isTLS, err, len(head))
		}
	}
	// Any byte changed: no panic, and what was read is what came.
	for i := range gh {
		in := bytes.Clone(gh)
		in[i] ^= 0xff
		head, _, _, _ := Hello(bytes.NewReader(in))
		if !bytes.HasPrefix(in, head) {
			t.Fatalf("flipped %d: read other bytes", i)
		}
	}

	for _, in := range []string{"SSH-2.0-OpenSSH_9.6\r\n", "p", "\x16\x01abc", "GET / HTTP/1.1\r\n"} {
		head, isTLS, _, err := Hello(strings.NewReader(in))
		if isTLS || err != nil || !strings.HasPrefix(in, string(head)) || len(head) == 0 {
			t.Errorf("%q: %v %v, read %q", in, isTLS, err, head)
		}
	}
	if head, isTLS, _, err := Hello(strings.NewReader("")); isTLS || err != io.EOF || len(head) != 0 {
		t.Errorf("nothing: %v %v %q", isTLS, err, head)
	}
}
