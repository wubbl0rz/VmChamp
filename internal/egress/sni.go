package egress

import (
	"errors"
	"fmt"
	"io"
)

const (
	maxRecord = 16 << 10 // TLS record payload, plaintext
	maxHello  = 64 << 10 // all records read for one ClientHello
)

var errHello = errors.New("bad TLS ClientHello")

// Hello reads the first bytes a TCP client sends (netd's network mode
// filtered, for the name the flow is for), all of a TLS
// ClientHello if they start one, and returns them. isTLS: they are a TLS
// handshake record; then sni is its server name, lowercased without a
// trailing dot, "" if none. An error with isTLS is a ClientHello that is
// malformed, too big or cut short; one without, nothing came.
func Hello(r io.Reader) (head []byte, isTLS bool, sni string, err error) {
	head = make([]byte, 5, 5+maxRecord)
	n, err := r.Read(head)
	for n > 0 && n < 5 && looksTLS(head[:n]) && err == nil {
		var m int
		m, err = r.Read(head[n:])
		n += m
	}
	head = head[:n]
	if n == 0 {
		return nil, false, "", err
	}
	if !looksTLS(head) {
		return head, false, "", nil
	}
	if n < 5 {
		return head, true, "", fmt.Errorf("%w: cut short: %v", errHello, err)
	}
	// The handshake messages, from the records' payloads.
	var hs []byte
	for {
		if head[len(head)-5] != 0x16 || head[len(head)-4] != 0x03 {
			return head, true, "", fmt.Errorf("%w: a record of another type in it", errHello)
		}
		size := int(head[len(head)-2])<<8 | int(head[len(head)-1])
		if size == 0 || size > maxRecord {
			return head, true, "", fmt.Errorf("%w: a record of %d bytes", errHello, size)
		}
		if len(head)+size > maxHello {
			return head, true, "", fmt.Errorf("%w: more than %d bytes", errHello, maxHello)
		}
		start := len(head)
		head = append(head, make([]byte, size)...)
		if m, err := io.ReadFull(r, head[start:]); err != nil {
			return head[:start+m], true, "", fmt.Errorf("%w: cut short: %v", errHello, err)
		}
		hs = append(hs, head[start:]...)
		if len(hs) >= 4 {
			if hs[0] != 1 {
				return head, true, "", fmt.Errorf("%w: handshake type %d, not a ClientHello", errHello, hs[0])
			}
			if want := 4 + (int(hs[1])<<16 | int(hs[2])<<8 | int(hs[3])); len(hs) >= want {
				sni, err := parseHello(hs[4:want])
				return head, true, sni, err
			}
		}
		// Another record follows.
		start = len(head)
		head = append(head, make([]byte, 5)...)
		if m, err := io.ReadFull(r, head[start:]); err != nil {
			return head[:start+m], true, "", fmt.Errorf("%w: cut short: %v", errHello, err)
		}
	}
}

// looksTLS: b, at least a byte, starts like a TLS handshake record.
func looksTLS(b []byte) bool {
	return b[0] == 0x16 && (len(b) < 2 || b[1] == 0x03)
}

// reader takes bounds-checked pieces off a byte slice; a piece past the
// end sets bad.
type reader struct {
	b   []byte
	bad bool
}

func (r *reader) bytes(n int) []byte {
	if r.bad || n > len(r.b) {
		r.bad = true
		return nil
	}
	v := r.b[:n]
	r.b = r.b[n:]
	return v
}

func (r *reader) u8() int {
	if b := r.bytes(1); b != nil {
		return int(b[0])
	}
	return 0
}

func (r *reader) u16() int {
	if b := r.bytes(2); b != nil {
		return int(b[0])<<8 | int(b[1])
	}
	return 0
}

// parseHello returns the host_name in the server_name extension of the
// ClientHello body b, normalised; "" if there is none.
func parseHello(b []byte) (string, error) {
	r := &reader{b: b}
	r.bytes(2 + 32) // legacy_version, random
	sid := r.bytes(r.u8())
	suites := r.bytes(r.u16())
	comp := r.bytes(r.u8())
	switch {
	case r.bad:
		return "", fmt.Errorf("%w: cut short", errHello)
	case len(sid) > 32:
		return "", fmt.Errorf("%w: session id of %d bytes", errHello, len(sid))
	case len(suites) < 2 || len(suites)%2 != 0:
		return "", fmt.Errorf("%w: cipher suites of %d bytes", errHello, len(suites))
	case len(comp) < 1:
		return "", fmt.Errorf("%w: no compression method", errHello)
	}
	if len(r.b) == 0 {
		return "", nil // no extensions
	}
	exts := &reader{b: r.bytes(r.u16())}
	if r.bad || len(r.b) != 0 {
		return "", fmt.Errorf("%w: extensions do not add up", errHello)
	}
	var sni string
	seen := false
	for len(exts.b) > 0 {
		typ := exts.u16()
		data := exts.bytes(exts.u16())
		if exts.bad {
			return "", fmt.Errorf("%w: an extension cut short", errHello)
		}
		if typ != 0 {
			continue
		}
		if seen {
			return "", fmt.Errorf("%w: server_name twice", errHello)
		}
		seen = true
		name, err := serverName(data)
		if err != nil {
			return "", err
		}
		sni = name
	}
	return sni, nil
}

// serverName returns the host_name in the server_name extension data b.
func serverName(b []byte) (string, error) {
	r := &reader{b: b}
	list := &reader{b: r.bytes(r.u16())}
	if r.bad || len(r.b) != 0 {
		return "", fmt.Errorf("%w: server_name does not add up", errHello)
	}
	var host []byte
	for len(list.b) > 0 {
		typ := list.u8()
		name := list.bytes(list.u16())
		if list.bad {
			return "", fmt.Errorf("%w: server_name cut short", errHello)
		}
		if typ != 0 {
			continue
		}
		if host != nil {
			return "", fmt.Errorf("%w: two host names", errHello)
		}
		if len(name) == 0 {
			return "", fmt.Errorf("%w: an empty host name", errHello)
		}
		host = name
	}
	if host == nil {
		return "", nil
	}
	// Lowercase, checked to be a name: it is logged.
	s := make([]byte, 0, len(host))
	for _, c := range host {
		switch {
		case 'A' <= c && c <= 'Z':
			c += 'a' - 'A'
		case 'a' <= c && c <= 'z', '0' <= c && c <= '9', c == '-', c == '.', c == '_':
		default:
			return "", fmt.Errorf("%w: host name with byte %#x", errHello, c)
		}
		s = append(s, c)
	}
	if len(s) > 1 && s[len(s)-1] == '.' {
		s = s[:len(s)-1]
	}
	return string(s), nil
}
