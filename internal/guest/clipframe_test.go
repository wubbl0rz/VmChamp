package guest

import (
	"bufio"
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestCopyFrames(t *testing.T) {
	var b bytes.Buffer
	for _, s := range [][]byte{[]byte("a"), nil, []byte("zwei\nzeilen"), {}} {
		if err := WriteCopyFrame(&b, s); err != nil {
			t.Fatal(err)
		}
	}
	if got := b.String(); got != "1\na-\n11\nzwei\nzeilen0\n" {
		t.Errorf("frames %q", got)
	}
	r := bufio.NewReader(&b)
	for _, want := range []string{"a", "", "zwei\nzeilen", ""} {
		got, err := ReadCopyFrame(r)
		if err != nil || string(got) != want {
			t.Errorf("frame %q, %v; want %q", got, err, want)
		}
	}
	if _, err := ReadCopyFrame(r); err != io.EOF {
		t.Errorf("at the end: %v, want EOF", err)
	}
	for _, bad := range []string{"x\n", "5\nab", "-3\n", "2000000\n", "3"} {
		if _, err := ReadCopyFrame(bufio.NewReader(strings.NewReader(bad))); err == nil || err == io.EOF {
			t.Errorf("%q: %v, want an error", bad, err)
		}
	}
	for s, ok := range map[string]bool{"text": true, "": false, "a\x00b": false, "a\xff": false, strings.Repeat("a", PlasmaPasteMax): true, strings.Repeat("a", PlasmaPasteMax+1): false} {
		if (ClipText([]byte(s)) != nil) != ok {
			t.Errorf("ClipText(%.20q...) taken: %v, want %v", s, !ok, ok)
		}
	}
}

// A frame line from the machine is read only up to copyLineMax bytes, and
// is only digits.
func TestReadCopyFrameLine(t *testing.T) {
	in := bytes.NewReader(bytes.Repeat([]byte("1"), 1<<20))
	r := bufio.NewReader(in)
	if _, err := ReadCopyFrame(r); err == nil || err == io.EOF {
		t.Errorf("a line without end: %v, want an error", err)
	}
	if used := 1<<20 - in.Len() - r.Buffered(); used > 16 {
		t.Errorf("read %d bytes of a line without end, want at most 16", used)
	}
	for _, bad := range []string{"+5\nabcde", " 5\nabcde", "5 \nabcde", "0x5\nabcde", "\n", "000000000000000000005\nabcde"} {
		if b, err := ReadCopyFrame(bufio.NewReader(strings.NewReader(bad))); err == nil || err == io.EOF {
			t.Errorf("%q: %q, %v; want an error", bad, b, err)
		}
	}
	if b, err := ReadCopyFrame(bufio.NewReader(strings.NewReader("005\nabcde"))); err != nil || string(b) != "abcde" {
		t.Errorf("005: %q, %v", b, err)
	}
}
