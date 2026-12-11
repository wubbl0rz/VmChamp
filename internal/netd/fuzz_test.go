package netd

// Fuzz targets of netd's own parsing, from netd's security audit
// 2026-12-05.

import (
	"bytes"
	"strings"
	"testing"

	"github.com/miekg/dns"
	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// FuzzDNSQuestionName: whatever bytes a guest puts in a question's name,
// the name netd logs and records (miekg's presentation form, through
// egress.Filter.Name) holds no control bytes (terminal escapes in the
// bridge log, vmchamp logs / the filter view).
func FuzzDNSQuestionName(f *testing.F) {
	f.Add([]byte("ok"), []byte("test"))
	f.Add([]byte("a\x1b[31mb"), []byte("test"))
	f.Add([]byte("a.b"), []byte("t\x00t"))
	rs, _ := egress.Parse([]byte("allow name/https *.test:@https\n"), nil)
	auditFilter := egress.NewFilter(func() *egress.Rules { return rs }, nil)
	f.Fuzz(func(t *testing.T, l1, l2 []byte) {
		if len(l1) == 0 || len(l1) > 63 || len(l2) == 0 || len(l2) > 63 {
			return
		}
		// A query packed by hand: one question, raw labels.
		var b bytes.Buffer
		b.Write([]byte{0x12, 0x34, 0x01, 0x00, 0, 1, 0, 0, 0, 0, 0, 0})
		b.WriteByte(byte(len(l1)))
		b.Write(l1)
		b.WriteByte(byte(len(l2)))
		b.Write(l2)
		b.Write([]byte{0, 0, 1, 0, 1})
		m := new(dns.Msg)
		if err := m.Unpack(b.Bytes()); err != nil || len(m.Question) != 1 {
			return
		}
		n := m.Question[0].Name
		na := auditFilter.Name(n)
		for _, s := range []string{n, na.Name} {
			if strings.IndexFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f || r >= 0x80 }) >= 0 {
				t.Errorf("name %q (from %q %q) has control or non-ASCII bytes", s, l1, l2)
			}
		}
	})
}
