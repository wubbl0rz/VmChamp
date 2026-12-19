package guest

import (
	"bufio"
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzReadCopyFrame: copy frames from the machine read or fail, never
// panic; each frame read writes back to the same bytes, and ClipText
// passes only text the host takes.
func FuzzReadCopyFrame(f *testing.F) {
	for _, s := range []string{"5\nhello", "-\n", "0\n", "3\nab", "x\n", "-1\n", "2\n\x00a-\n4\nüa", "99999999999999999999\n"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		r := bufio.NewReader(bytes.NewReader(in))
		for range 64 {
			b, err := ReadCopyFrame(r)
			if err != nil {
				break
			}
			if len(b) > PlasmaPasteMax {
				t.Fatalf("a frame of %d bytes", len(b))
			}
			if c := ClipText(b); c != nil && (!utf8.Valid(c) || bytes.IndexByte(c, 0) >= 0) {
				t.Fatalf("ClipText %q", c)
			}
			var w bytes.Buffer
			if err := WriteCopyFrame(&w, b); err != nil {
				t.Fatal(err)
			}
			b2, err := ReadCopyFrame(bufio.NewReader(bytes.NewReader(w.Bytes())))
			if err != nil || !bytes.Equal(b, b2) || (b == nil) != (b2 == nil) {
				t.Fatalf("%q reads back as %q (%v)", b, b2, err)
			}
		}
	})
}

// FuzzReadClipFrame: ClipFrames read or fail, never panic; a frame read
// writes back to exactly the bytes it came from.
func FuzzReadClipFrame(f *testing.F) {
	for _, fr := range []ClipFrame{{ClipPaste, 1, []byte("hi")}, {ClipOK, 1, nil}, {ClipErr, 2, []byte("no")}, {ClipCopy, 0, []byte("ü")}} {
		var b bytes.Buffer
		WriteClipFrame(&b, fr)
		f.Add(b.Bytes())
	}
	f.Add([]byte("X\x00\x00\x00\x01\x00\x00\x00\x00"))
	f.Add([]byte("P\x00\x00\x00\x01\xff\xff\xff\xff"))
	f.Fuzz(func(t *testing.T, in []byte) {
		r := bytes.NewReader(in)
		for range 64 {
			start := len(in) - r.Len()
			fr, err := ReadClipFrame(r)
			if err != nil {
				return
			}
			if len(fr.Data) > ClipMax {
				t.Fatalf("a frame of %d bytes", len(fr.Data))
			}
			var w bytes.Buffer
			if err := WriteClipFrame(&w, fr); err != nil {
				t.Fatal(err)
			}
			if got := in[start : len(in)-r.Len()]; !bytes.Equal(w.Bytes(), got) {
				t.Fatalf("frame %x writes back as %x", got, w.Bytes())
			}
			if err := ClipTextOK(fr.Data); err == nil && (!utf8.Valid(fr.Data) || bytes.IndexByte(fr.Data, 0) >= 0) {
				t.Fatalf("ClipTextOK takes %q", fr.Data)
			}
		}
	})
}

// FuzzParseKeyboard: a layout parses or fails, never panics; one that
// parses prints back to itself and holds nothing a session file or a
// command line could trip on.
func FuzzParseKeyboard(f *testing.F) {
	for _, s := range []string{"de", "de:nodeadkeys", "us:alt-intl", "", ":", "de:", "De", "de:x y", "a:b:c"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		kb, err := ParseKeyboard(s)
		if err != nil {
			return
		}
		if kb2, err := ParseKeyboard(kb.String()); err != nil || kb2 != kb {
			t.Fatalf("%q prints as %q, which reads as %+v (%v)", s, kb.String(), kb2, err)
		}
		if strings.ContainsAny(kb.Layout, ":-") || strings.ContainsAny(s, " \t\n'\"\\$;,") {
			t.Fatalf("%q: %+v", s, kb)
		}
	})
}
